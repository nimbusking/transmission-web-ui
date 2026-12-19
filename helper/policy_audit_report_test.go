package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func findCheck(t *testing.T, rep AuditReport, id string) AuditCheckResult {
	t.Helper()
	for _, ch := range rep.Checks {
		if ch.ID == id {
			return ch
		}
	}
	t.Fatalf("check %q not found in report checks: %+v", id, rep.Checks)
	return AuditCheckResult{}
}

func makeHealthy48hAuditFixture(start time.Time) ([]parsedAuditInterval, map[string]int64, time.Time) {
	// 48 hours = 576 5-minute intervals at steady 60 KB/s (well within 1h=1GB, 24h=10GB, 30d=250GB).
	// Daily raw = 60,000 * 86400 = 5,184,000,000 B (~5.18 GB, est ~5.70 GB).
	const count = 48 * 12
	ivs := make([]parsedAuditInterval, 0, count)
	daily := map[string]int64{}
	cur := start
	for i := 0; i < count; i++ {
		next := cur.Add(5 * time.Minute)
		raw := int64(60 * 1000 * 300) // 18 MB
		rec := AuditIntervalRecord{
			V:                  1,
			Type:               "interval",
			TS:                 next.UTC().Format(time.RFC3339),
			Start:              cur.UTC().Format(time.RFC3339),
			End:                next.UTC().Format(time.RFC3339),
			DurationSec:        300,
			CoveredSec:         300,
			RawBytes:           raw,
			AllowedBytes:       raw,
			EffectiveMinKBps:   60,
			EffectiveMaxKBps:   60,
			TargetMinKBps:      60,
			TargetMaxKBps:      60,
			LayerSec:           map[string]int64{"daily": 300},
			HourlyBudgetBytes:  1_000_000_000,
			DailyBudgetBytes:   10_000_000_000,
			MonthlyBudgetBytes: 250_000_000_000,
			FloorKBps:          30,
		}
		ivs = append(ivs, parsedAuditInterval{rec: rec, start: cur, end: next})
		dayKey := cur.In(start.Location()).Format("2006-01-02")
		daily[dayKey] += raw
		cur = next
	}
	return ivs, daily, cur
}

func TestAuditReport48hAnd720hFrom90DaySimulationPasses(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)
	cfg := DefaultPolicyConfig()
	dir := t.TempDir()
	ctrl, daemon, clk := newSimController(t, dir, start, cfg)
	ctrl.logf = func(string, ...any) {}
	ctx := context.Background()

	// Run full 90-day simulation (also triggering 5 MiB audit log rotation into .1/.2),
	// then verify both a 48h report and a 720h (30-day) report conclude "pass" with no false positives.
	for tick := 0; tick < simTicks90d; tick++ {
		actualKBps := daemon.session.SpeedLimitUp
		rawBytes := int64(actualKBps) * 1000 * simStepSec
		clk.Advance(simStepSec * time.Second)
		daemon.addUpload(rawBytes, simStepSec)
		if err := ctrl.StepOnce(ctx); err != nil {
			t.Fatalf("tick %d: %v", tick, err)
		}
	}
	// Verify audit file rotated across backup files during 90 days.
	if _, err := os.Stat(filepath.Join(dir, auditFileName+".1")); err != nil {
		t.Fatalf("expected 90-day simulation to rotate audit log into .1: %v", err)
	}
	// Publish latest daily totals cache.
	ctrl.syncHistoryCacheLocked(clk.Now())

	// 1. 48-hour report must be verdict="pass" (no false positives!), 30d window marked "not_covered".
	rep48, err := ctrl.GetAuditReport(48)
	if err != nil {
		t.Fatalf("GetAuditReport(48): %v", err)
	}
	if rep48.Verdict != "pass" {
		b, _ := json.MarshalIndent(rep48, "", "  ")
		t.Fatalf("48h healthy simulation report verdict = %q, want \"pass\":\n%s", rep48.Verdict, string(b))
	}
	if rep48.CorruptLines != 0 {
		t.Fatalf("expected 0 corrupt lines, got %d", rep48.CorruptLines)
	}
	if ch := findCheck(t, rep48, "window_1h"); ch.Level != "pass" {
		t.Fatalf("window_1h = %+v, want pass", ch)
	}
	if ch := findCheck(t, rep48, "window_24h"); ch.Level != "pass" {
		t.Fatalf("window_24h = %+v, want pass", ch)
	}
	if ch := findCheck(t, rep48, "window_30d"); ch.Level != "not_covered" {
		t.Fatalf("window_30d on 48h report = %+v, want not_covered", ch)
	}
	if ch := findCheck(t, rep48, "ledger_reconciliation"); ch.Level != "pass" {
		t.Fatalf("ledger_reconciliation = %+v, want pass", ch)
	}
	if rep48.Summary.TotalRawBytes <= 0 || rep48.Summary.AvgSpeedKBps <= 0 || rep48.Summary.MaxSpeedKBps <= 0 || len(rep48.Summary.LayerShare) == 0 {
		t.Fatalf("summary metrics incomplete: %+v", rep48.Summary)
	}

	// 2. 720-hour (30-day) report must also pass AND complete well within 2 seconds!
	t0 := time.Now()
	rep720, err := ctrl.GetAuditReport(720)
	elapsed := time.Since(t0)
	if err != nil {
		t.Fatalf("GetAuditReport(720): %v", err)
	}
	t.Logf("720h report generated in %s (intervals=%d, verdict=%s)", elapsed, rep720.Summary.IntervalCount, rep720.Verdict)
	if elapsed >= 2*time.Second {
		t.Fatalf("720h report took %s, must finish in < 2s", elapsed)
	}
	if rep720.Verdict != "pass" {
		b, _ := json.MarshalIndent(rep720, "", "  ")
		t.Fatalf("720h healthy simulation report verdict = %q, want \"pass\":\n%s", rep720.Verdict, string(b))
	}
	if ch := findCheck(t, rep720, "window_30d"); ch.Level != "pass" {
		t.Fatalf("window_30d on 720h report = %+v, want pass", ch)
	}
	if !rep720.Summary.MaxWindowUsage.Monthly.Covered {
		t.Fatalf("expected monthly peak covered=true on 720h report")
	}

	// Verify snake_case JSON keys cleanly.
	rawJSON, err := json.Marshal(rep48)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		`"verdict":`, `"requested_hours":`, `"requested_start":`, `"requested_end":`,
		`"covered_start":`, `"covered_end":`, `"active_seconds":`, `"covered_seconds":`,
		`"coverage_percent":`, `"corrupt_lines":`, `"checks":`, `"anomaly_total":`,
		`"gaps":`, `"event_counts":`, `"summary":`, `"total_raw_bytes":`,
		`"avg_speed_kbps":`, `"max_speed_kbps":`, `"layer_share":`, `"max_window_usage":`,
	} {
		if !strings.Contains(string(rawJSON), key) {
			t.Fatalf("report JSON missing snake_case key %s", key)
		}
	}
}

func TestAuditReportFaultInjectionAllRequiredCases(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	start := time.Date(2026, 2, 1, 0, 0, 0, 0, loc)

	// 1a. 账本少计 (ledger daily total undercounted > 2%) -> ledger_reconciliation fail!
	t.Run("fault_ledger_undercount_reconciliation", func(t *testing.T) {
		ivs, daily, end := makeHealthy48hAuditFixture(start)
		// Undercount day 1 by 10% in the ledger!
		day1 := start.Format("2006-01-02")
		daily[day1] = daily[day1] * 90 / 100

		rep := computeAuditReport(ivs, nil, nil, 0, end, 48, daily)
		ch := findCheck(t, rep, "ledger_reconciliation")
		if ch.Level != "fail" || rep.Verdict != "fail" {
			t.Fatalf("expected ledger_reconciliation=fail & verdict=fail, got check=%+v verdict=%s", ch, rep.Verdict)
		}
		if len(ch.Anomalies) != 1 || ch.AnomalyTotal != 1 {
			t.Fatalf("expected 1 ledger mismatch anomaly, got %+v", ch)
		}
	})

	// 1b. 账本少计导致真实上传超出 1h/24h 窗口上界 (end-to-end with real controller where ledger undercounts!)
	t.Run("fault_ledger_undercount_causes_window_upper_bound_fail", func(t *testing.T) {
		dir := t.TempDir()
		cfg := DefaultPolicyConfig()
		cfg.Instant.MaxKBps = 500
		cfg.Periods.Enabled = false
		cfg.Sustained.Enabled = false
		ctrl, daemon, clk := newSimController(t, dir, start, cfg)
		ctrl.logf = func(string, ...any) {}
		ctx := context.Background()

		// Run 48 hours, but sabotage the ledger every tick so it forgets uploaded bytes!
		// Policy thinks usage is 0 -> keeps writing 500 KB/s -> actual audit upload blows past 1h & 24h upper bounds!
		for tick := 0; tick < 48*120; tick++ {
			actualKBps := daemon.session.SpeedLimitUp
			rawBytes := int64(actualKBps) * 1000 * simStepSec
			clk.Advance(simStepSec * time.Second)
			daemon.addUpload(rawBytes, simStepSec)
			if err := ctrl.StepOnce(ctx); err != nil {
				t.Fatalf("tick %d: %v", tick, err)
			}
			// Inject ledger undercount bug: wipe bucket & daily counters inside ledger!
			ctrl.ledger.ring = [bucketRingSize]LedgerBucket{}
			ctrl.ledger.invalidateCaches()
			ctrl.ledger.dailyTotals = map[string]*DailyUsageEntry{}
		}
		ctrl.syncHistoryCacheLocked(clk.Now())

		rep, err := ctrl.GetAuditReport(48)
		if err != nil {
			t.Fatalf("GetAuditReport: %v", err)
		}
		if rep.Verdict != "fail" {
			t.Fatalf("expected verdict=fail when ledger undercounts, got %s", rep.Verdict)
		}
		if ch := findCheck(t, rep, "window_1h"); ch.Level != "fail" {
			t.Fatalf("expected window_1h=fail from audit intervals despite wiped ledger, got %+v", ch)
		}
		if ch := findCheck(t, rep, "window_24h"); ch.Level != "fail" {
			t.Fatalf("expected window_24h=fail from audit intervals despite wiped ledger, got %+v", ch)
		}
		if ch := findCheck(t, rep, "ledger_reconciliation"); ch.Level != "fail" {
			t.Fatalf("expected ledger_reconciliation=fail, got %+v", ch)
		}
	})

	// 2. 不限速 (>120s -> fail, <=120s -> warn)
	t.Run("fault_unlimited_fail_and_warn", func(t *testing.T) {
		ivs, daily, end := makeHealthy48hAuditFixture(start)
		// Inject 150s unlimited (> 120s) while not overridden.
		ivs[10].rec.UnlimitedSec = 150
		repFail := computeAuditReport(ivs, nil, nil, 0, end, 48, daily)
		ch := findCheck(t, repFail, "unlimited_duration")
		if ch.Level != "fail" || repFail.Verdict != "fail" || ch.Measured != 150 || len(ch.Anomalies) != 1 {
			t.Fatalf("expected unlimited fail (150s), got check=%+v verdict=%s", ch, repFail.Verdict)
		}

		// Inject 30s unlimited (<= 120s, e.g. brief daemon restart window) -> warn only.
		ivs[10].rec.UnlimitedSec = 30
		repWarn := computeAuditReport(ivs, nil, nil, 0, end, 48, daily)
		chW := findCheck(t, repWarn, "unlimited_duration")
		if chW.Level != "warn" || repWarn.Verdict != "warn" || chW.Measured != 30 {
			t.Fatalf("expected unlimited warn (30s), got check=%+v verdict=%s", chW, repWarn.Verdict)
		}
	})

	// 3. 连续超速 (2 consecutive intervals > 1.25x allowed -> fail)
	t.Run("fault_consecutive_overspeed_fail", func(t *testing.T) {
		ivs, daily, end := makeHealthy48hAuditFixture(start)
		for _, idx := range []int{20, 21} {
			delta := ivs[idx].rec.AllowedBytes // make raw = 2.0x allowed (> 1.25x)
			ivs[idx].rec.RawBytes += delta
			dayKey := ivs[idx].start.In(loc).Format("2006-01-02")
			daily[dayKey] += delta
		}
		rep := computeAuditReport(ivs, nil, nil, 0, end, 48, daily)
		ch := findCheck(t, rep, "overspeed")
		if ch.Level != "fail" || rep.Verdict != "fail" || ch.Measured != 2 || ch.AnomalyTotal != 2 {
			t.Fatalf("expected consecutive overspeed fail, got check=%+v verdict=%s", ch, rep.Verdict)
		}
	})

	// 4. 单段超速 (1 interval > 1.25x allowed -> warn)
	t.Run("fault_single_overspeed_warn", func(t *testing.T) {
		ivs, daily, end := makeHealthy48hAuditFixture(start)
		delta := ivs[20].rec.AllowedBytes / 2 // raw = 1.5x allowed (> 1.25x)
		ivs[20].rec.RawBytes += delta
		daily[ivs[20].start.In(loc).Format("2006-01-02")] += delta
		rep := computeAuditReport(ivs, nil, nil, 0, end, 48, daily)
		ch := findCheck(t, rep, "overspeed")
		if ch.Level != "warn" || rep.Verdict != "warn" || ch.Measured != 1 || ch.AnomalyTotal != 1 {
			t.Fatalf("expected single overspeed warn, got check=%+v verdict=%s", ch, rep.Verdict)
		}
	})

	// 5. 断联 (unreachable -> warn)
	t.Run("fault_unreachable_warn", func(t *testing.T) {
		ivs, daily, end := makeHealthy48hAuditFixture(start)
		ivs[30].rec.UnreachableSec = 60
		ivs[30].rec.CoveredSec = 240
		evs := []parsedAuditEvent{
			{rec: AuditEventRecord{V: 1, Type: "event", TS: ivs[30].start.UTC().Format(time.RFC3339), Event: "unreachable_start"}, ts: ivs[30].start},
			{rec: AuditEventRecord{V: 1, Type: "event", TS: ivs[30].start.Add(60 * time.Second).UTC().Format(time.RFC3339), Event: "unreachable_end"}, ts: ivs[30].start.Add(60 * time.Second)},
		}
		rep := computeAuditReport(ivs, evs, nil, 0, end, 48, daily)
		ch := findCheck(t, rep, "state_anomalies")
		if ch.Level != "warn" || rep.Verdict != "warn" || rep.EventCounts["unreachable_start"] != 1 {
			t.Fatalf("expected unreachable warn, got check=%+v verdict=%s events=%v", ch, rep.Verdict, rep.EventCounts)
		}
	})

	// 6. 数据缺口 (coverage < 95% -> warn + gaps listed; window w/ gap only warns even if over upper bound)
	t.Run("fault_data_gap_warn_and_lists_gaps", func(t *testing.T) {
		ivs, _, end := makeHealthy48hAuditFixture(start)
		// Remove 4 hours (48 intervals) in the middle -> coverage = 44/48 = 91.67% < 95%.
		gapStart := ivs[100].start
		gapEnd := ivs[148].start
		removed := append([]parsedAuditInterval(nil), ivs[:100]...)
		removed = append(removed, ivs[148:]...)
		// Recompute daily totals for remaining intervals so ledger reconciliation stays clean.
		dailyClean := map[string]int64{}
		for _, iv := range removed {
			dailyClean[iv.start.In(loc).Format("2006-01-02")] += iv.rec.RawBytes
		}
		rep := computeAuditReport(removed, nil, nil, 0, end, 48, dailyClean)
		ch := findCheck(t, rep, "data_coverage")
		if ch.Level != "warn" || rep.Verdict != "warn" || rep.CoveragePercent >= 95.0 {
			t.Fatalf("expected data_coverage warn (<95%%), got check=%+v cov=%.2f verdict=%s", ch, rep.CoveragePercent, rep.Verdict)
		}
		if rep.GapTotal != 1 || len(rep.Gaps) != 1 || rep.Gaps[0].DurationSec != int64(gapEnd.Sub(gapStart).Seconds()) {
			t.Fatalf("expected 1 gap of 4h, got total=%d gaps=%+v", rep.GapTotal, rep.Gaps)
		}

		// Also verify: a window containing estimated data that exceeds upper bound MUST warn, NOT fail (D12).
		ivsEst, dailyEst, endEst := makeHealthy48hAuditFixture(start)
		ivsEst[5].rec.RawBytes = 1_500_000_000 // > 1h upper bound (~1.12 GB)
		ivsEst[5].rec.Estimated = true
		dailyEst[ivsEst[5].start.In(loc).Format("2006-01-02")] += 1_500_000_000 - 18_000_000
		repEst := computeAuditReport(ivsEst, nil, nil, 0, endEst, 48, dailyEst)
		ch1h := findCheck(t, repEst, "window_1h")
		if ch1h.Level != "warn" {
			t.Fatalf("window with estimated data exceeding upper bound must warn (not fail), got %+v", ch1h)
		}
	})

	// 7. 持续写入失败 (>10 min -> fail) & 偶发写入失败 (-> warn)
	t.Run("fault_write_failures_continuous_fail_and_sporadic_warn", func(t *testing.T) {
		ivs, daily, end := makeHealthy48hAuditFixture(start)
		// Continuous write_failed events every 30s for 12 minutes (25 events, span = 720s > 600s).
		var evs []parsedAuditEvent
		baseT := ivs[40].start
		for i := 0; i <= 24; i++ {
			ts := baseT.Add(time.Duration(i) * 30 * time.Second)
			evs = append(evs, parsedAuditEvent{
				rec: AuditEventRecord{V: 1, Type: "event", TS: ts.UTC().Format(time.RFC3339), Event: "write_failed"},
				ts:  ts,
			})
		}
		ivs[40].rec.Writes, ivs[40].rec.WriteFailures = 10, 10
		ivs[41].rec.Writes, ivs[41].rec.WriteFailures = 10, 10
		ivs[42].rec.Writes, ivs[42].rec.WriteFailures = 5, 5

		repFail := computeAuditReport(ivs, evs, nil, 0, end, 48, daily)
		ch := findCheck(t, repFail, "write_reliability")
		if ch.Level != "fail" || repFail.Verdict != "fail" || ch.Measured <= 600 {
			t.Fatalf("expected write_reliability fail (>600s), got check=%+v verdict=%s", ch, repFail.Verdict)
		}

		// Sporadic single write failure -> warn.
		ivs2, daily2, end2 := makeHealthy48hAuditFixture(start)
		ivs2[40].rec.Writes, ivs2[40].rec.WriteFailures = 2, 1
		evs2 := []parsedAuditEvent{
			{rec: AuditEventRecord{V: 1, Type: "event", TS: ivs2[40].start.UTC().Format(time.RFC3339), Event: "readback_failed"}, ts: ivs2[40].start},
		}
		repWarn := computeAuditReport(ivs2, evs2, nil, 0, end2, 48, daily2)
		chW := findCheck(t, repWarn, "write_reliability")
		if chW.Level != "warn" || repWarn.Verdict != "warn" {
			t.Fatalf("expected sporadic write_reliability warn, got check=%+v verdict=%s", chW, repWarn.Verdict)
		}
	})

	// 8. 外部改动 (external_modification -> warn)
	t.Run("fault_external_modification_warn", func(t *testing.T) {
		ivs, daily, end := makeHealthy48hAuditFixture(start)
		evTS := ivs[50].start.Add(30 * time.Second)
		evs := []parsedAuditEvent{
			{rec: AuditEventRecord{V: 1, Type: "event", TS: evTS.UTC().Format(time.RFC3339), Event: "external_modification"}, ts: evTS},
		}
		rep := computeAuditReport(ivs, evs, nil, 0, end, 48, daily)
		ch := findCheck(t, rep, "state_anomalies")
		if ch.Level != "warn" || rep.Verdict != "warn" || rep.EventCounts["external_modification"] != 1 {
			t.Fatalf("expected external_modification warn, got check=%+v verdict=%s events=%v", ch, rep.Verdict, rep.EventCounts)
		}
	})

	// 9. 残缺末行 (corrupt trailing line skipped and counted; continued append works!)
	t.Run("fault_corrupt_trailing_line_and_recovery_append", func(t *testing.T) {
		dir := t.TempDir()
		auditPath := filepath.Join(dir, auditFileName)
		ivs, daily, end := makeHealthy48hAuditFixture(start)

		// Write first half, then inject a truncated crash line without newline, then newline + second half.
		var buf bytes.Buffer
		for _, iv := range ivs[:200] {
			b, _ := json.Marshal(iv.rec)
			buf.Write(b)
			buf.WriteByte('\n')
		}
		buf.WriteString(`{"v":1,"type":"interval","ts":"2026-02-01T16:40:00Z","raw_byt`) // truncated mid-line!
		buf.WriteByte('\n')
		for _, iv := range ivs[200:] {
			b, _ := json.Marshal(iv.rec)
			buf.Write(b)
			buf.WriteByte('\n')
		}
		// Also leave a final truncated line with NO trailing newline!
		buf.WriteString(`{"v":1,"type":"event","ts":"2026-02-02`)
		if err := os.WriteFile(auditPath, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}

		rep, err := GenerateAuditReportFromFile(auditPath, end, 48, daily)
		if err != nil {
			t.Fatalf("GenerateAuditReportFromFile failed on corrupt lines: %v", err)
		}
		if rep.CorruptLines != 2 {
			t.Fatalf("expected corrupt_lines=2, got %d", rep.CorruptLines)
		}
		if rep.Summary.IntervalCount != len(ivs) {
			t.Fatalf("expected all %d valid intervals recovered, got %d", len(ivs), rep.Summary.IntervalCount)
		}
		if rep.Verdict != "pass" {
			t.Fatalf("expected verdict=pass after skipping corrupt lines, got %s", rep.Verdict)
		}
	})

	// 10. snapshot_invalid / target_mismatch -> fail, and < 24h -> insufficient
	t.Run("fault_snapshot_invalid_and_insufficient_24h", func(t *testing.T) {
		ivs, daily, end := makeHealthy48hAuditFixture(start)
		evs := []parsedAuditEvent{
			{rec: AuditEventRecord{V: 1, Type: "event", TS: ivs[10].start.UTC().Format(time.RFC3339), Event: "snapshot_invalid"}, ts: ivs[10].start},
		}
		rep := computeAuditReport(ivs, evs, nil, 0, end, 48, daily)
		if ch := findCheck(t, rep, "state_anomalies"); ch.Level != "fail" || rep.Verdict != "fail" {
			t.Fatalf("expected snapshot_invalid fail, got check=%+v verdict=%s", ch, rep.Verdict)
		}

		// Only 12 hours of healthy data -> verdict MUST be "insufficient" (never "pass" or "warn").
		ivs12h := ivs[:12*12]
		repIns := computeAuditReport(ivs12h, nil, nil, 0, start.Add(12*time.Hour), 48, daily)
		if repIns.Verdict != "insufficient" {
			t.Fatalf("expected verdict=insufficient for 12h active runtime, got %s", repIns.Verdict)
		}
	})
}

func TestAuditReportWindowBoundariesAnomalyCapAndRotatedFileMerge(t *testing.T) {
	loc := time.UTC
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, loc)

	// 1. Window boundary rule:
	// Create 13 intervals of 5 min where intervals 1..12 are inside [00:05, 01:05],
	// and interval 0 is [00:00, 00:05] (partial overlap with [00:03, 01:03] if shifted by 2 min!).
	// Specifically: set interval 0 = [00:00, 00:05], intervals 1..11 = 5-min each up to 01:00,
	// and interval 12 = [01:00, 01:03] (3-min interval!).
	// At T = 01:03, W = 1h => winStart = 00:03.
	// - Strictly contained (start >= 00:03 && end <= 01:03): intervals 1..12 (58 min total).
	// - Intersecting (end > 00:03 && start < 01:03): intervals 0..12 (63 min total!).
	// Choose per-interval raw bytes so:
	// - Sum of 1..12 (strict) * 1.1 <= 1h upper bound (~1.1188 GB) AND <= 1 GB budget -> NO fail!
	// - Sum of 0..12 (intersecting) * 1.1 > 1 GB budget (and even > upper bound if interval 0 is huge!)
	//   -> MUST be "warn" (NOT "fail") because interval 0 is only partially intersecting!
	t.Run("strict_vs_intersecting_window_boundary", func(t *testing.T) {
		var ivs []parsedAuditInterval
		addIv := func(s, e time.Time, raw int64) {
			dur := int64(e.Sub(s).Seconds())
			ivs = append(ivs, parsedAuditInterval{
				rec: AuditIntervalRecord{
					V: 1, Type: "interval", TS: e.Format(time.RFC3339),
					Start: s.Format(time.RFC3339), End: e.Format(time.RFC3339),
					DurationSec: dur, CoveredSec: dur, RawBytes: raw, AllowedBytes: raw * 2,
					HourlyBudgetBytes: 1_000_000_000, DailyBudgetBytes: 10_000_000_000,
					MonthlyBudgetBytes: 250_000_000_000, FloorKBps: 30,
				},
				start: s, end: e,
			})
		}
		// Interval 0: [00:00, 00:05] has 300 MB raw (330 MB est).
		addIv(start, start.Add(5*time.Minute), 300_000_000)
		// Intervals 1..11: 11 * 70 MB = 770 MB raw.
		for i := 1; i <= 11; i++ {
			s := start.Add(time.Duration(i*5) * time.Minute)
			addIv(s, s.Add(5*time.Minute), 70_000_000)
		}
		// Interval 12: [01:00, 01:03] has 70 MB raw.
		// Strict [00:03, 01:03] = intervals 1..12 = 12 * 70 MB = 840 MB raw -> 924 MB est (< 1 GB budget!).
		// Intersecting [00:03, 01:03] = intervals 0..12 = 300 + 840 = 1140 MB raw -> 1.254 GB est (> 1.1188 GB upper bound!).
		// Wait: interval 0..11 is [00:00, 01:00] strict = 300 + 770 = 1070 MB raw -> 1.177 GB (> upper bound)!
		// Let's keep [00:00, 01:00] strict = 300 + 11*60 = 960 MB -> 1.056 GB (< 1.1188 GB upper bound, > 1 GB budget),
		// and interval 12 = 100 MB so:
		// - Strict [00:00, 01:00]: 960 MB * 1.1 = 1.056 GB (<= 1.1188 GB upper bound) -> NOT fail
		// - Strict [00:03, 01:03]: 11*60 + 100 = 760 MB * 1.1 = 0.836 GB -> NOT fail
		// - Intersecting [00:03, 01:03]: 300 + 760 = 1060 MB * 1.1 = 1.166 GB (> 1.1188 GB upper bound!) -> MUST NOT FAIL, only WARN!
		ivs = ivs[:0]
		addIv(start, start.Add(5*time.Minute), 300_000_000)
		for i := 1; i <= 11; i++ {
			s := start.Add(time.Duration(i*5) * time.Minute)
			addIv(s, s.Add(5*time.Minute), 60_000_000)
		}
		addIv(start.Add(60*time.Minute), start.Add(63*time.Minute), 100_000_000)

		ch, _ := evaluateRollingWindowCheck("window_1h", ivs, hourWindowSeconds, 48, func(r AuditIntervalRecord) int64 { return r.HourlyBudgetBytes })
		if ch.Level != "warn" {
			t.Fatalf("partially-intersecting boundary must only warn (never fail), got %+v", ch)
		}
	})

	// 2. Anomaly list capped at 20 while anomaly_total reports true total (e.g. 25).
	t.Run("anomaly_list_capped_at_20", func(t *testing.T) {
		ivs, daily, end := makeHealthy48hAuditFixture(start)
		for i := 0; i < 25; i++ {
			ivs[i*2].rec.UnlimitedSec = 10 // 25 separate intervals -> total 250s > 120s
		}
		rep := computeAuditReport(ivs, nil, nil, 0, end, 48, daily)
		ch := findCheck(t, rep, "unlimited_duration")
		if ch.Level != "fail" || ch.AnomalyTotal != 25 || len(ch.Anomalies) != 20 {
			t.Fatalf("expected fail with 20 capped anomalies and total=25, got level=%s len=%d total=%d", ch.Level, len(ch.Anomalies), ch.AnomalyTotal)
		}
	})

	// 3. Cross-rotated-file chronological merge (.5 .. .1, current) for both StreamAuditJSONL and report.
	t.Run("cross_rotated_files_chronological_sort", func(t *testing.T) {
		dir := t.TempDir()
		base := filepath.Join(dir, auditFileName)
		// Spread 60 events across .5, .4, .3, .2, .1, current (10 per file, oldest in .5 -> newest in current).
		paths := []string{
			base + ".5", base + ".4", base + ".3", base + ".2", base + ".1", base,
		}
		for fIdx, p := range paths {
			var b bytes.Buffer
			for k := 0; k < 10; k++ {
				seq := fIdx*10 + k
				ts := start.Add(time.Duration(seq) * time.Minute)
				rec := AuditEventRecord{
					V: 1, Type: "event", TS: ts.Format(time.RFC3339),
					Event: fmt.Sprintf("ev_%02d", seq),
				}
				raw, _ := json.Marshal(rec)
				b.Write(raw)
				b.WriteByte('\n')
			}
			if err := os.WriteFile(p, b.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
		}

		var out bytes.Buffer
		if err := StreamAuditJSONL(&out, base, start.Add(2*time.Hour), 3); err != nil {
			t.Fatalf("StreamAuditJSONL: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(out.String()), "\n")
		if len(lines) != 60 {
			t.Fatalf("expected 60 streamed lines across 6 rotated files, got %d", len(lines))
		}
		for i, line := range lines {
			var ev AuditEventRecord
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatalf("line %d bad json: %v", i, err)
			}
			want := fmt.Sprintf("ev_%02d", i)
			if ev.Event != want {
				t.Fatalf("line %d out of order: got %s, want %s", i, ev.Event, want)
			}
		}
	})
}

func TestAuditIndependenceWhenLedgerHalvesDelta(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	start := time.Date(2026, 4, 1, 0, 0, 0, 0, loc)

	t.Run("halved_ledger_delta_detected_by_independent_audit", func(t *testing.T) {
		dir := t.TempDir()
		cfg := DefaultPolicyConfig()
		ctrl, daemon, clk := newSimController(t, dir, start, cfg)
		ctrl.logf = func(string, ...any) {}
		// Inject ledger bug: halve every recorded upload delta inside UsageLedger.RecordSample.
		ctrl.ledger.testDeltaTransform = func(d int64) int64 { return d / 2 }

		ctx := context.Background()
		var totalRealUpload int64
		// Run 48 hours of 30s ticks (5760 ticks = 576 full 5-min intervals).
		for tick := 0; tick < 48*120; tick++ {
			actualKBps := daemon.session.SpeedLimitUp
			rawBytes := int64(actualKBps) * 1000 * simStepSec
			totalRealUpload += rawBytes
			clk.Advance(simStepSec * time.Second)
			daemon.addUpload(rawBytes, simStepSec)
			if err := ctrl.StepOnce(ctx); err != nil {
				t.Fatalf("tick %d: %v", tick, err)
			}
		}
		ctrl.syncHistoryCacheLocked(clk.Now())

		rep, err := ctrl.GetAuditReport(48)
		if err != nil {
			t.Fatalf("GetAuditReport(48): %v", err)
		}
		if rep.Summary.TotalRawBytes != totalRealUpload {
			t.Fatalf("audit total_raw_bytes = %d, want exact real upload %d (diff=%d)",
				rep.Summary.TotalRawBytes, totalRealUpload, rep.Summary.TotalRawBytes-totalRealUpload)
		}
		if ch := findCheck(t, rep, "ledger_reconciliation"); ch.Level != "fail" {
			t.Fatalf("expected ledger_reconciliation=fail when ledger halves deltas, got %+v", ch)
		}
		if rep.Verdict != "fail" {
			t.Fatalf("expected report verdict=fail, got %q", rep.Verdict)
		}
	})

	t.Run("daemon_restart_and_helper_restart_independent_of_ledger", func(t *testing.T) {
		dir := t.TempDir()
		cfg := DefaultPolicyConfig()
		cfg.Periods.Enabled = false
		cfg.Sustained.Enabled = false
		ctrl, daemon, clk := newSimController(t, dir, start, cfg)
		ctrl.logf = func(string, ...any) {}
		// Halve ledger deltas during running process too.
		ctrl.ledger.testDeltaTransform = func(d int64) int64 { return d / 2 }

		ctx := context.Background()
		var expectedTotal int64

		// Run 10 ticks (5 min), with a daemon crash-restart on tick 5 where cumulative rolled back
		// and current-stats restarted from 0 with 6 MB uploaded.
		for tick := 1; tick <= 10; tick++ {
			clk.Advance(30 * time.Second)
			if tick == 5 {
				daemon.stats.CumulativeSessionCount++
				daemon.stats.CumulativeUploadedBytes -= 2_000_000 // rollback before crash save
				daemon.stats.CurrentUploadedBytes = 6_000_000
				daemon.stats.CurrentSecondsActive = 15
				expectedTotal += 6_000_000
			} else {
				daemon.addUpload(3_000_000, 30)
				expectedTotal += 3_000_000
			}
			if err := ctrl.StepOnce(ctx); err != nil {
				t.Fatalf("tick %d: %v", tick, err)
			}
		}

		// Persist ledger to disk (restore real SaveAtomic since newSimController stubs saveLedgerFn)
		// and simulate helper restart with 10 minutes of downtime uploading 40 MB.
		ctrl.saveLedgerFn = func(path string, ledger *UsageLedger) error {
			return ledger.SaveAtomic(path)
		}
		if err := ctrl.persistLedger(); err != nil {
			t.Fatalf("persistLedger: %v", err)
		}
		ctrl.Shutdown()

		clk.Advance(10 * time.Minute)
		daemon.addUpload(40_000_000, 600)
		expectedTotal += 40_000_000

		ctrl2 := newPolicyControllerWithClock(dir, daemon, clk)
		ctrl2.logf = func(string, ...any) {}
		ctrl2.saveLedgerFn = func(string, *UsageLedger) error { return nil }
		// Even after restart, sabotage ledger to halve deltas!
		ctrl2.ledger.testDeltaTransform = func(d int64) int64 { return d / 2 }

		// First tick after restart records downtime interval (40 MB, estimated=true) and establishes anchor.
		if err := ctrl2.StepOnce(ctx); err != nil {
			t.Fatalf("post-restart tick 0: %v", err)
		}
		// Run 10 more normal ticks (3 MB each = 30 MB).
		for tick := 1; tick <= 10; tick++ {
			clk.Advance(30 * time.Second)
			daemon.addUpload(3_000_000, 30)
			expectedTotal += 3_000_000
			if err := ctrl2.StepOnce(ctx); err != nil {
				t.Fatalf("post-restart tick %d: %v", tick, err)
			}
		}
		ctrl2.Shutdown()

		rep, err := GenerateAuditReportFromFile(filepath.Join(dir, auditFileName), clk.Now(), 2, nil)
		if err != nil {
			t.Fatalf("GenerateAuditReportFromFile: %v", err)
		}
		if rep.Summary.TotalRawBytes != expectedTotal {
			t.Fatalf("audit total across daemon restart + helper downtime = %d, want %d",
				rep.Summary.TotalRawBytes, expectedTotal)
		}
		if rep.EventCounts["daemon_restart"] != 1 {
			t.Fatalf("expected 1 daemon_restart audit event, got %d", rep.EventCounts["daemon_restart"])
		}
	})

	t.Run("audit_estimates_by_own_90s_sampling_gap", func(t *testing.T) {
		dir := t.TempDir()
		cfg := DefaultPolicyConfig()
		cfg.Instant.MaxKBps = 100
		cfg.Periods.Enabled = false
		cfg.Sustained.Enabled = false
		cfg.Hourly.Enabled = false
		cfg.Daily.Enabled = false
		cfg.Monthly.Enabled = false
		ctrl, daemon, clk := newSimController(t, dir, start, cfg)
		ctrl.logf = func(string, ...any) {}
		ctx := context.Background()

		// Interval 1 (ticks 1..10): miss 2 consecutive polls (ticks 3,4) -> 90s gap (<= 90s) -> NOT estimated!
		for tick := 1; tick <= 10; tick++ {
			clk.Advance(30 * time.Second)
			daemon.addUpload(100*1000*30, 30)
			if tick == 3 || tick == 4 {
				daemon.getStatsErr = errors.New("timeout")
			} else {
				daemon.getStatsErr = nil
			}
			if err := ctrl.StepOnce(ctx); err != nil {
				t.Fatalf("iv1 tick %d: %v", tick, err)
			}
		}

		// Interval 2 (ticks 11..20): miss 3 consecutive polls (ticks 13,14,15) -> 120s gap (> 90s) -> estimated=true!
		for tick := 11; tick <= 20; tick++ {
			clk.Advance(30 * time.Second)
			daemon.addUpload(100*1000*30, 30)
			if tick >= 13 && tick <= 15 {
				daemon.getStatsErr = errors.New("timeout")
			} else {
				daemon.getStatsErr = nil
			}
			if err := ctrl.StepOnce(ctx); err != nil {
				t.Fatalf("iv2 tick %d: %v", tick, err)
			}
		}

		raw, err := os.ReadFile(filepath.Join(dir, auditFileName))
		if err != nil {
			t.Fatal(err)
		}
		var ivs []AuditIntervalRecord
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var hdr auditLineHeader
			if err := json.Unmarshal([]byte(line), &hdr); err == nil && hdr.Type == "interval" {
				var iv AuditIntervalRecord
				if err := json.Unmarshal([]byte(line), &iv); err != nil {
					t.Fatal(err)
				}
				ivs = append(ivs, iv)
			}
		}
		if len(ivs) != 2 {
			t.Fatalf("expected 2 intervals, got %d", len(ivs))
		}
		if ivs[0].Estimated {
			t.Fatalf("90s sampling gap (<=90s) must not be marked estimated: %+v", ivs[0])
		}
		if !ivs[1].Estimated || ivs[1].EstimatedRawBytes != 120*100*1000 {
			t.Fatalf("120s sampling gap (>90s) must be marked estimated with 12MB estimated_raw_bytes, got %+v", ivs[1])
		}
	})
}

func TestAuditOverspeedWithIntermittentPollTimeouts(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	start := time.Date(2026, 4, 10, 0, 0, 0, 0, loc)

	t.Run("normal_speed_every_3rd_poll_timeout_no_false_overspeed", func(t *testing.T) {
		dir := t.TempDir()
		cfg := DefaultPolicyConfig()
		cfg.Instant.MaxKBps = 200
		cfg.Periods.Enabled = false
		cfg.Sustained.Enabled = false
		cfg.Hourly.Enabled = false
		cfg.Daily.Enabled = false
		cfg.Monthly.Enabled = false
		ctrl, daemon, clk := newSimController(t, dir, start, cfg)
		ctrl.logf = func(string, ...any) {}
		ctx := context.Background()

		// Run 24 hours (2880 ticks of 30s). Every 3rd poll times out on session-stats.
		// Daemon NEVER overspeeds: uploads at exact SpeedLimitUp every 30s.
		for tick := 1; tick <= 24*120; tick++ {
			clk.Advance(simStepSec * time.Second)
			rawBytes := int64(daemon.session.SpeedLimitUp) * 1000 * simStepSec
			daemon.addUpload(rawBytes, simStepSec)
			if tick%3 == 0 {
				daemon.getStatsErr = errors.New("context deadline exceeded")
			} else {
				daemon.getStatsErr = nil
			}
			if err := ctrl.StepOnce(ctx); err != nil {
				t.Fatalf("tick %d: %v", tick, err)
			}
		}
		daemon.getStatsErr = nil
		ctrl.syncHistoryCacheLocked(clk.Now())

		rep, err := ctrl.GetAuditReport(24)
		if err != nil {
			t.Fatalf("GetAuditReport(24): %v", err)
		}
		if ch := findCheck(t, rep, "overspeed"); ch.Level != "pass" {
			t.Fatalf("daemon never oversped, expected overspeed=pass despite 1/3 timeouts, got %+v", ch)
		}
		if ch := findCheck(t, rep, "state_anomalies"); ch.Level != "warn" {
			t.Fatalf("expected unreachable to still produce state_anomalies=warn, got %+v", ch)
		}
	})

	t.Run("double_speed_every_3rd_poll_timeout_must_fail", func(t *testing.T) {
		dir := t.TempDir()
		cfg := DefaultPolicyConfig()
		cfg.Instant.MaxKBps = 200
		cfg.Periods.Enabled = false
		cfg.Sustained.Enabled = false
		cfg.Hourly.Enabled = false
		cfg.Daily.Enabled = false
		cfg.Monthly.Enabled = false
		ctrl, daemon, clk := newSimController(t, dir, start, cfg)
		ctrl.logf = func(string, ...any) {}
		ctx := context.Background()

		// Same 1/3 poll timeout pattern, but daemon genuinely uploads at 2x speed limit!
		for tick := 1; tick <= 24*120; tick++ {
			clk.Advance(simStepSec * time.Second)
			rawBytes := int64(daemon.session.SpeedLimitUp) * 2 * 1000 * simStepSec
			daemon.addUpload(rawBytes, simStepSec)
			if tick%3 == 0 {
				daemon.getStatsErr = errors.New("context deadline exceeded")
			} else {
				daemon.getStatsErr = nil
			}
			if err := ctrl.StepOnce(ctx); err != nil {
				t.Fatalf("tick %d: %v", tick, err)
			}
		}
		daemon.getStatsErr = nil
		ctrl.syncHistoryCacheLocked(clk.Now())

		rep, err := ctrl.GetAuditReport(24)
		if err != nil {
			t.Fatalf("GetAuditReport(24): %v", err)
		}
		if ch := findCheck(t, rep, "overspeed"); ch.Level != "fail" {
			t.Fatalf("expected overspeed=fail at 2x limit under 1/3 timeouts, got %+v", ch)
		}
		if rep.Verdict != "fail" {
			t.Fatalf("expected verdict=fail at 2x limit, got %q", rep.Verdict)
		}
	})

	t.Run("cross_interval_gap_and_unlimited_or_overridden_endpoints", func(t *testing.T) {
		dir := t.TempDir()
		cfg := DefaultPolicyConfig()
		cfg.Instant.MaxKBps = 100
		cfg.Periods.Enabled = false
		cfg.Sustained.Enabled = false
		cfg.Hourly.Enabled = false
		cfg.Daily.Enabled = false
		cfg.Monthly.Enabled = false
		ctrl, daemon, clk := newSimController(t, dir, start, cfg)
		ctrl.logf = func(string, ...any) {}
		ctx := context.Background()

		// Interval 1 (ticks 1..10): ticks 1..9 normal at 100 KB/s; tick 10 times out (flushes Interval 1 with 30s pending gap).
		for tick := 1; tick <= 10; tick++ {
			clk.Advance(30 * time.Second)
			if tick == 10 {
				// During the timeout, suppose daemon was externally raised to 200 KB/s and uploads at 200 KB/s.
				daemon.session.SpeedLimitUp = 200
				daemon.addUpload(200*1000*30, 30)
				daemon.getStatsErr = errors.New("timeout")
			} else {
				daemon.addUpload(100*1000*30, 30)
				daemon.getStatsErr = nil
			}
			if err := ctrl.StepOnce(ctx); err != nil {
				t.Fatalf("interval 1 tick %d: %v", tick, err)
			}
		}

		// Interval 2 (ticks 11..20): tick 11 recovers with pre-write readback=200 KB/s (policy then writes back 100 KB/s).
		// Gap was 60s (tick 10 + tick 11) with max(100, 200) = 200 KB/s => allowed_gap_bytes = 60 * 200 * 1000 = 12,000,000.
		daemon.getStatsErr = nil
		for tick := 11; tick <= 20; tick++ {
			clk.Advance(30 * time.Second)
			if tick == 11 {
				daemon.addUpload(200*1000*30, 30)
			} else {
				daemon.addUpload(100*1000*30, 30)
			}
			if err := ctrl.StepOnce(ctx); err != nil {
				t.Fatalf("interval 2 tick %d: %v", tick, err)
			}
		}

		// Interval 3 (ticks 21..30): tick 22 times out; during timeout daemon becomes unlimited and uploads 50 MB;
		// tick 23 recovers (pre-write readback is unlimited -> policy restores 100 KB/s).
		// Because recovery endpoint was unlimited, Interval 3 must NOT trigger overspeed!
		for tick := 21; tick <= 30; tick++ {
			clk.Advance(30 * time.Second)
			switch tick {
			case 22:
				daemon.session.SpeedLimitUpEnabled = false
				daemon.addUpload(50_000_000, 30)
				daemon.getStatsErr = errors.New("timeout")
			case 23:
				daemon.getStatsErr = nil
				daemon.addUpload(50_000_000, 30)
			default:
				daemon.getStatsErr = nil
				daemon.addUpload(100*1000*30, 30)
			}
			if err := ctrl.StepOnce(ctx); err != nil {
				t.Fatalf("interval 3 tick %d: %v", tick, err)
			}
		}

		// Interval 4 (ticks 31..40): tick 31 alt-speed override active (pre-gap end overridden),
		// tick 32 times out and alt-speed turns off, tick 33 recovers with normal limit 100 KB/s after uploading 40 MB.
		// Because pre-gap end was overridden, Interval 4 must NOT trigger overspeed!
		for tick := 31; tick <= 40; tick++ {
			clk.Advance(30 * time.Second)
			switch tick {
			case 31:
				daemon.session.AltSpeedEnabled = true
				daemon.session.AltSpeedUp = 0
				daemon.addUpload(100*1000*30, 30)
			case 32:
				daemon.session.AltSpeedEnabled = false
				daemon.addUpload(40_000_000, 30)
				daemon.getStatsErr = errors.New("timeout")
			case 33:
				daemon.getStatsErr = nil
				daemon.addUpload(40_000_000, 30)
			default:
				daemon.getStatsErr = nil
				daemon.addUpload(100*1000*30, 30)
			}
			if err := ctrl.StepOnce(ctx); err != nil {
				t.Fatalf("interval 4 tick %d: %v", tick, err)
			}
		}

		rep, err := ctrl.GetAuditReport(2)
		if err != nil {
			t.Fatalf("GetAuditReport(2): %v", err)
		}
		if ch := findCheck(t, rep, "overspeed"); ch.Level != "pass" {
			t.Fatalf("expected overspeed=pass across cross-interval and unlimited/overridden gap intervals, got %+v", ch)
		}
		if ch := findCheck(t, rep, "state_anomalies"); ch.Level != "warn" {
			t.Fatalf("expected state_anomalies=warn for unreachable/override, got %+v", ch)
		}

		// Verify exact JSON fields written for Intervals 1..4.
		raw, err := os.ReadFile(filepath.Join(dir, auditFileName))
		if err != nil {
			t.Fatal(err)
		}
		var ivs []AuditIntervalRecord
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var hdr auditLineHeader
			if err := json.Unmarshal([]byte(line), &hdr); err == nil && hdr.Type == "interval" {
				var iv AuditIntervalRecord
				if err := json.Unmarshal([]byte(line), &iv); err != nil {
					t.Fatal(err)
				}
				ivs = append(ivs, iv)
			}
		}
		if len(ivs) != 4 {
			t.Fatalf("expected 4 interval records, got %d", len(ivs))
		}
		// Interval 2 settled the 60s cross-interval gap at max(100, 200) = 200 KB/s => 12,000,000 B.
		if ivs[1].AllowedGapBytes != 60*200*1000 {
			t.Fatalf("interval 2 allowed_gap_bytes = %d, want %d", ivs[1].AllowedGapBytes, 60*200*1000)
		}
		if !ivs[2].GapOverspeedExempt {
			t.Fatalf("interval 3 (unlimited recovery endpoint) must be exempt from overspeed: %+v", ivs[2])
		}
		if !ivs[3].GapOverspeedExempt {
			t.Fatalf("interval 4 (overridden pre-gap endpoint) must be exempt from overspeed: %+v", ivs[3])
		}
	})
}
