package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPolicyNormalLogEventsErrorDedupAndHourlySummary(t *testing.T) {
	dir := t.TempDir()
	loc := time.FixedZone("CST", 8*3600)
	start := time.Date(2026, 12, 18, 10, 0, 0, 0, loc)
	clk := newFakePolicyClock(start)
	rpcURL := "http://tr_user:super_secret_pass@192.168.1.50:9091/transmission/rpc"
	daemon := newFakePolicyDaemon(rpcURL)

	var logMu sync.Mutex
	var logs []string
	captureLog := func(format string, args ...any) {
		logMu.Lock()
		logs = append(logs, fmt.Sprintf(format, args...))
		logMu.Unlock()
	}

	ctrl := newPolicyControllerWithClock(dir, daemon, clk)
	ctrl.logf = captureLog

	ctx := context.Background()
	// 1. Enable -> should log phase transitions & limit update.
	if _, err := ctrl.ApplyPatch(ctx, PolicyPatchRequest{Enabled: boolPtr(true)}); err != nil {
		t.Fatalf("enable failed: %v", err)
	}

	// 2. Config change -> logged.
	if _, err := ctrl.ApplyPatch(ctx, PolicyPatchRequest{
		Config: &PolicyConfigPatch{Daily: &WindowBudgetRuleConfigPatch{BudgetBytes: int64Ptr(12_000_000_000)}},
	}); err != nil {
		t.Fatalf("config update failed: %v", err)
	}

	// 3. External modification -> logged.
	clk.Advance(30 * time.Second)
	daemon.session.SpeedLimitUp = 999
	_ = ctrl.StepOnce(ctx)

	// 4. Alt-speed override start & end -> logged.
	clk.Advance(30 * time.Second)
	daemon.session.AltSpeedEnabled = true
	daemon.session.AltSpeedUp = 80
	_ = ctrl.StepOnce(ctx)

	clk.Advance(30 * time.Second)
	daemon.session.AltSpeedEnabled = false
	_ = ctrl.StepOnce(ctx)

	// 5. Daemon restart -> logged.
	clk.Advance(30 * time.Second)
	daemon.stats.CumulativeSessionCount++
	daemon.stats.CurrentUploadedBytes = 500_000
	daemon.stats.CurrentSecondsActive = 10
	_ = ctrl.StepOnce(ctx)

	// 6. Hourly summary after 1 hour of ticks.
	for i := 0; i < 120; i++ {
		clk.Advance(30 * time.Second)
		daemon.addUpload(3_000_000, 30)
		_ = ctrl.StepOnce(ctx)
	}

	// 7. Persistent unreachable for 2 hours 30 minutes (300 ticks) with URL inside *url.Error!
	// Error deduper must log ONLY on start, at +1h, at +2h, and on recovery (NOT 300 times!).
	daemon.getStatsErr = &url.Error{
		Op:  "Post",
		URL: rpcURL,
		Err: errors.New("dial tcp 192.168.1.50:9091: connect: connection refused"),
	}
	logMu.Lock()
	beforeUnreachIdx := len(logs)
	logMu.Unlock()

	for i := 0; i < 300; i++ {
		clk.Advance(30 * time.Second)
		_ = ctrl.StepOnce(ctx)
	}
	// Recover daemon.
	daemon.getStatsErr = nil
	clk.Advance(30 * time.Second)
	_ = ctrl.StepOnce(ctx)

	logMu.Lock()
	unreachLogs := append([]string(nil), logs[beforeUnreachIdx:]...)
	logMu.Unlock()

	errLines := 0
	recoveredLines := 0
	for _, line := range unreachLogs {
		if strings.Contains(line, "unreachable error") {
			errLines++
		}
		if strings.Contains(line, "daemon connection recovered") {
			recoveredLines++
		}
	}
	// Start + 1h + 2h = 3 error lines across 300 failed ticks!
	if errLines != 3 {
		t.Fatalf("expected exactly 3 deduplicated unreachable log lines over 2.5h (300 ticks), got %d:\n%s", errLines, strings.Join(unreachLogs, "\n"))
	}
	if recoveredLines != 1 {
		t.Fatalf("expected 1 recovery log line, got %d:\n%s", recoveredLines, strings.Join(unreachLogs, "\n"))
	}

	// 8. Graceful shutdown -> logs shutdown speed reduction.
	ctrl.Shutdown()

	logMu.Lock()
	allLogs := strings.Join(logs, "\n")
	logMu.Unlock()

	for _, want := range []string{
		"phase off->enabling",
		"phase enabling->active",
		"limit updated",
		"config updated",
		"changed externally",
		"alt-speed override active",
		"alt-speed override cleared",
		"daemon restart detected",
		"hourly summary",
		"shutdown speed reduction",
	} {
		if !strings.Contains(allLogs, want) {
			t.Fatalf("normal logs missing expected entry %q;\nfull logs:\n%s", want, allLogs)
		}
	}

	// Privacy: neither normal logs nor audit JSONL may contain RPC URL or credentials!
	for _, forbidden := range []string{"super_secret_pass", "tr_user", "http://", "/transmission/rpc"} {
		if strings.Contains(allLogs, forbidden) {
			t.Fatalf("normal logs leaked forbidden secret/URL %q:\n%s", forbidden, allLogs)
		}
	}
	auditRaw, err := os.ReadFile(filepath.Join(dir, auditFileName))
	if err != nil {
		t.Fatalf("read audit log: %v", err)
	}
	for _, forbidden := range []string{"super_secret_pass", "tr_user", "http://", "/transmission/rpc"} {
		if strings.Contains(string(auditRaw), forbidden) {
			t.Fatalf("audit log leaked forbidden secret/URL %q", forbidden)
		}
	}
}

func TestAuditIntervalUsesStartReadbackAndMonotonicClockWithoutExtraRPCs(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC)
	clk := newFakePolicyClock(start)
	daemon := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
	ctrl := newPolicyControllerWithClock(dir, daemon, clk)
	ctrl.saveLedgerFn = func(string, *UsageLedger) error { return nil }

	ctx := context.Background()
	// Enable with instant=400 KB/s, hourly=1 GB, daily/monthly/periods/sustained disabled for exact math.
	if _, err := ctrl.ApplyPatch(ctx, PolicyPatchRequest{
		Enabled: boolPtr(true),
		Config: &PolicyConfigPatch{
			Instant:   &InstantRuleConfigPatch{MaxKBps: intPtr(400)},
			Periods:   &PeriodsRuleConfigPatch{Enabled: boolPtr(false)},
			Sustained: &SustainedRuleConfigPatch{Enabled: boolPtr(false)},
			Daily:     &WindowBudgetRuleConfigPatch{Enabled: boolPtr(false)},
			Monthly:   &WindowBudgetRuleConfigPatch{Enabled: boolPtr(false)},
		},
	}); err != nil {
		t.Fatalf("enable failed: %v", err)
	}

	// Verify daemon readback is 400 KB/s.
	if daemon.session.SpeedLimitUp != 400 {
		t.Fatalf("initial speed = %d, want 400", daemon.session.SpeedLimitUp)
	}

	callsBefore := daemon.totalCalls
	writesBefore := len(daemon.policyWrites)

	// Run 10 ticks of 30s (= 300s -> 1 complete interval).
	// On tick 1: upload 12 MB (= 400 KB/s * 30s).
	// On tick 5: jump wall clock backwards by 10 minutes while monotonic clock still advances 30s!
	// The audit accumulator MUST use monotonic 30s (so 10 ticks still equal 300s covered).
	// Also on tick 6: upload a large burst so policy lowers speed from 400 to ~45 KB/s at the END of tick 6.
	// Segment [tick 5, tick 6] MUST still use 400 KB/s (start-of-segment daemon readback), NOT the new target!
	expectedAllowed := int64(0)
	for tick := 1; tick <= 10; tick++ {
		segLimitKBps := daemon.session.SpeedLimitUp // daemon readback at start of segment!
		expectedAllowed += int64(segLimitKBps) * 1000 * 30

		if tick == 5 {
			// Wall clock jumps backwards 10 minutes, monotonic advances normally by 30s.
			clk.mu.Lock()
			clk.mono += 30 * time.Second
			clk.wall = clk.wall.Add(-10 * time.Minute)
			clk.mu.Unlock()
		} else {
			clk.Advance(30 * time.Second)
		}
		daemon.addUpload(int64(segLimitKBps)*1000*30, 30)

		if tick == 6 {
			// Upload a huge burst so target drops sharply on tick 6.
			daemon.addUpload(800_000_000, 0)
		}
		if err := ctrl.StepOnce(ctx); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
	}

	// Zero extra RPCs: each tick calls session-stats + session-get (2), plus set+readback (2) per actual policy write.
	writesDelta := len(daemon.policyWrites) - writesBefore
	callsDelta := daemon.totalCalls - callsBefore
	wantCalls := 10*2 + writesDelta*2
	if callsDelta != wantCalls {
		t.Fatalf("audit collection caused unexpected RPC count: got %d, want %d (writes=%d)", callsDelta, wantCalls, writesDelta)
	}

	// Verify upload-audit.jsonl exists with 0600 permissions and contains our interval record with "v":1.
	auditPath := filepath.Join(dir, auditFileName)
	info, err := os.Stat(auditPath)
	if err != nil {
		t.Fatalf("stat audit file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("audit file mode = %04o, want 0600", info.Mode().Perm())
	}

	raw, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	var intervals []AuditIntervalRecord
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if line == "" {
			continue
		}
		var hdr auditLineHeader
		if err := json.Unmarshal([]byte(line), &hdr); err != nil {
			t.Fatalf("invalid json line %q: %v", line, err)
		}
		if hdr.V != 1 {
			t.Fatalf("every audit line must have v=1, got %d in %s", hdr.V, line)
		}
		if hdr.Type == "interval" {
			var iv AuditIntervalRecord
			if err := json.Unmarshal([]byte(line), &iv); err != nil {
				t.Fatal(err)
			}
			intervals = append(intervals, iv)
		}
	}
	if len(intervals) != 1 {
		t.Fatalf("expected 1 flushed 5-min interval, got %d", len(intervals))
	}
	iv := intervals[0]
	if iv.DurationSec != 300 || iv.CoveredSec != 300 {
		t.Fatalf("expected 300s monotonic duration/covered despite wall rollback, got dur=%d cov=%d", iv.DurationSec, iv.CoveredSec)
	}
	if iv.AllowedBytes != expectedAllowed {
		t.Fatalf("allowed_bytes = %d, want %d (must use start-of-segment daemon readback, not post-tick target)", iv.AllowedBytes, expectedAllowed)
	}
	if iv.EffectiveMaxKBps != 400 {
		t.Fatalf("effective_max_kbps = %d, want 400", iv.EffectiveMaxKBps)
	}
	if iv.Writes < 1 || iv.WriteFailures != 0 {
		t.Fatalf("expected >=1 successful write and 0 failures, got writes=%d failures=%d", iv.Writes, iv.WriteFailures)
	}

	// Run 2 more ticks (60s partial interval) and verify Shutdown flushes it with partial=true.
	clk.Advance(30 * time.Second)
	daemon.addUpload(900_000, 30)
	_ = ctrl.StepOnce(ctx)
	clk.Advance(30 * time.Second)
	daemon.addUpload(900_000, 30)
	_ = ctrl.StepOnce(ctx)
	ctrl.Shutdown()

	raw2, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatal(err)
	}
	var sawPartial, sawShutdown bool
	for _, line := range strings.Split(strings.TrimSpace(string(raw2)), "\n") {
		var hdr auditLineHeader
		_ = json.Unmarshal([]byte(line), &hdr)
		if hdr.Type == "interval" {
			var rec AuditIntervalRecord
			_ = json.Unmarshal([]byte(line), &rec)
			if rec.Partial && rec.CoveredSec == 60 {
				sawPartial = true
			}
		} else if hdr.Type == "event" {
			var ev AuditEventRecord
			_ = json.Unmarshal([]byte(line), &ev)
			if ev.Event == "service_shutdown" {
				sawShutdown = true
			}
		}
	}
	if !sawPartial || !sawShutdown {
		t.Fatalf("shutdown must flush partial interval (60s) and service_shutdown event: partial=%v shutdown=%v", sawPartial, sawShutdown)
	}
}

func TestAuditWriteFailureIsolationAndWarning(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	clk := newFakePolicyClock(start)
	daemon := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
	ctrl := newPolicyControllerWithClock(dir, daemon, clk)

	// Force all audit writes to fail!
	var failWrites bool = true
	ctrl.auditWriter.writeLineFn = func([]byte) error {
		if failWrites {
			return errors.New("simulated ENOSPC on audit disk")
		}
		return nil
	}

	ctx := context.Background()
	// 1. Enable (takeover) must succeed despite audit write failure!
	resp, err := ctrl.ApplyPatch(ctx, PolicyPatchRequest{Enabled: boolPtr(true)})
	if err != nil {
		t.Fatalf("enable must not fail when audit write fails: %v", err)
	}
	if resp.Phase != PhaseActive {
		t.Fatalf("expected phase=active, got %s", resp.Phase)
	}
	hasAuditWarn := func(warnings []string) bool {
		for _, w := range warnings {
			if w == "audit_write_failed" {
				return true
			}
		}
		return false
	}
	if !hasAuditWarn(resp.Warnings) {
		t.Fatalf("expected audit_write_failed in warnings, got %v", resp.Warnings)
	}

	// 2. Rate limiting ticks must keep working normally!
	for i := 0; i < 12; i++ {
		clk.Advance(30 * time.Second)
		daemon.addUpload(15_000_000, 30)
		if err := ctrl.StepOnce(ctx); err != nil {
			t.Fatalf("step %d failed: %v", i, err)
		}
	}
	if !daemon.session.SpeedLimitUpEnabled || daemon.session.SpeedLimitUp < ctrl.data.Config.FloorKBps {
		t.Fatalf("rate limiting disrupted by audit failure: %+v", daemon.session)
	}
	if !hasAuditWarn(ctrl.GetView().Warnings) {
		t.Fatalf("expected audit_write_failed warning to persist, got %v", ctrl.GetView().Warnings)
	}

	// 3. When audit writes recover, warning clears automatically!
	failWrites = false
	for i := 0; i < 10; i++ {
		clk.Advance(30 * time.Second)
		daemon.addUpload(3_000_000, 30)
		_ = ctrl.StepOnce(ctx)
	}
	if hasAuditWarn(ctrl.GetView().Warnings) {
		t.Fatalf("expected audit_write_failed warning to clear after recovery, got %v", ctrl.GetView().Warnings)
	}

	// 4. Fail writes again during disable (restore) and shutdown -> must still succeed!
	failWrites = true
	resp, err = ctrl.ApplyPatch(ctx, PolicyPatchRequest{Enabled: boolPtr(false)})
	if err != nil {
		t.Fatalf("disable/restore must not fail when audit write fails: %v", err)
	}
	if resp.Phase != PhaseOff || daemon.session.SpeedLimitUpEnabled {
		t.Fatalf("original settings not restored despite audit write failure: phase=%s sess=%+v", resp.Phase, daemon.session)
	}
	ctrl.Shutdown()
}

func TestAuditLogWriterRepairsMissingTrailingNewline(t *testing.T) {
	dir := t.TempDir()
	start := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	auditPath := filepath.Join(dir, auditFileName)

	// Seed an existing audit file with 1 valid line followed by a crash-truncated half-line WITHOUT newline.
	existing := AuditEventRecord{
		V:     auditSchemaVersion,
		Type:  "event",
		TS:    start.Format(time.RFC3339),
		Event: "phase_change",
		From:  "off",
		To:    "active",
	}
	existingJSON, err := json.Marshal(existing)
	if err != nil {
		t.Fatal(err)
	}
	truncatedHalf := `{"v":1,"type":"interval","ts":"2026-12-18T12:05:00Z","raw_byt`
	if err := os.WriteFile(auditPath, append(append(existingJSON, '\n'), []byte(truncatedHalf)...), 0o600); err != nil {
		t.Fatal(err)
	}

	// Simulate service restart: creating PolicyController opens the existing audit file and emits service_start.
	restartTime := start.Add(10 * time.Minute)
	clk := newFakePolicyClock(restartTime)
	daemon := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
	ctrl := newPolicyControllerWithClock(dir, daemon, clk)
	ctrl.logf = func(string, ...any) {}
	defer ctrl.Shutdown()

	rep, err := ctrl.GetAuditReport(24)
	if err != nil {
		t.Fatalf("GetAuditReport: %v", err)
	}
	if rep.CorruptLines != 1 {
		t.Fatalf("expected exactly 1 corrupt line (the crash half-line), got %d", rep.CorruptLines)
	}
	if rep.EventCounts["phase_change"] != 1 {
		t.Fatalf("expected existing phase_change event preserved, got %d", rep.EventCounts["phase_change"])
	}
	if rep.EventCounts["service_start"] != 1 {
		t.Fatalf("service_start was corrupted by missing trailing newline! event_counts=%v", rep.EventCounts)
	}

	// Verify normal rotatingFile behavior is unchanged (does NOT insert a newline on open).
	normalPath := filepath.Join(dir, "twui-helper.log")
	if err := os.WriteFile(normalPath, []byte("half-line"), 0o644); err != nil {
		t.Fatal(err)
	}
	rf, err := newRotatingFileWithOptions(normalPath, 1024, defaultLogMaxBackups, 0o644)
	if err != nil {
		t.Fatalf("newRotatingFileWithOptions: %v", err)
	}
	if _, err := rf.Write([]byte("-tail\n")); err != nil {
		t.Fatalf("rf.Write: %v", err)
	}
	_ = rf.Close()
	gotNormal, err := os.ReadFile(normalPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotNormal) != "half-line-tail\n" {
		t.Fatalf("normal rotatingFile behavior changed: got %q, want %q", string(gotNormal), "half-line-tail\n")
	}
}

func TestAuditLogConcurrentRotationAndReadNoMissingRecords(t *testing.T) {
	baseTime := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

	// Run multiple fast rounds where total writes stay within maxBackups capacity
	// (so no written record is ever evicted), while triggering frequent rotations
	// concurrently with StreamAuditLog and GetAuditReport reads.
	const (
		rounds          = 40
		recordsPerRound = 24
	)

	for round := 0; round < rounds; round++ {
		dir := t.TempDir()
		clk := newFakePolicyClock(baseTime.Add(time.Hour))
		daemon := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		ctrl := newPolicyControllerWithClock(dir, daemon, clk)
		ctrl.logf = func(string, ...any) {}
		// Each event JSON line is ~118 bytes. With maxBytes=650 (5 lines/file) and
		// maxBackups=5 (6 files total = 30 lines capacity), 24 records trigger 4
		// rotations while NEVER evicting the oldest record!
		ctrl.auditWriter.maxBytes = 650
		ctrl.auditWriter.maxBackups = defaultAuditMaxBackups

		var written atomic.Int64
		var stopReaders atomic.Bool
		errCh := make(chan error, 8)
		var wg sync.WaitGroup

		// Launch concurrent readers calling StreamAuditLog and GetAuditReport.
		for r := 0; r < 2; r++ {
			wg.Add(1)
			go func(readerID int) {
				defer wg.Done()
				for !stopReaders.Load() {
					minSeq := int(written.Load())
					var buf bytes.Buffer
					if err := ctrl.StreamAuditLog(&buf, 2); err != nil {
						errCh <- fmt.Errorf("round %d reader %d StreamAuditLog: %w", round, readerID, err)
						return
					}
					seen := make(map[int]bool, recordsPerRound)
					for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
						if line == "" {
							continue
						}
						var ev AuditEventRecord
						if err := json.Unmarshal([]byte(line), &ev); err != nil {
							errCh <- fmt.Errorf("round %d reader %d bad json %q: %w", round, readerID, line, err)
							return
						}
						var seq int
						if _, err := fmt.Sscanf(ev.Event, "seq_%04d", &seq); err == nil {
							seen[seq] = true
						}
					}
					for s := 0; s < minSeq; s++ {
						if !seen[s] {
							errCh <- fmt.Errorf("round %d reader %d missed already-written record seq_%04d (minSeq=%d, seen=%d)",
								round, readerID, s, minSeq, len(seen))
							return
						}
					}

					// Also exercise GetAuditReport concurrently under -race.
					if readerID == 0 {
						minRepSeq := int(written.Load())
						rep, err := ctrl.GetAuditReport(2)
						if err != nil {
							errCh <- fmt.Errorf("round %d reader %d GetAuditReport: %w", round, readerID, err)
							return
						}
						for s := 0; s < minRepSeq; s++ {
							name := fmt.Sprintf("seq_%04d", s)
							if rep.EventCounts[name] < 1 {
								errCh <- fmt.Errorf("round %d reader %d report missed already-written %s (minSeq=%d)",
									round, readerID, name, minRepSeq)
								return
							}
						}
					}
				}
			}(r)
		}

		// Writer rapidly appends records, causing multiple rotations.
		for seq := 0; seq < recordsPerRound; seq++ {
			rec := AuditEventRecord{
				V:      auditSchemaVersion,
				Type:   "event",
				TS:     baseTime.Add(time.Duration(seq) * time.Second).UTC().Format(time.RFC3339),
				Event:  fmt.Sprintf("seq_%04d", seq),
				Detail: "concurrent-rotation-payload-padding",
			}
			if err := ctrl.auditWriter.WriteRecord(rec); err != nil {
				stopReaders.Store(true)
				wg.Wait()
				t.Fatalf("round %d WriteRecord(%d): %v", round, seq, err)
			}
			written.Store(int64(seq + 1))
		}

		stopReaders.Store(true)
		wg.Wait()
		_ = ctrl.auditWriter.Close()
		close(errCh)

		for err := range errCh {
			t.Fatal(err)
		}
		if _, err := os.Stat(ctrl.auditPath + ".4"); err != nil {
			t.Fatalf("round %d expected rotation through .4 backup: %v", round, err)
		}
	}

	// Verify auditLogWriter.mu is NOT held while reading or parsing file contents.
	t.Run("writer_lock_released_before_reading", func(t *testing.T) {
		dir := t.TempDir()
		w := newAuditLogWriter(filepath.Join(dir, auditFileName))
		defer func() { _ = w.Close() }()
		if err := w.WriteRecord(AuditEventRecord{
			V:     auditSchemaVersion,
			Type:  "event",
			TS:    baseTime.UTC().Format(time.RFC3339),
			Event: "lock_check",
		}); err != nil {
			t.Fatal(err)
		}
		recordsSeen := 0
		if _, err := streamAuditFilesWithWriter(w, w.path, w.maxBackups, func(_ time.Time, _ auditLineHeader, _ []byte) error {
			recordsSeen++
			if !w.mu.TryLock() {
				return errors.New("auditLogWriter.mu must NOT be held while reading/parsing audit records")
			}
			w.mu.Unlock()
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if recordsSeen != 1 {
			t.Fatalf("expected 1 record seen, got %d", recordsSeen)
		}
	})
}

func TestAuditRecoveryAfterUnreachableUnlimitedAccounting(t *testing.T) {
	readIntervals := func(t *testing.T, dir string) []AuditIntervalRecord {
		t.Helper()
		raw, err := os.ReadFile(filepath.Join(dir, auditFileName))
		if err != nil {
			t.Fatalf("read audit log: %v", err)
		}
		var out []AuditIntervalRecord
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			if line == "" {
				continue
			}
			var hdr auditLineHeader
			if err := json.Unmarshal([]byte(line), &hdr); err != nil {
				t.Fatalf("unmarshal header: %v", err)
			}
			if hdr.Type == "interval" {
				var iv AuditIntervalRecord
				if err := json.Unmarshal([]byte(line), &iv); err != nil {
					t.Fatalf("unmarshal interval: %v", err)
				}
				out = append(out, iv)
			}
		}
		return out
	}

	findUnlimitedCheck := func(t *testing.T, rep AuditReport) AuditCheckResult {
		t.Helper()
		for _, ch := range rep.Checks {
			if ch.ID == "unlimited_duration" {
				return ch
			}
		}
		t.Fatalf("unlimited_duration check not found in report: %+v", rep.Checks)
		return AuditCheckResult{}
	}

	setupController := func(t *testing.T) (string, *fakePolicyClock, *fakePolicyDaemon, *PolicyController) {
		t.Helper()
		dir := t.TempDir()
		start := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
		clk := newFakePolicyClock(start)
		daemon := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		ctrl := newPolicyControllerWithClock(dir, daemon, clk)
		ctrl.logf = func(string, ...any) {}
		ctrl.saveLedgerFn = func(string, *UsageLedger) error { return nil }

		ctx := context.Background()
		if _, err := ctrl.ApplyPatch(ctx, PolicyPatchRequest{
			Enabled: boolPtr(true),
			Config: &PolicyConfigPatch{
				Instant:   &InstantRuleConfigPatch{MaxKBps: intPtr(400)},
				Periods:   &PeriodsRuleConfigPatch{Enabled: boolPtr(false)},
				Sustained: &SustainedRuleConfigPatch{Enabled: boolPtr(false)},
				Daily:     &WindowBudgetRuleConfigPatch{Enabled: boolPtr(false)},
				Monthly:   &WindowBudgetRuleConfigPatch{Enabled: boolPtr(false)},
			},
		}); err != nil {
			t.Fatalf("enable failed: %v", err)
		}
		// One normal 30s tick to establish an active covered baseline.
		clk.Advance(30 * time.Second)
		daemon.addUpload(1_000_000, 30)
		if err := ctrl.StepOnce(ctx); err != nil {
			t.Fatalf("initial tick failed: %v", err)
		}
		return dir, clk, daemon, ctrl
	}

	t.Run("single_unreachable_recover_unlimited_warns", func(t *testing.T) {
		dir, clk, daemon, ctrl := setupController(t)
		ctx := context.Background()

		// 1 failed poll (30s unreachable).
		daemon.getStatsErr = errors.New("dial tcp 127.0.0.1:9093: connect: connection refused")
		clk.Advance(30 * time.Second)
		_ = ctrl.StepOnce(ctx)

		// Daemon restarts and recovers 28s later with persisted speed-limit-up-enabled=false.
		daemon.getStatsErr = nil
		daemon.stats.CumulativeSessionCount++
		daemon.stats.CurrentUploadedBytes = 2_000_000
		daemon.stats.CurrentSecondsActive = 10
		daemon.session.SpeedLimitUpEnabled = false
		daemon.session.SpeedLimitUp = 0
		daemon.session.AltSpeedEnabled = false
		clk.Advance(28 * time.Second)
		if err := ctrl.StepOnce(ctx); err != nil {
			t.Fatalf("recovery tick failed: %v", err)
		}

		ctrl.Shutdown()

		intervals := readIntervals(t, dir)
		if len(intervals) != 1 {
			t.Fatalf("expected 1 interval, got %d", len(intervals))
		}
		iv := intervals[0]
		if iv.UnlimitedSec != 28 {
			t.Fatalf("unlimited_sec = %d, want 28", iv.UnlimitedSec)
		}
		if iv.UnreachableSec != 58 {
			t.Fatalf("unreachable_sec = %d, want 58", iv.UnreachableSec)
		}
		if iv.CoveredSec != 30 {
			t.Fatalf("covered_sec = %d, want 30", iv.CoveredSec)
		}
		if iv.DurationSec != 88 {
			t.Fatalf("duration_sec = %d, want 88", iv.DurationSec)
		}
		if iv.EffectiveMinKBps != 0 {
			t.Fatalf("effective_min_kbps = %d, want 0", iv.EffectiveMinKBps)
		}
		if !iv.GapOverspeedExempt || iv.AllowedGapBytes != 0 {
			t.Fatalf("gap semantics changed: exempt=%v allowed_gap_bytes=%d", iv.GapOverspeedExempt, iv.AllowedGapBytes)
		}

		rep, err := ctrl.GetAuditReport(24)
		if err != nil {
			t.Fatalf("GetAuditReport: %v", err)
		}
		ch := findUnlimitedCheck(t, rep)
		if ch.Level != "warn" || ch.Measured != 28 {
			t.Fatalf("unlimited_duration check = {level:%s measured:%v}, want {level:warn measured:28}", ch.Level, ch.Measured)
		}
	})

	t.Run("multiple_unreachable_recover_unlimited_counts_only_last_segment", func(t *testing.T) {
		dir, clk, daemon, ctrl := setupController(t)
		ctx := context.Background()

		// 3 failed polls (3 * 30s = 90s unreachable while daemon is down).
		daemon.getStatsErr = errors.New("dial tcp 127.0.0.1:9093: connect: connection refused")
		for i := 0; i < 3; i++ {
			clk.Advance(30 * time.Second)
			_ = ctrl.StepOnce(ctx)
		}

		// Daemon recovers 28s after the last failed poll with upload limit disabled.
		daemon.getStatsErr = nil
		daemon.stats.CumulativeSessionCount++
		daemon.stats.CurrentUploadedBytes = 2_000_000
		daemon.stats.CurrentSecondsActive = 10
		daemon.session.SpeedLimitUpEnabled = false
		daemon.session.SpeedLimitUp = 0
		daemon.session.AltSpeedEnabled = false
		clk.Advance(28 * time.Second)
		if err := ctrl.StepOnce(ctx); err != nil {
			t.Fatalf("recovery tick failed: %v", err)
		}

		ctrl.Shutdown()

		intervals := readIntervals(t, dir)
		if len(intervals) != 1 {
			t.Fatalf("expected 1 interval, got %d", len(intervals))
		}
		iv := intervals[0]
		if iv.UnlimitedSec != 28 {
			t.Fatalf("unlimited_sec = %d, want 28 (only final recovery segment)", iv.UnlimitedSec)
		}
		if iv.UnreachableSec != 118 {
			t.Fatalf("unreachable_sec = %d, want 118", iv.UnreachableSec)
		}
		if iv.CoveredSec != 30 || iv.DurationSec != 148 {
			t.Fatalf("covered=%d duration=%d, want 30/148", iv.CoveredSec, iv.DurationSec)
		}
		if iv.EffectiveMinKBps != 0 {
			t.Fatalf("effective_min_kbps = %d, want 0", iv.EffectiveMinKBps)
		}
		if !iv.GapOverspeedExempt || iv.AllowedGapBytes != 0 {
			t.Fatalf("gap semantics changed: exempt=%v allowed_gap_bytes=%d", iv.GapOverspeedExempt, iv.AllowedGapBytes)
		}
	})

	t.Run("recover_still_limited_counts_zero_unlimited", func(t *testing.T) {
		dir, clk, daemon, ctrl := setupController(t)
		ctx := context.Background()

		// 1 failed poll (30s unreachable).
		daemon.getStatsErr = errors.New("dial tcp 127.0.0.1:9093: connect: connection refused")
		clk.Advance(30 * time.Second)
		_ = ctrl.StepOnce(ctx)

		// Recover 28s later with speed limit still active at 400 KB/s.
		daemon.getStatsErr = nil
		daemon.session.SpeedLimitUpEnabled = true
		daemon.session.SpeedLimitUp = 400
		daemon.session.AltSpeedEnabled = false
		clk.Advance(28 * time.Second)
		if err := ctrl.StepOnce(ctx); err != nil {
			t.Fatalf("recovery tick failed: %v", err)
		}

		ctrl.Shutdown()

		intervals := readIntervals(t, dir)
		if len(intervals) != 1 {
			t.Fatalf("expected 1 interval, got %d", len(intervals))
		}
		iv := intervals[0]
		if iv.UnlimitedSec != 0 {
			t.Fatalf("unlimited_sec = %d, want 0", iv.UnlimitedSec)
		}
		if iv.UnreachableSec != 58 || iv.CoveredSec != 30 || iv.DurationSec != 88 {
			t.Fatalf("unreachable=%d covered=%d duration=%d, want 58/30/88", iv.UnreachableSec, iv.CoveredSec, iv.DurationSec)
		}
		if iv.EffectiveMinKBps != 400 {
			t.Fatalf("effective_min_kbps = %d, want 400", iv.EffectiveMinKBps)
		}
		wantGapBytes := int64(58) * 400 * 1000
		if iv.GapOverspeedExempt || iv.AllowedGapBytes != wantGapBytes {
			t.Fatalf("gap semantics changed: exempt=%v allowed_gap_bytes=%d want=%d", iv.GapOverspeedExempt, iv.AllowedGapBytes, wantGapBytes)
		}

		rep, err := ctrl.GetAuditReport(24)
		if err != nil {
			t.Fatalf("GetAuditReport: %v", err)
		}
		ch := findUnlimitedCheck(t, rep)
		if ch.Level != "pass" || ch.Measured != 0 {
			t.Fatalf("unlimited_duration check = {level:%s measured:%v}, want {level:pass measured:0}", ch.Level, ch.Measured)
		}
	})

	t.Run("recover_with_alt_speed_enabled_counts_zero_unlimited", func(t *testing.T) {
		dir, clk, daemon, ctrl := setupController(t)
		ctx := context.Background()

		// 1 failed poll (30s unreachable).
		daemon.getStatsErr = errors.New("dial tcp 127.0.0.1:9093: connect: connection refused")
		clk.Advance(30 * time.Second)
		_ = ctrl.StepOnce(ctx)

		// Recover 28s later with alt-speed enabled (even though normal speed-limit-up is disabled).
		daemon.getStatsErr = nil
		daemon.session.AltSpeedEnabled = true
		daemon.session.AltSpeedUp = 80
		daemon.session.SpeedLimitUpEnabled = false
		daemon.session.SpeedLimitUp = 0
		clk.Advance(28 * time.Second)
		if err := ctrl.StepOnce(ctx); err != nil {
			t.Fatalf("recovery tick failed: %v", err)
		}

		ctrl.Shutdown()

		intervals := readIntervals(t, dir)
		if len(intervals) != 1 {
			t.Fatalf("expected 1 interval, got %d", len(intervals))
		}
		iv := intervals[0]
		if iv.UnlimitedSec != 0 {
			t.Fatalf("unlimited_sec = %d, want 0", iv.UnlimitedSec)
		}
		if iv.UnreachableSec != 58 || iv.CoveredSec != 30 || iv.DurationSec != 88 {
			t.Fatalf("unreachable=%d covered=%d duration=%d, want 58/30/88", iv.UnreachableSec, iv.CoveredSec, iv.DurationSec)
		}
		if iv.EffectiveMinKBps != 400 {
			t.Fatalf("effective_min_kbps = %d, want 400", iv.EffectiveMinKBps)
		}
		if !iv.GapOverspeedExempt || iv.AllowedGapBytes != 0 {
			t.Fatalf("gap semantics changed: exempt=%v allowed_gap_bytes=%d", iv.GapOverspeedExempt, iv.AllowedGapBytes)
		}

		rep, err := ctrl.GetAuditReport(24)
		if err != nil {
			t.Fatalf("GetAuditReport: %v", err)
		}
		ch := findUnlimitedCheck(t, rep)
		if ch.Level != "pass" || ch.Measured != 0 {
			t.Fatalf("unlimited_duration check = {level:%s measured:%v}, want {level:pass measured:0}", ch.Level, ch.Measured)
		}
	})
}
