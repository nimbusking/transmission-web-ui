package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

type fakePolicyClock struct {
	mu   sync.Mutex
	wall time.Time
	mono time.Duration
}

func newFakePolicyClock(start time.Time) *fakePolicyClock {
	return &fakePolicyClock{wall: start}
}

func (c *fakePolicyClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wall
}

func (c *fakePolicyClock) Mono() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mono
}

func (c *fakePolicyClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wall = c.wall.Add(d)
	c.mono += d
}

// fakePolicyDaemon is an in-memory Transmission stand-in implementing policyRPC
// with programmable failures, readback mismatches, and blocking hooks.
type fakePolicyDaemon struct {
	mu                sync.Mutex
	url               string
	session           PolicySessionState
	stats             SessionStats
	unrestrictedCount int
	getSessionErr     error
	getStatsErr       error
	setPolicyErr      error
	restoreErr        error
	ignoreSetWrites   bool // causes readback mismatch
	policyWrites      []PolicySessionWrite
	restoreWrites     []OriginalSessionSnapshot
	totalCalls        int
	onGetSession      func(ctx context.Context) error
	onGetStats        func(ctx context.Context) error
	onSetPolicy       func(ctx context.Context, w PolicySessionWrite) error
	onRestore         func(ctx context.Context, s OriginalSessionSnapshot) error
}

func newFakePolicyDaemon(url string) *fakePolicyDaemon {
	return &fakePolicyDaemon{
		url: url,
		session: PolicySessionState{
			SpeedLimitUp:        0,
			SpeedLimitUpEnabled: false,
			PeerLimitGlobal:     500,
			AltSpeedEnabled:     false,
			AltSpeedTimeEnabled: false,
			AltSpeedUp:          50,
		},
		stats: SessionStats{
			CumulativeSessionCount: 1,
		},
	}
}

func (d *fakePolicyDaemon) URL() string { return d.url }

func (d *fakePolicyDaemon) GetPolicySession(ctx context.Context) (PolicySessionState, error) {
	d.mu.Lock()
	hook := d.onGetSession
	d.totalCalls++
	d.mu.Unlock()
	if hook != nil {
		if err := hook(ctx); err != nil {
			return PolicySessionState{}, err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.getSessionErr != nil {
		return PolicySessionState{}, d.getSessionErr
	}
	return d.session, nil
}

func (d *fakePolicyDaemon) GetSessionStats(ctx context.Context) (SessionStats, error) {
	d.mu.Lock()
	hook := d.onGetStats
	d.totalCalls++
	d.mu.Unlock()
	if hook != nil {
		if err := hook(ctx); err != nil {
			return SessionStats{}, err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.getStatsErr != nil {
		return SessionStats{}, d.getStatsErr
	}
	return d.stats, nil
}

func (d *fakePolicyDaemon) SetSessionPolicy(ctx context.Context, w PolicySessionWrite) error {
	// Always validate through the real RPC whitelist!
	args := map[string]any{
		"speed-limit-up":         w.SpeedLimitUp,
		"speed-limit-up-enabled": true,
	}
	if w.PeerLimitGlobal != nil {
		args["peer-limit-global"] = *w.PeerLimitGlobal
	}
	if err := validateRPCCall("session-set", args); err != nil {
		return err
	}
	d.mu.Lock()
	hook := d.onSetPolicy
	d.totalCalls++
	d.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, w); err != nil {
			return err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.setPolicyErr != nil {
		return d.setPolicyErr
	}
	d.policyWrites = append(d.policyWrites, w)
	if !d.ignoreSetWrites {
		d.session.SpeedLimitUp = w.SpeedLimitUp
		d.session.SpeedLimitUpEnabled = true
		if w.PeerLimitGlobal != nil {
			d.session.PeerLimitGlobal = *w.PeerLimitGlobal
		}
	}
	return nil
}

func (d *fakePolicyDaemon) RestoreSessionOriginal(ctx context.Context, snap OriginalSessionSnapshot) error {
	if err := snap.Validate(); err != nil {
		return err
	}
	if err := validateRPCCall("session-set", sessionRestoreArgs{
		SpeedLimitUp:        snap.SpeedLimitUp,
		SpeedLimitUpEnabled: snap.SpeedLimitUpEnabled,
		PeerLimitGlobal:     snap.PeerLimitGlobal,
	}); err != nil {
		return err
	}
	d.mu.Lock()
	hook := d.onRestore
	d.totalCalls++
	d.mu.Unlock()
	if hook != nil {
		if err := hook(ctx, snap); err != nil {
			return err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.restoreErr != nil {
		return d.restoreErr
	}
	d.restoreWrites = append(d.restoreWrites, snap)
	if !d.ignoreSetWrites {
		d.session.SpeedLimitUp = snap.SpeedLimitUp
		d.session.SpeedLimitUpEnabled = snap.SpeedLimitUpEnabled
		d.session.PeerLimitGlobal = snap.PeerLimitGlobal
	}
	return nil
}

func (d *fakePolicyDaemon) CountUnrestrictedTorrents(ctx context.Context) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.totalCalls++
	return d.unrestrictedCount, nil
}

func (d *fakePolicyDaemon) addUpload(bytes int64, dtSec int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.stats.CumulativeUploadedBytes += bytes
	d.stats.CurrentUploadedBytes += bytes
	d.stats.CumulativeSecondsActive += dtSec
	d.stats.CurrentSecondsActive += dtSec
}

func boolPtr(v bool) *bool       { return &v }
func intPtr(v int) *int          { return &v }
func int64Ptr(v int64) *int64    { return &v }
func stringPtr(v string) *string { return &v }

func TestPolicyNeverEnabledZeroPollingAndZeroFiles(t *testing.T) {
	dir := t.TempDir()
	daemon := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
	clk := newFakePolicyClock(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	ctrl := newPolicyControllerWithClock(dir, daemon, clk)
	ctrl.pollInterval = 5 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	ctrl.Start(ctx)
	time.Sleep(30 * time.Millisecond)
	cancel()
	ctrl.Shutdown()

	if daemon.totalCalls != 0 {
		t.Fatalf("expected 0 RPC calls when never enabled, got %d", daemon.totalCalls)
	}
	if _, err := os.Stat(filepath.Join(dir, policyFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no upload-policy.json created, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ledgerFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no upload-ledger.json created, err=%v", err)
	}
}

func TestPolicyControlLoopThrottlingExternalModAndReadback(t *testing.T) {
	dir := t.TempDir()
	loc := time.UTC
	// Start at 00:00 UTC with periods disabled and hourly enabled so we can drive target smoothly.
	clk := newFakePolicyClock(time.Date(2026, 12, 18, 0, 0, 0, 0, loc))
	daemon := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
	ctrl := newPolicyControllerWithClock(dir, daemon, clk)

	// Enable with only instant (500) + hourly (1 GB) enabled for clear math.
	_, err := ctrl.ApplyPatch(context.Background(), PolicyPatchRequest{
		Enabled: boolPtr(true),
		Config: &PolicyConfigPatch{
			Periods:   &PeriodsRuleConfigPatch{Enabled: boolPtr(false)},
			Sustained: &SustainedRuleConfigPatch{Enabled: boolPtr(false)},
			Daily:     &WindowBudgetRuleConfigPatch{Enabled: boolPtr(false)},
			Monthly:   &WindowBudgetRuleConfigPatch{Enabled: boolPtr(false)},
		},
	})
	if err != nil {
		t.Fatalf("enable failed: %v", err)
	}
	if len(daemon.policyWrites) != 1 || daemon.policyWrites[0].SpeedLimitUp != 500 {
		t.Fatalf("initial write want 500, got %+v", daemon.policyWrites)
	}

	// 1. Speed decrease must write IMMEDIATELY even within 30s.
	// Upload 600 MB raw -> est 660 MB -> rem 340 MB / 900s = 377 KB/s (< 500).
	clk.Advance(30 * time.Second)
	daemon.addUpload(600_000_000, 30)
	_ = ctrl.StepOnce(context.Background())
	if len(daemon.policyWrites) != 2 || daemon.policyWrites[1].SpeedLimitUp != 377 {
		t.Fatalf("speed decrease should write immediately (377), got %+v", daemon.policyWrites)
	}

	// 2. External modification of managed field must be rewritten immediately and logged.
	daemon.session.SpeedLimitUp = 999
	clk.Advance(30 * time.Second)
	_ = ctrl.StepOnce(context.Background())
	if len(daemon.policyWrites) != 3 || daemon.policyWrites[2].SpeedLimitUp != 377 {
		t.Fatalf("external mod should rewrite immediately (377), got %+v", daemon.policyWrites)
	}
	if daemon.session.SpeedLimitUp != 377 || !daemon.session.SpeedLimitUpEnabled {
		t.Fatalf("daemon not restored to policy value: %+v", daemon.session)
	}

	// 3. Small speed increase (< 10%) waits 10 minutes, and >= 10% waits 60s.
	dir3 := t.TempDir()
	clk3 := newFakePolicyClock(time.Date(2026, 12, 18, 0, 0, 0, 0, loc))
	d3 := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
	c3 := newPolicyControllerWithClock(dir3, d3, clk3)
	_, _ = c3.ApplyPatch(context.Background(), PolicyPatchRequest{
		Enabled: boolPtr(true),
		Config: &PolicyConfigPatch{
			Periods:   &PeriodsRuleConfigPatch{Enabled: boolPtr(false)},
			Sustained: &SustainedRuleConfigPatch{Enabled: boolPtr(false)},
			Daily:     &WindowBudgetRuleConfigPatch{Enabled: boolPtr(false)},
			Monthly:   &WindowBudgetRuleConfigPatch{Enabled: boolPtr(false)},
		},
	})
	clk3.Advance(30 * time.Second) // 00:00:30 (bucket 0: 20 MB)
	d3.addUpload(20_000_000, 30)
	_ = c3.StepOnce(context.Background())
	// Advance to 00:25:00 and put 600 MB there so it stays in window until 01:30:00.
	for clk3.Now().Before(time.Date(2026, 12, 18, 0, 25, 0, 0, loc)) {
		clk3.Advance(30 * time.Second)
		_ = c3.StepOnce(context.Background())
	}
	d3.addUpload(600_000_000, 30)
	_ = c3.StepOnce(context.Background())
	// 620 MB raw -> est 682 MB -> rem 318 MB / 900s = 353 KB/s.
	if c3.lastWrittenSpeed != 353 {
		t.Fatalf("expected 353, got %d", c3.lastWrittenSpeed)
	}
	w3 := len(d3.policyWrites)
	// Advance to 01:05:00: bucket 0 exits -> 600 MB raw -> 377 KB/s (+6.8% < 10%).
	for clk3.Now().Before(time.Date(2026, 12, 18, 1, 5, 0, 0, loc)) {
		clk3.Advance(30 * time.Second)
		_ = c3.StepOnce(context.Background())
	}
	if len(d3.policyWrites) != w3 {
		t.Fatalf("small increase (+6.8%%) should not write at 01:05:00")
	}
	// Advance 9m30s (01:14:30): still must NOT write!
	for i := 0; i < 19; i++ {
		clk3.Advance(30 * time.Second)
		_ = c3.StepOnce(context.Background())
	}
	if len(d3.policyWrites) != w3 {
		t.Fatalf("small increase wrote at 9m30s, expected hold for 10m")
	}
	// Advance final 30s (01:15:00 = full 10 minutes sustained higher): MUST write 377!
	clk3.Advance(30 * time.Second)
	_ = c3.StepOnce(context.Background())
	if len(d3.policyWrites) != w3+1 || d3.policyWrites[w3].SpeedLimitUp != 377 {
		t.Fatalf("small increase did not write after 10m: writes=%+v", d3.policyWrites)
	}

	// 4. >= 10% increase waits 60s since last write:
	// Move to 01:29:30, drop speed via small extra upload, then at 01:30:00 (only 30s later!) bucket at 00:25 exits -> jump >=10%!
	for clk3.Now().Before(time.Date(2026, 12, 18, 1, 29, 30, 0, loc)) {
		clk3.Advance(30 * time.Second)
		_ = c3.StepOnce(context.Background())
	}
	d3.addUpload(10_000_000, 30) // forces an immediate decrease write at 01:29:30
	_ = c3.StepOnce(context.Background())
	wBig := len(d3.policyWrites)
	// At 01:30:00 (only 30s after last write), 600 MB bucket exits -> target jumps to 500 (+>30% >= 10%)!
	// Because only 30s elapsed (< 60s), MUST NOT write yet!
	clk3.Advance(30 * time.Second)
	_ = c3.StepOnce(context.Background())
	if len(d3.policyWrites) != wBig {
		t.Fatalf(">=10%% increase wrote after only 30s (must wait 60s)")
	}
	// At 01:30:30 (60s after last write at 01:29:30): MUST write now!
	clk3.Advance(30 * time.Second)
	_ = c3.StepOnce(context.Background())
	if len(d3.policyWrites) != wBig+1 || d3.policyWrites[wBig].SpeedLimitUp != 500 {
		t.Fatalf(">=10%% increase did not write at 60s: %+v", d3.policyWrites)
	}

	// 5. Readback mismatch: must NOT report write confirmed or update lastWrittenSpeed.
	d3.ignoreSetWrites = true
	prevWritten := c3.lastWrittenSpeed
	clk3.Advance(30 * time.Second)
	d3.addUpload(600_000_000, 30) // wants decrease
	_ = c3.StepOnce(context.Background())
	if c3.lastWrittenSpeed != prevWritten {
		t.Fatalf("readback mismatch should not update lastWrittenSpeed: got %d want %d", c3.lastWrittenSpeed, prevWritten)
	}
	if c3.GetView().Runtime.LastError == "" {
		t.Fatal("readback mismatch should report last_error")
	}
}

func TestPolicyAltSpeedConflictOverrideIneffectiveAndStatusPriority(t *testing.T) {
	dir := t.TempDir()
	clk := newFakePolicyClock(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	daemon := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
	daemon.session.AltSpeedEnabled = true
	daemon.session.AltSpeedUp = 0 // unlimited alt-speed!
	daemon.unrestrictedCount = 3

	ctrl := newPolicyControllerWithClock(dir, daemon, clk)

	// 1. Enable without accept_alt_override -> 409 alt_speed_conflict, no writes!
	_, err := ctrl.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)})
	var pe *policyError
	if !errors.As(err, &pe) || pe.Status != 409 || pe.Code != "alt_speed_conflict" {
		t.Fatalf("expected 409 alt_speed_conflict, got %v", err)
	}
	if len(daemon.policyWrites) != 0 || ctrl.GetView().Phase != PhaseOff {
		t.Fatalf("conflict must not write or change phase: writes=%d phase=%s", len(daemon.policyWrites), ctrl.GetView().Phase)
	}

	// 2. Enable WITH accept_alt_override -> succeeds, writes ordinary limit, status=overridden, effective_unlimited=true!
	resp, err := ctrl.ApplyPatch(context.Background(), PolicyPatchRequest{
		Enabled:           boolPtr(true),
		AcceptAltOverride: boolPtr(true),
	})
	if err != nil {
		t.Fatalf("enable with accept_alt_override failed: %v", err)
	}
	if resp.Phase != PhaseActive || resp.Status != "overridden" {
		t.Fatalf("expected active/overridden, got %s/%s", resp.Phase, resp.Status)
	}
	if !resp.Runtime.EffectiveUnlimited || resp.Runtime.EffectiveSource != "alt_speed" {
		t.Fatalf("expected effective_unlimited=true source=alt_speed, got %+v", resp.Runtime)
	}

	// While overridden, even massive overspeed must NOT trigger ineffective!
	for i := 0; i < 25; i++ {
		clk.Advance(30 * time.Second)
		daemon.addUpload(30_000_000, 30) // 1000 KB/s
		_ = ctrl.StepOnce(context.Background())
	}
	if ctrl.GetView().Status != "overridden" {
		t.Fatalf("expected status=overridden while alt-speed active, got %s", ctrl.GetView().Status)
	}

	// 3. Disable alt-speed, enable alt-speed-time-enabled (schedule on, not active):
	// Now policy is effective and warning includes alt_speed_time_enabled.
	daemon.session.AltSpeedEnabled = false
	daemon.session.AltSpeedTimeEnabled = true
	clk.Advance(30 * time.Second)
	_ = ctrl.StepOnce(context.Background())
	v := ctrl.GetView()
	if v.Status != "ok" {
		t.Fatalf("expected status=ok when alt-speed off, got %s", v.Status)
	}
	hasAltWarn := false
	for _, w := range v.Warnings {
		if w == "alt_speed_time_enabled" {
			hasAltWarn = true
		}
	}
	if !hasAltWarn {
		t.Fatalf("expected alt_speed_time_enabled warning, got %v", v.Warnings)
	}

	// 4. Overspeed > 1.5x limit continuously for 10 minutes -> status=ineffective + unrestricted_torrents=3!
	// First drop limit to floor (30 KB/s) via throttled_mode so >45 KB/s is >1.5x.
	_, err = ctrl.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(true)})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 19; i++ {
		clk.Advance(30 * time.Second)
		daemon.addUpload(3_000_000, 30) // 100 KB/s > 1.5 * 30 = 45 KB/s
		_ = ctrl.StepOnce(context.Background())
	}
	if ctrl.GetView().Status == "ineffective" {
		t.Fatal("should not be ineffective before 10 full minutes")
	}
	clk.Advance(30 * time.Second)
	daemon.addUpload(3_000_000, 30) // 20th 30s sample = 10 full minutes!
	_ = ctrl.StepOnce(context.Background())
	v = ctrl.GetView()
	if v.Status != "ineffective" || v.Runtime.UnrestrictedTorrents != 3 {
		t.Fatalf("expected status=ineffective unrestricted=3, got status=%s unrestricted=%d", v.Status, v.Runtime.UnrestrictedTorrents)
	}

	// 5. Status priority: unreachable > overridden > ineffective.
	daemon.session.AltSpeedEnabled = true
	clk.Advance(30 * time.Second)
	_ = ctrl.StepOnce(context.Background())
	if ctrl.GetView().Status != "overridden" {
		t.Fatalf("expected overridden > ineffective, got %s", ctrl.GetView().Status)
	}

	daemon.getStatsErr = errors.New("connection refused")
	clk.Advance(30 * time.Second)
	_ = ctrl.StepOnce(context.Background())
	if ctrl.GetView().Status != "unreachable" {
		t.Fatalf("expected unreachable > overridden, got %s", ctrl.GetView().Status)
	}

	// 6. Daemon recovers after restart with old settings -> immediately rewrites!
	daemon.getStatsErr = nil
	daemon.session.AltSpeedEnabled = false
	daemon.session.SpeedLimitUp = 0
	daemon.session.SpeedLimitUpEnabled = false
	writesBeforeRec := len(daemon.policyWrites)
	clk.Advance(30 * time.Second)
	_ = ctrl.StepOnce(context.Background())
	if len(daemon.policyWrites) != writesBeforeRec+1 {
		t.Fatalf("expected immediate rewrite on daemon recovery, writes=%d want=%d", len(daemon.policyWrites), writesBeforeRec+1)
	}
	if !daemon.session.SpeedLimitUpEnabled || daemon.session.SpeedLimitUp != 30 {
		t.Fatalf("daemon not re-enforced after recovery: %+v", daemon.session)
	}
}

func TestPolicyCrashInjectionAtEveryPersistAndRPCPoint(t *testing.T) {
	url := "http://127.0.0.1:9093/transmission/rpc"
	baseTime := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

	// Case 1: Persist failure BEFORE enabling RPC -> NO RPC sent, stays off.
	t.Run("persist_fail_before_enable_rpc", func(t *testing.T) {
		dir := t.TempDir()
		d := newFakePolicyDaemon(url)
		c := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime))
		c.savePolicyFn = func(string, PolicyStoreData) error { return errors.New("disk full") }
		_, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)})
		if err == nil {
			t.Fatal("expected persistence error")
		}
		if len(d.policyWrites) != 0 || c.GetView().Phase != PhaseOff {
			t.Fatalf("disk fail must prevent RPC write: writes=%d phase=%s", len(d.policyWrites), c.GetView().Phase)
		}
	})

	// Case 2: Crash AFTER enabling persist, BEFORE SetSessionPolicy -> reload completes enabling without overwriting original snapshot (0/false/0)!
	t.Run("crash_after_enabling_persist_before_rpc", func(t *testing.T) {
		dir := t.TempDir()
		d := newFakePolicyDaemon(url)
		d.session.SpeedLimitUp = 0
		d.session.SpeedLimitUpEnabled = false
		d.session.PeerLimitGlobal = 0
		d.setPolicyErr = errors.New("simulated crash before rpc")

		c1 := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime))
		_, err := c1.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)})
		if err == nil {
			t.Fatal("expected rpc error")
		}
		if c1.GetView().Phase != PhaseEnabling {
			t.Fatalf("expected phase=enabling, got %s", c1.GetView().Phase)
		}

		// Simulate process restart with RPC working again.
		d.setPolicyErr = nil
		c2 := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime.Add(10*time.Second)))
		if c2.GetView().Phase != PhaseEnabling {
			t.Fatalf("reloaded phase=%s, want enabling", c2.GetView().Phase)
		}
		_ = c2.StepOnce(context.Background())
		if c2.GetView().Phase != PhaseActive {
			t.Fatalf("expected phase=active after recovery tick, got %s (err=%s)", c2.GetView().Phase, c2.GetView().Runtime.LastError)
		}
		// Disable and confirm exact original 0/false/0 restored!
		_, err = c2.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(false)})
		if err != nil {
			t.Fatalf("disable failed: %v", err)
		}
		if d.session.SpeedLimitUp != 0 || d.session.SpeedLimitUpEnabled || d.session.PeerLimitGlobal != 0 {
			t.Fatalf("original 0/false/0 not restored: %+v", d.session)
		}
	})

	// Case 3: Crash AFTER SetSessionPolicy succeeded, BEFORE active persist -> reload does NOT overwrite original snapshot (5/true/120)!
	t.Run("crash_after_enable_rpc_before_active_persist", func(t *testing.T) {
		dir := t.TempDir()
		d := newFakePolicyDaemon(url)
		d.session.SpeedLimitUp = 5 // < 10 original!
		d.session.SpeedLimitUpEnabled = true
		d.session.PeerLimitGlobal = 120

		c1 := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime))
		saveCount := 0
		c1.savePolicyFn = func(path string, data PolicyStoreData) error {
			saveCount++
			if saveCount == 2 { // fail the phase=active persist
				return errors.New("crash before active persist")
			}
			return writeJSONAtomic(path, data, 0o600)
		}
		_, err := c1.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)})
		if err == nil {
			t.Fatal("expected active persist failure")
		}
		// Daemon already has policy speed written, but disk still has phase=enabling + original snapshot (5/true/120)!
		c2 := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime.Add(30*time.Second)))
		_ = c2.StepOnce(context.Background())
		if c2.GetView().Phase != PhaseActive {
			t.Fatalf("expected active after reload, got %s", c2.GetView().Phase)
		}
		// Verify snapshot was NOT overwritten by daemon's policy speed!
		if c2.GetView().OriginalSnapshot.SpeedLimitUp != 5 || c2.GetView().OriginalSnapshot.PeerLimitGlobal != 120 {
			t.Fatalf("original snapshot corrupted: %+v", c2.GetView().OriginalSnapshot)
		}
		_, err = c2.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(false)})
		if err != nil {
			t.Fatal(err)
		}
		if d.session.SpeedLimitUp != 5 || !d.session.SpeedLimitUpEnabled || d.session.PeerLimitGlobal != 120 {
			t.Fatalf("original 5/true/120 not restored: %+v", d.session)
		}
	})

	// Case 4: Restore interrupted (RPC fails + crash) -> stays restoring, rejects re-enable, retries until confirmed!
	t.Run("crash_and_retry_during_restoring", func(t *testing.T) {
		dir := t.TempDir()
		d := newFakePolicyDaemon(url)
		d.session.SpeedLimitUp = 7
		d.session.SpeedLimitUpEnabled = true
		d.session.PeerLimitGlobal = 88

		c1 := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime))
		if _, err := c1.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)}); err != nil {
			t.Fatal(err)
		}

		// Fail restore RPC.
		d.restoreErr = errors.New("network lost during restore")
		_, err := c1.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(false)})
		if err == nil {
			t.Fatal("expected restore rpc error")
		}
		if c1.GetView().Phase != PhaseRestoring {
			t.Fatalf("expected phase=restoring, got %s", c1.GetView().Phase)
		}
		// Re-enabling during restoring MUST be rejected with 409 restoring_in_progress!
		_, err = c1.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)})
		var pe *policyError
		if !errors.As(err, &pe) || pe.Status != 409 || pe.Code != "restoring_in_progress" {
			t.Fatalf("expected 409 restoring_in_progress, got %v", err)
		}

		// Simulate crash & restart; readback fails once (mismatch), then succeeds.
		c2 := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime.Add(time.Minute)))
		if c2.GetView().Phase != PhaseRestoring {
			t.Fatalf("reloaded phase=%s, want restoring", c2.GetView().Phase)
		}
		d.restoreErr = nil
		d.ignoreSetWrites = true // readback mismatch -> must NOT clear snapshot!
		_ = c2.StepOnce(context.Background())
		if c2.GetView().Phase != PhaseRestoring || c2.GetView().OriginalSnapshot == nil {
			t.Fatalf("readback mismatch cleared restoring/snapshot prematurely")
		}

		d.ignoreSetWrites = false
		_ = c2.StepOnce(context.Background())
		if c2.GetView().Phase != PhaseOff || c2.GetView().OriginalSnapshot != nil {
			t.Fatalf("expected phase=off and snapshot cleared, got %s %+v", c2.GetView().Phase, c2.GetView().OriginalSnapshot)
		}
		if d.session.SpeedLimitUp != 7 || !d.session.SpeedLimitUpEnabled || d.session.PeerLimitGlobal != 88 {
			t.Fatalf("original 7/true/88 not restored: %+v", d.session)
		}
	})

	// Case 5: Persist failure BEFORE restoring RPC -> no restore RPC sent.
	t.Run("persist_fail_before_restore_rpc", func(t *testing.T) {
		dir := t.TempDir()
		d := newFakePolicyDaemon(url)
		c := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime))
		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)}); err != nil {
			t.Fatal(err)
		}
		c.savePolicyFn = func(string, PolicyStoreData) error { return errors.New("disk full") }
		_, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(false)})
		if err == nil {
			t.Fatal("expected persistence error")
		}
		if len(d.restoreWrites) != 0 || c.GetView().Phase != PhaseActive {
			t.Fatalf("disk fail must prevent restore RPC: writes=%d phase=%s", len(d.restoreWrites), c.GetView().Phase)
		}
	})
}

func TestPolicyConcurrentControlLoopAndDisableOrderWithBlockingRPC(t *testing.T) {
	dir := t.TempDir()
	clk := newFakePolicyClock(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
	c := newPolicyControllerWithClock(dir, d, clk)
	c.pollInterval = 5 * time.Millisecond

	// Enable synchronously before starting background loop.
	if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}

	// Block the next GetSessionStats in the control loop.
	inTick := make(chan struct{})
	releaseTick := make(chan struct{})
	var blockOnce sync.Once
	d.onGetStats = func(ctx context.Context) error {
		blockOnce.Do(func() {
			close(inTick)
			select {
			case <-releaseTick:
			case <-ctx.Done():
			}
		})
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.Start(ctx)

	// Wait until the background control loop is blocked inside RPC.
	<-inTick

	// Verify GET snapshot does NOT block while RPC is stalled!
	getDone := make(chan PolicyResponse, 1)
	go func() {
		getDone <- c.GetView()
	}()
	select {
	case v := <-getDone:
		if v.Phase != PhaseActive {
			t.Fatalf("expected active view while blocked, got %s", v.Phase)
		}
	case <-time.After(200 * time.Millisecond):
		t.Fatal("GetView blocked on slow RPC!")
	}

	// Issue concurrent disable while control loop is mid-tick.
	disableDone := make(chan error, 1)
	go func() {
		_, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(false)})
		disableDone <- err
	}()

	// Release the blocked control tick; disable must run strictly AFTER the tick finishes.
	close(releaseTick)
	if err := <-disableDone; err != nil {
		t.Fatalf("concurrent disable failed: %v", err)
	}

	// Record write count right after disable completed; wait several poll intervals and verify ZERO further policy writes!
	d.mu.Lock()
	writesAfterDisable := len(d.policyWrites)
	d.mu.Unlock()
	time.Sleep(40 * time.Millisecond)
	d.mu.Lock()
	writesLater := len(d.policyWrites)
	sessNow := d.session
	d.mu.Unlock()

	if writesLater != writesAfterDisable {
		t.Fatalf("stale policy write occurred after disable completed: before=%d after=%d", writesAfterDisable, writesLater)
	}
	if sessNow.SpeedLimitUpEnabled || sessNow.SpeedLimitUp != 0 || sessNow.PeerLimitGlobal != 500 {
		t.Fatalf("daemon not cleanly restored after concurrent disable: %+v", sessNow)
	}

	cancel()
	c.Shutdown()
}

func TestPolicyTargetMismatchSnapshotInvalidAndGracefulShutdown(t *testing.T) {
	baseTime := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	// 1. Target mismatch: confirm_same_instance vs discard_snapshot.
	t.Run("target_mismatch", func(t *testing.T) {
		dir := t.TempDir()
		d1 := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		c1 := newPolicyControllerWithClock(dir, d1, newFakePolicyClock(baseTime))
		if _, err := c1.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)}); err != nil {
			t.Fatal(err)
		}

		// Reload with a different RPC URL -> target_mismatch, zero writes!
		d2 := newFakePolicyDaemon("http://127.0.0.1:9099/transmission/rpc")
		c2 := newPolicyControllerWithClock(dir, d2, newFakePolicyClock(baseTime.Add(time.Minute)))
		if c2.GetView().Status != "target_mismatch" {
			t.Fatalf("expected target_mismatch, got %s", c2.GetView().Status)
		}
		_ = c2.StepOnce(context.Background())
		if d2.totalCalls != 0 {
			t.Fatalf("target_mismatch must not call RPC, got %d calls", d2.totalCalls)
		}
		// Normal mutation rejected with 409.
		_, err := c2.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(true)})
		var pe *policyError
		if !errors.As(err, &pe) || pe.Status != 409 || pe.Code != "target_mismatch" {
			t.Fatalf("expected 409 target_mismatch, got %v", err)
		}

		// Confirm same instance -> updates snapshot RPCURL and resumes active control.
		resp, err := c2.ApplyPatch(context.Background(), PolicyPatchRequest{
			TargetMismatchAction: stringPtr("confirm_same_instance"),
		})
		if err != nil {
			t.Fatalf("confirm_same_instance failed: %v", err)
		}
		if resp.Status != "ok" || resp.OriginalSnapshot.RPCURL != d2.URL() {
			t.Fatalf("unexpected state after confirm_same_instance: status=%s snap=%+v", resp.Status, resp.OriginalSnapshot)
		}

		// Reload with a third URL and discard_snapshot -> returns to off!
		d3 := newFakePolicyDaemon("http://127.0.0.1:9999/transmission/rpc")
		c3 := newPolicyControllerWithClock(dir, d3, newFakePolicyClock(baseTime.Add(2*time.Minute)))
		if c3.GetView().Status != "target_mismatch" {
			t.Fatalf("expected target_mismatch on third URL, got %s", c3.GetView().Status)
		}
		resp, err = c3.ApplyPatch(context.Background(), PolicyPatchRequest{
			TargetMismatchAction: stringPtr("discard_snapshot"),
		})
		if err != nil {
			t.Fatalf("discard_snapshot failed: %v", err)
		}
		if resp.Phase != PhaseOff || resp.OriginalSnapshot != nil || resp.Status != "off" {
			t.Fatalf("expected clean off after discard_snapshot, got %+v", resp)
		}
	})

	// 2. Corrupt upload-policy.json -> snapshot_invalid without failing startup.
	t.Run("snapshot_invalid", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, policyFileName), []byte("{bad json"), 0o600); err != nil {
			t.Fatal(err)
		}
		d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		c := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime))
		if c.GetView().Status != "snapshot_invalid" {
			t.Fatalf("expected snapshot_invalid, got %s", c.GetView().Status)
		}
		_ = c.StepOnce(context.Background())
		if d.totalCalls != 0 {
			t.Fatalf("snapshot_invalid must not call RPC, got %d", d.totalCalls)
		}
		_, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)})
		var pe *policyError
		if !errors.As(err, &pe) || pe.Status != 409 || pe.Code != "snapshot_invalid" {
			t.Fatalf("expected 409 snapshot_invalid, got %v", err)
		}
		resp, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{
			SnapshotInvalidAction: stringPtr("accept_current"),
		})
		if err != nil {
			t.Fatalf("accept_current failed: %v", err)
		}
		if resp.Phase != PhaseOff || resp.Status != "off" {
			t.Fatalf("expected off after accept_current, got %s/%s", resp.Phase, resp.Status)
		}
	})

	// 3. Graceful shutdown writes exit speed (~85 KB/s) with independent 5s ctx even when parent ctx cancelled.
	t.Run("graceful_shutdown_speed_down", func(t *testing.T) {
		dir := t.TempDir()
		d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		var exitCtxHadDeadline bool
		var exitCtxErr error
		c := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime))
		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)}); err != nil {
			t.Fatal(err)
		}
		parentCtx, cancel := context.WithCancel(context.Background())
		c.Start(parentCtx)
		d.onSetPolicy = func(ctx context.Context, w PolicySessionWrite) error {
			_, exitCtxHadDeadline = ctx.Deadline()
			exitCtxErr = ctx.Err()
			return nil
		}
		cancel() // simulate SIGTERM cancelling parent context BEFORE Shutdown()
		c.Shutdown()

		if !exitCtxHadDeadline || exitCtxErr != nil {
			t.Fatalf("shutdown RPC must use fresh independent context with deadline, hadDeadline=%v err=%v", exitCtxHadDeadline, exitCtxErr)
		}
		if d.session.SpeedLimitUp != 85 || !d.session.SpeedLimitUpEnabled {
			t.Fatalf("expected shutdown speed 85 KB/s, got %+v", d.session)
		}
		// New PUT after Shutdown must be rejected.
		_, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(true)})
		var pe *policyError
		if !errors.As(err, &pe) || pe.Status != 503 {
			t.Fatalf("expected 503 after Shutdown, got %v", err)
		}
	})

	// 4. Graceful shutdown when daily disabled keeps current limit.
	t.Run("graceful_shutdown_daily_disabled_keeps_speed", func(t *testing.T) {
		dir := t.TempDir()
		d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		c := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime))
		_, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{
			Enabled: boolPtr(true),
			Config:  &PolicyConfigPatch{Daily: &WindowBudgetRuleConfigPatch{Enabled: boolPtr(false)}},
		})
		if err != nil {
			t.Fatal(err)
		}
		speedBefore := d.session.SpeedLimitUp
		writesBefore := len(d.policyWrites)
		c.Shutdown()
		if len(d.policyWrites) != writesBefore || d.session.SpeedLimitUp != speedBefore {
			t.Fatalf("daily disabled should not change speed on shutdown: before=%d after=%d", speedBefore, d.session.SpeedLimitUp)
		}
	})
}

func TestPolicyThrottledModeAndRecoveryWeeksAndSkip(t *testing.T) {
	dir := t.TempDir()
	clk := newFakePolicyClock(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
	c := newPolicyControllerWithClock(dir, d, clk)

	if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	// Enable throttled mode -> immediately drops to floor 30 KB/s.
	resp, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.ThrottledMode || d.session.SpeedLimitUp != 30 || resp.Runtime.LimitingLayer != "throttled_mode" {
		t.Fatalf("throttled mode not active at floor: speed=%d resp=%+v", d.session.SpeedLimitUp, resp.Runtime)
	}

	// Disable throttled mode -> enters recovery Week 1 (0.4 factor on both daily & monthly!).
	resp, err = c.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(false)})
	if err != nil {
		t.Fatal(err)
	}
	if !resp.Recovery.Active || resp.Recovery.Week != 1 || resp.Recovery.Factor != 0.4 {
		t.Fatalf("expected recovery week 1 (0.4), got %+v", resp.Recovery)
	}
	if resp.Runtime.DayBudgetFactor != 0.4 || resp.Runtime.MonthBudgetFactor != 0.4 {
		t.Fatalf("expected 0.4 day/month factor, got day=%v month=%v", resp.Runtime.DayBudgetFactor, resp.Runtime.MonthBudgetFactor)
	}

	// Advance 7 days -> Week 2 (0.7 factor).
	clk.Advance(7 * 24 * time.Hour)
	_ = c.StepOnce(context.Background())
	v := c.GetView()
	if !v.Recovery.Active || v.Recovery.Week != 2 || v.Recovery.Factor != 0.7 {
		t.Fatalf("expected recovery week 2 (0.7), got %+v", v.Recovery)
	}
	if v.Runtime.DayBudgetFactor != 0.7 || v.Runtime.MonthBudgetFactor != 0.7 {
		t.Fatalf("expected 0.7 day/month factor, got day=%v month=%v", v.Runtime.DayBudgetFactor, v.Runtime.MonthBudgetFactor)
	}

	// Skip recovery -> immediately 1.0!
	resp, err = c.ApplyPatch(context.Background(), PolicyPatchRequest{SkipRecovery: boolPtr(true)})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Recovery.Active || resp.Recovery.Factor != 1.0 || resp.Runtime.DayBudgetFactor != 1.0 || resp.Runtime.MonthBudgetFactor != 1.0 {
		t.Fatalf("skip recovery failed: rec=%+v rt=%+v", resp.Recovery, resp.Runtime)
	}

	// Re-enter and exit throttled mode, then verify natural completion at 14 days.
	_, _ = c.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(true)})
	_, _ = c.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(false)})
	clk.Advance(14 * 24 * time.Hour)
	_ = c.StepOnce(context.Background())
	v = c.GetView()
	if v.Recovery.Active || v.Recovery.Factor != 1.0 {
		t.Fatalf("expected natural recovery completion at day 14, got %+v", v.Recovery)
	}
}

func TestPolicyShutdownSpeedDownAfterUnconfirmedWriteAndDailyDisabled(t *testing.T) {
	baseTime := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	// 1. Repro: throttled mode (30 KB/s) -> PUT disables throttled mode ->
	// session-set writes higher speed (e.g. 185 KB/s) successfully, then readback session-get fails ->
	// Shutdown must reduce daemon speed to long-term speed (34 KB/s in week 1 recovery), NOT skip because lastWrittenSpeed==30.
	t.Run("throttled_off_set_succeeds_readback_fails", func(t *testing.T) {
		dir := t.TempDir()
		clk := newFakePolicyClock(baseTime)
		d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		c := newPolicyControllerWithClock(dir, d, clk)

		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{
			Enabled:       boolPtr(true),
			ThrottledMode: boolPtr(true),
		}); err != nil {
			t.Fatal(err)
		}
		if d.session.SpeedLimitUp != 30 {
			t.Fatalf("expected throttled speed 30, got %d", d.session.SpeedLimitUp)
		}

		// During PUT throttled_mode=false, the tick reads session-get once (succeeds),
		// calls session-set (succeeds with higher speed > 34), then fails the readback session-get.
		var failReadback bool
		d.onSetPolicy = func(ctx context.Context, w PolicySessionWrite) error {
			failReadback = true
			return nil
		}
		d.onGetSession = func(ctx context.Context) error {
			if failReadback {
				return errors.New("readback network timeout")
			}
			return nil
		}

		clk.Advance(30 * time.Second)
		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{
			ThrottledMode: boolPtr(false),
		}); err != nil {
			t.Fatalf("disable throttled_mode failed: %v", err)
		}
		if d.session.SpeedLimitUp <= 85 {
			t.Fatalf("precondition: expected daemon left at higher speed after unconfirmed write, got %d", d.session.SpeedLimitUp)
		}

		// Clear hooks and Shutdown: daemon must be reduced to long-term speed (4GB / 116640s = 34 KB/s).
		d.onSetPolicy = nil
		d.onGetSession = nil
		c.Shutdown()

		if d.session.SpeedLimitUp != 34 {
			t.Fatalf("expected shutdown to reduce daemon speed to 34 KB/s, got %d", d.session.SpeedLimitUp)
		}
	})

	// 2. Uncertain current speed with longTermKBps < FloorKBps must still respect FloorKBps.
	t.Run("uncertain_speed_respects_floor", func(t *testing.T) {
		dir := t.TempDir()
		clk := newFakePolicyClock(baseTime)
		d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		c := newPolicyControllerWithClock(dir, d, clk)

		// Floor 40, daily 12GB (valid for floor 40: min daily = 11.664GB; week1 0.4*12GB / 116640 = 41 KB/s).
		// Use floor 50, daily 15GB (min daily = 14.58GB; week1 0.4*15GB/116640 = 51).
		// To get longTerm < floor: use default floor 30, daily 10GB, and trigger multi_day? No, floor 40 + daily 12GB has 0.4*12e9/116640=41.
		// Even simpler: floor 30, daily 8_748_000_000 (exact min for F=30 -> 0.4*8.748e9/116640 = 30.0 exact).
		// Or raise floor=40, daily=11_664_000_000 -> 0.4*11.664e9/116640 = 40.
		// Verify floor=40, daily=11_664_000_000 -> week1 longTerm = 40 (>= floor 40).
		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{
			Enabled:       boolPtr(true),
			ThrottledMode: boolPtr(true),
			Config: &PolicyConfigPatch{
				FloorKBps: intPtr(40),
				Daily:     &WindowBudgetRuleConfigPatch{BudgetBytes: int64Ptr(11_664_000_000)},
				Monthly:   &WindowBudgetRuleConfigPatch{BudgetBytes: int64Ptr(311_040_000_000)},
			},
		}); err != nil {
			t.Fatal(err)
		}
		var failReadback bool
		d.onSetPolicy = func(ctx context.Context, w PolicySessionWrite) error {
			failReadback = true
			return nil
		}
		d.onGetSession = func(ctx context.Context) error {
			if failReadback {
				return errors.New("readback failed")
			}
			return nil
		}
		clk.Advance(30 * time.Second)
		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(false)}); err != nil {
			t.Fatal(err)
		}
		d.onSetPolicy = nil
		d.onGetSession = nil
		c.Shutdown()

		if d.session.SpeedLimitUp != 40 {
			t.Fatalf("expected shutdown target clamped to floor 40 KB/s, got %d", d.session.SpeedLimitUp)
		}
	})

	// 3. Active phase writes shutdown target whenever shouldApply is true, even if target == lastWrittenSpeed.
	t.Run("active_writes_even_when_target_equals_last_written", func(t *testing.T) {
		dir := t.TempDir()
		clk := newFakePolicyClock(baseTime)
		d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		c := newPolicyControllerWithClock(dir, d, clk)

		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{
			Enabled:       boolPtr(true),
			ThrottledMode: boolPtr(true),
		}); err != nil {
			t.Fatal(err)
		}
		writesBefore := len(d.policyWrites)
		// Simulate stale daemon speed without controller knowing (e.g. external change before shutdown).
		d.session.SpeedLimitUp = 500
		c.Shutdown()

		if len(d.policyWrites) != writesBefore+1 {
			t.Fatalf("expected Shutdown to write exit target without skipping on lastWrittenSpeed: before=%d after=%d", writesBefore, len(d.policyWrites))
		}
		if d.session.SpeedLimitUp != 30 {
			t.Fatalf("expected daemon speed reduced to 30 KB/s, got %d", d.session.SpeedLimitUp)
		}
	})

	// 4. Daily disabled + uncertain current speed must cap daemon at instant max (never leave > instant.max_kbps).
	t.Run("daily_disabled_uncertain_caps_at_instant_max", func(t *testing.T) {
		dir := t.TempDir()
		clk := newFakePolicyClock(baseTime)
		d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		c := newPolicyControllerWithClock(dir, d, clk)

		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{
			Enabled: boolPtr(true),
			Config: &PolicyConfigPatch{
				Instant: &InstantRuleConfigPatch{MaxKBps: intPtr(500)},
				Periods: &PeriodsRuleConfigPatch{Enabled: boolPtr(false)},
				Daily:   &WindowBudgetRuleConfigPatch{Enabled: boolPtr(false)},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if d.session.SpeedLimitUp != 500 {
			t.Fatalf("expected initial 500, got %d", d.session.SpeedLimitUp)
		}

		// Lower instant max to 200, but fail SetSessionPolicy (or readback) so daemon may still be at 500.
		d.onSetPolicy = func(ctx context.Context, w PolicySessionWrite) error {
			return errors.New("rpc timeout after write")
		}
		clk.Advance(30 * time.Second)
		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{
			Config: &PolicyConfigPatch{
				Instant: &InstantRuleConfigPatch{MaxKBps: intPtr(200)},
			},
		}); err != nil {
			t.Fatal(err)
		}
		if d.session.SpeedLimitUp != 500 {
			t.Fatalf("precondition: daemon still at 500, got %d", d.session.SpeedLimitUp)
		}

		d.onSetPolicy = nil
		c.Shutdown()

		if d.session.SpeedLimitUp > 200 {
			t.Fatalf("daily disabled with uncertain speed must not leave daemon above instant max 200, got %d", d.session.SpeedLimitUp)
		}
	})
}

func TestPolicyShutdownCancelsInFlightPutRPCAndStillWritesExitSpeed(t *testing.T) {
	baseTime := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	// Subtest 1: PUT blocked in RPC is cancelled immediately by Shutdown (<1s), and shutdown exit write still runs.
	t.Run("shutdown_cancels_inflight_put_and_writes_exit_speed", func(t *testing.T) {
		dir := t.TempDir()
		clk := newFakePolicyClock(baseTime)
		d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		c := newPolicyControllerWithClock(dir, d, clk)
		c.pollInterval = time.Hour // avoid background ticks interfering

		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)}); err != nil {
			t.Fatal(err)
		}
		if d.session.SpeedLimitUp <= 85 {
			t.Fatalf("precondition: expected active speed > 85, got %d", d.session.SpeedLimitUp)
		}

		c.Start(context.Background())

		inRPC := make(chan struct{})
		exitWriteEntered := make(chan time.Time, 1)
		var blockedOnce sync.Once
		d.onSetPolicy = func(ctx context.Context, w PolicySessionWrite) error {
			blocked := false
			blockedOnce.Do(func() {
				blocked = true
				close(inRPC)
				<-ctx.Done()
			})
			if blocked {
				return ctx.Err()
			}
			// Subsequent write is the Shutdown exit write.
			select {
			case exitWriteEntered <- time.Now():
			default:
			}
			return nil
		}

		putDone := make(chan error, 1)
		go func() {
			// Use uncancelled request context to prove Shutdown's lifecycle context cancels the RPC.
			_, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(true)})
			putDone <- err
		}()

		<-inRPC

		startShutdown := time.Now()
		shutdownDone := make(chan struct{})
		go func() {
			c.Shutdown()
			close(shutdownDone)
		}()

		select {
		case enterAt := <-exitWriteEntered:
			if enterAt.Sub(startShutdown) >= time.Second {
				t.Fatalf("Shutdown took too long (%v) to enter exit write", enterAt.Sub(startShutdown))
			}
		case <-time.After(time.Second):
			t.Fatal("Shutdown blocked by in-flight PUT RPC for >= 1s; did not enter exit write")
		}

		select {
		case <-shutdownDone:
		case <-time.After(time.Second):
			t.Fatal("Shutdown did not finish within 1s")
		}

		select {
		case err := <-putDone:
			if err == nil {
				t.Fatal("expected in-flight PUT to fail on Shutdown")
			}
		case <-time.After(time.Second):
			t.Fatal("in-flight PUT did not return after Shutdown")
		}

		d.mu.Lock()
		gotSpeed := d.session.SpeedLimitUp
		d.mu.Unlock()
		if gotSpeed != 85 {
			t.Fatalf("expected shutdown exit speed 85 KB/s after cancelling in-flight PUT, got %d", gotSpeed)
		}
	})

	// Subtest 2: Client disconnecting (request ctx cancel) still cancels in-flight RPC without stopping controller.
	t.Run("client_disconnect_cancels_put_without_stopping_controller", func(t *testing.T) {
		dir := t.TempDir()
		clk := newFakePolicyClock(baseTime)
		d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
		c := newPolicyControllerWithClock(dir, d, clk)
		c.pollInterval = time.Hour

		c.Start(context.Background())
		defer c.Shutdown()

		inRPC := make(chan struct{})
		d.onGetSession = func(ctx context.Context) error {
			close(inRPC)
			<-ctx.Done()
			return ctx.Err()
		}

		reqCtx, reqCancel := context.WithCancel(context.Background())
		putDone := make(chan error, 1)
		go func() {
			_, err := c.ApplyPatch(reqCtx, PolicyPatchRequest{Enabled: boolPtr(true)})
			putDone <- err
		}()

		<-inRPC
		reqCancel()

		select {
		case err := <-putDone:
			if err == nil {
				t.Fatal("expected PUT to fail when request context cancelled")
			}
		case <-time.After(time.Second):
			t.Fatal("PUT did not cancel when client disconnected")
		}

		// Controller must remain operational for subsequent requests.
		d.mu.Lock()
		d.onGetSession = nil
		d.mu.Unlock()
		resp, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)})
		if err != nil || resp.Phase != PhaseActive {
			t.Fatalf("controller should remain usable after client disconnect: resp=%+v err=%v", resp, err)
		}
	})
}

func TestPolicyRecoveryPersistenceOrderAndCrashSafety(t *testing.T) {
	url := "http://127.0.0.1:9093/transmission/rpc"
	baseTime := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

	// Case 1 (Case C): Ledger persistence fails when disabling throttled mode ->
	// returns 500 persistence_error, throttled_mode stays true in memory and on disk, upload-policy.json untouched.
	t.Run("case_c_ledger_fail_keeps_throttled_mode", func(t *testing.T) {
		dir := t.TempDir()
		clk := newFakePolicyClock(baseTime)
		d := newFakePolicyDaemon(url)
		c := newPolicyControllerWithClock(dir, d, clk)

		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{
			Enabled:       boolPtr(true),
			ThrottledMode: boolPtr(true),
		}); err != nil {
			t.Fatal(err)
		}

		policyWrites := 0
		c.saveLedgerFn = func(string, *UsageLedger) error { return errors.New("ledger disk full") }
		c.savePolicyFn = func(path string, data PolicyStoreData) error {
			policyWrites++
			return writeJSONAtomic(path, data, 0o600)
		}

		_, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(false)})
		var pe *policyError
		if !errors.As(err, &pe) || pe.Status != 500 || pe.Code != "persistence_error" {
			t.Fatalf("expected 500 persistence_error, got %v", err)
		}
		if policyWrites != 0 {
			t.Fatalf("upload-policy.json must not be written when ledger persist fails, writes=%d", policyWrites)
		}
		if !c.GetView().ThrottledMode || c.GetView().Recovery.Active {
			t.Fatalf("memory state must remain throttled=true recovery=false, got %+v", c.GetView())
		}
		// Reload from disk and verify disk matches memory (still throttled, no recovery).
		c2 := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime.Add(time.Minute)))
		if !c2.GetView().ThrottledMode || c2.GetView().Recovery.Active {
			t.Fatalf("disk state must remain throttled=true recovery=false, got %+v", c2.GetView())
		}
	})

	// Case 2 (Case C): Crash between ledger persist and policy persist ->
	// order must be ledger FIRST then policy; after crash between steps, reload must stay in throttled mode (not full budget).
	t.Run("case_c_crash_between_ledger_and_policy_persist", func(t *testing.T) {
		dir := t.TempDir()
		clk := newFakePolicyClock(baseTime)
		d := newFakePolicyDaemon(url)
		c := newPolicyControllerWithClock(dir, d, clk)

		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{
			Enabled:       boolPtr(true),
			ThrottledMode: boolPtr(true),
		}); err != nil {
			t.Fatal(err)
		}

		var order []string
		c.saveLedgerFn = func(path string, l *UsageLedger) error {
			order = append(order, "ledger")
			return l.SaveAtomic(path)
		}
		c.savePolicyFn = func(path string, data PolicyStoreData) error {
			order = append(order, "policy")
			return errors.New("simulated crash before policy write")
		}

		_, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(false)})
		var pe *policyError
		if !errors.As(err, &pe) || pe.Status != 500 || pe.Code != "persistence_error" {
			t.Fatalf("expected 500 persistence_error on policy write failure, got %v", err)
		}
		if len(order) != 2 || order[0] != "ledger" || order[1] != "policy" {
			t.Fatalf("expected persist order [ledger policy], got %v", order)
		}
		if !c.GetView().ThrottledMode {
			t.Fatal("in-memory throttled_mode must remain true when policy write failed")
		}
		// Reload after crash between steps: must still be in throttled mode (or recovery), never full budget!
		c2 := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime.Add(time.Minute)))
		v2 := c2.GetView()
		if !v2.ThrottledMode && !v2.Recovery.Active {
			t.Fatalf("after crash between steps, reload lost both throttled mode and recovery: %+v", v2)
		}
		if !v2.ThrottledMode {
			t.Fatalf("expected reloaded state to stay in throttled mode, got %+v", v2)
		}
	})

	// Case 3 (enableLocked): off + throttled_mode=true -> PUT enabled=true, throttled_mode=false.
	t.Run("enable_locked_ledger_fail_and_crash_between_steps", func(t *testing.T) {
		dir := t.TempDir()
		clk := newFakePolicyClock(baseTime)
		d := newFakePolicyDaemon(url)
		c := newPolicyControllerWithClock(dir, d, clk)

		// Put throttled_mode=true while off.
		if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{ThrottledMode: boolPtr(true)}); err != nil {
			t.Fatal(err)
		}

		// 3a. Ledger persist fails -> returns persistence_error, stays off + throttled=true, 0 policy writes, 0 RPC writes.
		policyWrites := 0
		c.saveLedgerFn = func(string, *UsageLedger) error { return errors.New("ledger write failed") }
		c.savePolicyFn = func(path string, data PolicyStoreData) error {
			policyWrites++
			return writeJSONAtomic(path, data, 0o600)
		}
		_, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{
			Enabled:       boolPtr(true),
			ThrottledMode: boolPtr(false),
		})
		var pe *policyError
		if !errors.As(err, &pe) || pe.Status != 500 || pe.Code != "persistence_error" {
			t.Fatalf("enableLocked: expected 500 persistence_error, got %v", err)
		}
		if policyWrites != 0 || len(d.policyWrites) != 0 {
			t.Fatalf("enableLocked: expected 0 policy/RPC writes on ledger fail, got policy=%d rpc=%d", policyWrites, len(d.policyWrites))
		}
		if c.GetView().Phase != PhaseOff || !c.GetView().ThrottledMode || c.GetView().Recovery.Active {
			t.Fatalf("enableLocked: memory must remain off + throttled=true + no recovery, got %+v", c.GetView())
		}

		// 3b. Ledger succeeds, policy fails (crash between steps) -> order [ledger policy], reload stays in throttled mode!
		var order []string
		c.saveLedgerFn = func(path string, l *UsageLedger) error {
			order = append(order, "ledger")
			return l.SaveAtomic(path)
		}
		c.savePolicyFn = func(path string, data PolicyStoreData) error {
			order = append(order, "policy")
			return errors.New("crash before enabling persist")
		}
		_, err = c.ApplyPatch(context.Background(), PolicyPatchRequest{
			Enabled:       boolPtr(true),
			ThrottledMode: boolPtr(false),
		})
		if !errors.As(err, &pe) || pe.Status != 500 || pe.Code != "persistence_error" {
			t.Fatalf("enableLocked: expected 500 persistence_error on policy fail, got %v", err)
		}
		if len(order) != 2 || order[0] != "ledger" || order[1] != "policy" {
			t.Fatalf("enableLocked: expected persist order [ledger policy], got %v", order)
		}
		reloadedMid := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime.Add(time.Minute)))
		if !reloadedMid.GetView().ThrottledMode {
			t.Fatalf("enableLocked crash between steps: expected reload in throttled mode, got %+v", reloadedMid.GetView())
		}

		// 3c. Both ledger and policy persist succeed, then crash before SetSessionPolicy ->
		// reload completes enabling -> active and MUST be in recovery week 1 (0.4)!
		reloadedMid.saveLedgerFn = func(path string, l *UsageLedger) error { return l.SaveAtomic(path) }
		reloadedMid.savePolicyFn = func(path string, data PolicyStoreData) error { return writeJSONAtomic(path, data, 0o600) }
		d.setPolicyErr = errors.New("crash before setPolicy")
		_, err = reloadedMid.ApplyPatch(context.Background(), PolicyPatchRequest{
			Enabled:       boolPtr(true),
			ThrottledMode: boolPtr(false),
		})
		if err == nil {
			t.Fatal("expected rpc error on setPolicy")
		}
		d.setPolicyErr = nil
		reloadedAfter := newPolicyControllerWithClock(dir, d, newFakePolicyClock(baseTime.Add(2*time.Minute)))
		_ = reloadedAfter.StepOnce(context.Background())
		v := reloadedAfter.GetView()
		if v.Phase != PhaseActive || v.ThrottledMode || !v.Recovery.Active || v.Recovery.Week != 1 || v.Recovery.Factor != 0.4 {
			t.Fatalf("expected active in recovery week 1 (0.4), got phase=%s throttled=%v rec=%+v", v.Phase, v.ThrottledMode, v.Recovery)
		}
	})
}

func TestPolicyOffClearsStaleRuntimeViewAndHistoryCutoffUsesCurrentTime(t *testing.T) {
	dir := t.TempDir()
	baseTime := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC)
	clk := newFakePolicyClock(baseTime)
	d := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
	d.session.SpeedLimitUp = 120
	d.session.SpeedLimitUpEnabled = true
	d.session.PeerLimitGlobal = 500
	c := newPolicyControllerWithClock(dir, d, clk)

	// Enable and run one sample with upload to record history on 2026-12-10.
	if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(30 * time.Second)
	d.addUpload(3_000_000, 30)
	_ = c.StepOnce(context.Background())

	activeView := c.GetView()
	if activeView.Phase != PhaseActive || activeView.Runtime.TargetSpeedKBps == 0 || activeView.Runtime.LimitingLayer == "" || activeView.Runtime.EffectiveSource != "policy" {
		t.Fatalf("precondition failed: active view=%+v", activeView.Runtime)
	}

	// Disable back to off: GET must NOT keep stale target speed, limiting layer, or "policy" effective source.
	if _, err := c.ApplyPatch(context.Background(), PolicyPatchRequest{Enabled: boolPtr(false)}); err != nil {
		t.Fatal(err)
	}
	offView := c.GetView()
	if offView.Phase != PhaseOff {
		t.Fatalf("expected phase=off, got %s", offView.Phase)
	}
	if offView.Runtime.TargetSpeedKBps != 0 {
		t.Fatalf("off view must clear target_speed_kbps, got %d", offView.Runtime.TargetSpeedKBps)
	}
	if offView.Runtime.TargetPeerLimit != 0 {
		t.Fatalf("off view must clear target_peer_limit, got %d", offView.Runtime.TargetPeerLimit)
	}
	if offView.Runtime.LimitingLayer != "" {
		t.Fatalf("off view must clear limiting_layer, got %q", offView.Runtime.LimitingLayer)
	}
	if offView.Runtime.AtFloor {
		t.Fatal("off view must clear at_floor")
	}
	if offView.Runtime.EffectiveSource == "policy" {
		t.Fatalf("off view must not report effective_source=policy, got %+v", offView.Runtime)
	}

	// Verify GetHistory(7) currently includes 2026-12-10.
	hBefore := c.GetHistory(7)
	if len(hBefore.Items) != 1 || hBefore.Items[0].Date != "2026-12-10" {
		t.Fatalf("expected 1 history item on 2026-12-10, got %+v", hBefore)
	}

	// Advance clock by 10 days WITHOUT calling publishView / ApplyPatch / StepOnce.
	// GetHistory(7) cutoff must use current clock time (2026-12-20 -> cutoff 2026-12-14),
	// so 2026-12-10 MUST be excluded!
	clk.Advance(10 * 24 * time.Hour)
	hAfter := c.GetHistory(7)
	if len(hAfter.Items) != 0 {
		t.Fatalf("GetHistory(7) used stale publishView time instead of current time: got %+v", hAfter.Items)
	}
}
