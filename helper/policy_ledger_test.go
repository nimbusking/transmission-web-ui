package main

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func bruteForceBucketSum(l *UsageLedger, firstB, lastB int64) int64 {
	var sum int64
	for b := firstB; b <= lastB; b++ {
		sum += l.bucketRaw(b)
	}
	return sum
}

func TestLedgerTenSamplingPhasesAndConservativeBoundaries(t *testing.T) {
	// 10 distinct start offsets within a 5-minute (300s) bucket.
	phases := []int64{0, 17, 30, 59, 91, 150, 187, 240, 271, 299}
	loc := time.FixedZone("CST", 8*3600)

	for _, phase := range phases {
		l := newUsageLedger()
		baseUnix := time.Date(2026, 12, 18, 0, 0, 0, 0, loc).Unix() + phase
		wall := time.Unix(baseUnix, 0).In(loc)
		var mono time.Duration

		var uploaded int64
		// First sample sets baseline.
		l.RecordSample(SessionStats{
			CumulativeUploadedBytes: uploaded,
			CumulativeSessionCount:  1,
			CurrentUploadedBytes:    uploaded,
			CurrentSecondsActive:    100,
		}, wall, mono)

		// Upload 100 KB/s for 30s -> 3 MB in the very first interval [base, base+30).
		wall = wall.Add(30 * time.Second)
		mono += 30 * time.Second
		uploaded += 3_000_000
		l.RecordSample(SessionStats{
			CumulativeUploadedBytes: uploaded,
			CumulativeSessionCount:  1,
			CurrentUploadedBytes:    uploaded,
			CurrentSecondsActive:    130,
		}, wall, mono)

		// Advance 59m 30s with 0 new upload -> t = base + 3600s (1h after start).
		// Because the initial upload intersected bucket floor(base/300),
		// at t = base + 3600 - 1, bucket floor(base/300) MUST still be counted!
		for i := 0; i < 118; i++ {
			wall = wall.Add(30 * time.Second)
			mono += 30 * time.Second
			l.RecordSample(SessionStats{
				CumulativeUploadedBytes: uploaded,
				CumulativeSessionCount:  1,
				CurrentUploadedBytes:    uploaded,
				CurrentSecondsActive:    130 + int64(i+1)*30,
			}, wall, mono)
		}
		// Now at base + 3570s (30s before 1h mark): ALL 3,000,000 bytes MUST be in 1h window.
		got1h := l.WindowRawBytes(l.LogicalNow(wall), hourWindowSeconds)
		if got1h != 3_000_000 {
			t.Fatalf("phase=%d at +3570s: 1h window=%d, want 3000000", phase, got1h)
		}

		// Verify sliding cache matches brute force for 24h and 30d.
		nowL := l.LogicalNow(wall)
		got24 := l.WindowRawBytes(nowL, dayWindowSeconds)
		want24 := bruteForceBucketSum(l, floorDiv(nowL-dayWindowSeconds, 300), floorDiv(nowL, 300))
		if got24 != want24 || got24 != 3_000_000 {
			t.Fatalf("phase=%d 24h cache=%d brute=%d", phase, got24, want24)
		}
		got30d := l.WindowRawBytes(nowL, monthWindowSeconds)
		want30d := bruteForceBucketSum(l, floorDiv(nowL-monthWindowSeconds, 300), floorDiv(nowL, 300))
		if got30d != want30d || got30d != 3_000_000 {
			t.Fatalf("phase=%d 30d cache=%d brute=%d", phase, got30d, want30d)
		}

		// Advance to exactly 1h after start of first bucket: if phase > 0, bucket 0 still intersects [now-3600, now]!
		wall = wall.Add(30 * time.Second)
		mono += 30 * time.Second
		l.RecordSample(SessionStats{
			CumulativeUploadedBytes: uploaded,
			CumulativeSessionCount:  1,
			CurrentUploadedBytes:    uploaded,
			CurrentSecondsActive:    3700,
		}, wall, mono)
		nowL = l.LogicalNow(wall)
		gotAt1h := l.WindowRawBytes(nowL, hourWindowSeconds)
		if phase > 0 && gotAt1h < 3_000_000 {
			t.Fatalf("phase=%d at +3600s: conservative window released bucket early: got %d", phase, gotAt1h)
		}
		// Advance until winStart is strictly past the last bucket touched by [base, base+30).
		lastTouchedB := floorDiv(baseUnix+29, 300)
		for floorDiv(l.LogicalNow(wall)-hourWindowSeconds, 300) <= lastTouchedB {
			wall = wall.Add(30 * time.Second)
			mono += 30 * time.Second
			l.RecordSample(SessionStats{
				CumulativeUploadedBytes: uploaded,
				CumulativeSessionCount:  1,
				CurrentUploadedBytes:    uploaded,
				CurrentSecondsActive:    3700,
			}, wall, mono)
		}
		if gotAfter := l.WindowRawBytes(l.LogicalNow(wall), hourWindowSeconds); gotAfter != 0 {
			t.Fatalf("phase=%d after all touched buckets exited: expected 0 in 1h window, got %d", phase, gotAfter)
		}
	}
}

func TestLedgerSessionRestartAndRollbackCases(t *testing.T) {
	loc := time.UTC
	wall := time.Date(2026, 12, 18, 12, 0, 0, 0, loc)
	var mono time.Duration
	l := newUsageLedger()

	// Baseline: cum=10000, cur=1000, sessionCount=5, secActive=100
	l.RecordSample(SessionStats{
		CumulativeUploadedBytes: 10000,
		CumulativeSessionCount:  5,
		CurrentUploadedBytes:    1000,
		CurrentSecondsActive:    100,
	}, wall, mono)

	// 1. Normal same-session increment: +500
	wall = wall.Add(30 * time.Second)
	mono += 30 * time.Second
	res := l.RecordSample(SessionStats{
		CumulativeUploadedBytes: 10500,
		CumulativeSessionCount:  5,
		CurrentUploadedBytes:    1500,
		CurrentSecondsActive:    130,
	}, wall, mono)
	if res.SessionChanged || res.DeltaBytes != 500 {
		t.Fatalf("normal increment: %+v", res)
	}

	// 2. Normal daemon restart: daemon saved 10800 on shutdown (+300 before stop), then restarted with sessionCount=6 and uploaded 200 -> cum=11000, cur=200.
	// Expect delta = max(cumDiff=500, cur=200) = 500.
	wall = wall.Add(30 * time.Second)
	mono += 30 * time.Second
	res = l.RecordSample(SessionStats{
		CumulativeUploadedBytes: 11000,
		CumulativeSessionCount:  6,
		CurrentUploadedBytes:    200,
		CurrentSecondsActive:    10,
	}, wall, mono)
	if !res.SessionChanged || res.DeltaBytes != 500 {
		t.Fatalf("normal daemon restart: got %+v, want sessionChanged=true delta=500", res)
	}

	// 3. Daemon crash with cumulative rollback NOT yet caught up:
	// last_cum=11000, crashed and rolled back to 10200 on disk, restarted (sessionCount=7) and uploaded 300 -> cum=10500, cur=300.
	// cumDiff = -500, cur = 300 -> delta = 300 (non-negative!).
	wall = wall.Add(30 * time.Second)
	mono += 30 * time.Second
	res = l.RecordSample(SessionStats{
		CumulativeUploadedBytes: 10500,
		CumulativeSessionCount:  7,
		CurrentUploadedBytes:    300,
		CurrentSecondsActive:    5,
	}, wall, mono)
	if !res.SessionChanged || res.DeltaBytes != 300 {
		t.Fatalf("rollback not caught up: got %+v, want sessionChanged=true delta=300", res)
	}

	// 4. Daemon crash with cumulative rollback ALREADY caught up:
	// last_cum=10500, crashed and rolled back to 10000, restarted (sessionCount=8) and uploaded 800 -> cum=10800, cur=800.
	// cumDiff = 300, cur = 800 -> delta = max(300, 800) = 800! (If we only compared cumDiff, we'd lose 500 bytes.)
	wall = wall.Add(30 * time.Second)
	mono += 30 * time.Second
	res = l.RecordSample(SessionStats{
		CumulativeUploadedBytes: 10800,
		CumulativeSessionCount:  8,
		CurrentUploadedBytes:    800,
		CurrentSecondsActive:    20,
	}, wall, mono)
	if !res.SessionChanged || res.DeltaBytes != 800 {
		t.Fatalf("rollback already caught up: got %+v, want sessionChanged=true delta=800", res)
	}

	// 5. secondsActive decreased even with same sessionCount -> still detected as session change.
	wall = wall.Add(30 * time.Second)
	mono += 30 * time.Second
	res = l.RecordSample(SessionStats{
		CumulativeUploadedBytes: 10900,
		CumulativeSessionCount:  8,
		CurrentUploadedBytes:    900,
		CurrentSecondsActive:    5,
	}, wall, mono)
	if !res.SessionChanged || res.DeltaBytes != 900 {
		t.Fatalf("secondsActive decrease: got %+v, want sessionChanged=true delta=900", res)
	}

	totalExpected := int64(500 + 500 + 300 + 800 + 900)
	if got := l.WindowRawBytes(l.LogicalNow(wall), hourWindowSeconds); got != totalExpected {
		t.Fatalf("total window bytes=%d, want %d", got, totalExpected)
	}
	if len(l.events) != 4 {
		t.Fatalf("expected 4 daemon_restart events, got %d", len(l.events))
	}
}

func TestLedgerDowntimeDistributionAndRetention(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "upload-ledger.json")
	loc := time.FixedZone("CST", 8*3600)
	t0 := time.Date(2026, 10, 1, 0, 0, 0, 0, loc)

	l := newUsageLedger()
	l.RecordSample(SessionStats{
		CumulativeUploadedBytes: 1000,
		CumulativeSessionCount:  1,
		CurrentUploadedBytes:    1000,
		CurrentSecondsActive:    100,
	}, t0, 0)
	if err := l.SaveAtomic(path); err != nil {
		t.Fatal(err)
	}

	// Check file mode is 0600.
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("ledger file perm=%o, want 0600", info.Mode().Perm())
	}

	// Simulate 50 days of service downtime during which 500 GB (10 GB/day) were uploaded.
	reloaded, wasReset, _ := LoadOrInitLedger(path, t0.Add(50*24*time.Hour))
	if wasReset {
		t.Fatal("valid ledger should not reset")
	}
	t1 := t0.Add(50 * 24 * time.Hour)
	res := reloaded.RecordSample(SessionStats{
		CumulativeUploadedBytes: 1000 + 500_000_000_000,
		CumulativeSessionCount:  1,
		CurrentUploadedBytes:    1000 + 500_000_000_000,
		CurrentSecondsActive:    100 + 50*86400,
	}, t1, 0)
	if !res.DowntimeEst || res.DeltaBytes != 500_000_000_000 {
		t.Fatalf("downtime sample result=%+v", res)
	}

	// 30-day window should see ~300 GB (10 GB/day * 30 days), NOT all 500 GB jammed into 30 days!
	got30d := reloaded.WindowRawBytes(reloaded.LogicalNow(t1), monthWindowSeconds)
	if math.Abs(float64(got30d)-300_000_000_000) > 100_000_000 {
		t.Fatalf("30d retained bytes=%d, want ~300GB", got30d)
	}

	// Daily history should have 50 days, each ~10 GB and marked estimated.
	hist := reloaded.History(t1, 90)
	if len(hist) != 50 {
		t.Fatalf("expected 50 daily entries, got %d", len(hist))
	}
	for _, h := range hist {
		if h.RawBytes != 10_000_000_000 || h.EstimatedRawBytes != 10_000_000_000 {
			t.Fatalf("unexpected daily downtime entry: %+v", h)
		}
	}
}

func TestLedgerClockRollbackAndForwardJump(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "upload-ledger.json")
	loc := time.UTC
	wall := time.Date(2026, 12, 18, 10, 0, 0, 0, loc)
	var mono time.Duration

	l := newUsageLedger()
	l.RecordSample(SessionStats{CurrentUploadedBytes: 0, CumulativeUploadedBytes: 0, CumulativeSessionCount: 1}, wall, mono)
	wall = wall.Add(30 * time.Second)
	mono += 30 * time.Second
	l.RecordSample(SessionStats{CurrentUploadedBytes: 5_000_000, CumulativeUploadedBytes: 5_000_000, CumulativeSessionCount: 1, CurrentSecondsActive: 30}, wall, mono)
	l.StartCooldown(l.LogicalNow(wall), 30) // 30-minute cooldown

	// Runtime wall-clock forward jump (+5 hours) while monotonic advances only 30s:
	// usage MUST NOT leave 1h window and cooldown MUST remain active!
	wallJumpFwd := wall.Add(5 * time.Hour)
	mono += 30 * time.Second
	l.RecordSample(SessionStats{CurrentUploadedBytes: 5_000_000, CumulativeUploadedBytes: 5_000_000, CumulativeSessionCount: 1, CurrentSecondsActive: 60}, wallJumpFwd, mono)
	if got := l.WindowRawBytes(l.LogicalNow(wallJumpFwd), hourWindowSeconds); got != 5_000_000 {
		t.Fatalf("runtime wall forward jump evicted 1h window: got %d", got)
	}
	if !l.InCooldown(l.LogicalNow(wallJumpFwd)) {
		t.Fatal("runtime wall forward jump prematurely ended cooldown")
	}

	// Runtime wall-clock rollback (-10 hours) while monotonic advances 30s:
	wallRollback := wall.Add(-10 * time.Hour)
	mono += 30 * time.Second
	l.RecordSample(SessionStats{CurrentUploadedBytes: 5_000_000, CumulativeUploadedBytes: 5_000_000, CumulativeSessionCount: 1, CurrentSecondsActive: 90}, wallRollback, mono)
	if got := l.WindowRawBytes(l.LogicalNow(wallRollback), hourWindowSeconds); got != 5_000_000 {
		t.Fatalf("runtime wall rollback broke 1h window: got %d", got)
	}
	if !l.InCooldown(l.LogicalNow(wallRollback)) {
		t.Fatal("runtime wall rollback broke cooldown")
	}

	// Save & reload with wall clock earlier than lastWallUnix (restart clock rollback):
	// interval treated as 0 -> no quota released, cooldown NOT shortened!
	if err := l.SaveAtomic(path); err != nil {
		t.Fatal(err)
	}
	reloaded, wasReset, _ := LoadOrInitLedger(path, wall)
	if wasReset {
		t.Fatal("unexpected reset")
	}
	earlierWall := wall.Add(-2 * time.Hour)
	res := reloaded.RecordSample(SessionStats{CurrentUploadedBytes: 6_000_000, CumulativeUploadedBytes: 6_000_000, CumulativeSessionCount: 1, CurrentSecondsActive: 120}, earlierWall, 0)
	if res.DtSeconds != 0 {
		t.Fatalf("restart rollback should yield dt=0, got %d", res.DtSeconds)
	}
	if got := reloaded.WindowRawBytes(reloaded.LogicalNow(earlierWall), hourWindowSeconds); got != 6_000_000 {
		t.Fatalf("restart rollback lost/released usage: got %d, want 6000000", got)
	}
	if !reloaded.InCooldown(reloaded.LogicalNow(earlierWall)) {
		t.Fatal("restart rollback prematurely ended cooldown")
	}
}

func TestLedgerMidnightCrossingAndMultiDayHalvingPersistence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "upload-ledger.json")
	loc := time.FixedZone("CST", 8*3600)
	cfg := DefaultPolicyConfig()

	// Cross-midnight sample from 23:59:45 to 00:00:15 (30s, 3000 bytes -> 1500 each day).
	l := newUsageLedger()
	t0 := time.Date(2026, 12, 18, 23, 59, 45, 0, loc)
	l.RecordSample(SessionStats{CumulativeSessionCount: 1}, t0, 0)
	t1 := t0.Add(30 * time.Second)
	l.RecordSample(SessionStats{
		CumulativeUploadedBytes: 3000,
		CumulativeSessionCount:  1,
		CurrentUploadedBytes:    3000,
		CurrentSecondsActive:    30,
	}, t1, 30*time.Second)

	if l.dailyTotals["2026-12-18"].RawBytes != 1500 || l.dailyTotals["2026-12-19"].RawBytes != 1500 {
		t.Fatalf("cross-midnight split wrong: d1=%+v d2=%+v", l.dailyTotals["2026-12-18"], l.dailyTotals["2026-12-19"])
	}
	// 24h rolling window does NOT reset after crossing midnight!
	if got24 := l.WindowRawBytes(l.LogicalNow(t1), dayWindowSeconds); got24 != 3000 {
		t.Fatalf("24h window reset across midnight: got %d, want 3000", got24)
	}

	// Populate two consecutive high-usage days (>= 75% of 10GB = 7.5GB est => 7GB raw -> 7.7GB est).
	l.dailyTotals["2026-12-16"] = &DailyUsageEntry{Date: "2026-12-16", RawBytes: 7_000_000_000}
	l.dailyTotals["2026-12-17"] = &DailyUsageEntry{Date: "2026-12-17", RawBytes: 7_000_000_000}
	day18 := time.Date(2026, 12, 18, 0, 5, 0, 0, loc)
	f, halved, changed := l.EvaluateMultiDay(cfg, day18, false)
	if !halved || f != 0.5 || !changed {
		t.Fatalf("day18 multi-day halving: f=%v halved=%v changed=%v", f, halved, changed)
	}

	// Persist and reload on same day: decision must remain halved even if config changes later.
	if err := l.SaveAtomic(path); err != nil {
		t.Fatal(err)
	}
	reloaded, _, _ := LoadOrInitLedger(path, day18.Add(2*time.Hour))
	f2, halved2, changed2 := reloaded.EvaluateMultiDay(cfg, day18.Add(2*time.Hour), false)
	if !halved2 || f2 != 0.5 || changed2 {
		t.Fatalf("reloaded same day should keep persisted halving: f=%v halved=%v changed=%v", f2, halved2, changed2)
	}

	// Next day (day19): even if day18 also had high usage, consecutive halving is forbidden!
	reloaded.dailyTotals["2026-12-18"] = &DailyUsageEntry{Date: "2026-12-18", RawBytes: 7_000_000_000}
	day19 := time.Date(2026, 12, 19, 0, 5, 0, 0, loc)
	f3, halved3, _ := reloaded.EvaluateMultiDay(cfg, day19, false)
	if halved3 || f3 != 1.0 {
		t.Fatalf("day19 should not halve consecutively: f=%v halved=%v", f3, halved3)
	}

	// Day20 during recovery: multi-day halving is paused!
	reloaded.dailyTotals["2026-12-19"] = &DailyUsageEntry{Date: "2026-12-19", RawBytes: 7_000_000_000}
	day20 := time.Date(2026, 12, 20, 0, 5, 0, 0, loc)
	f4, halved4, _ := reloaded.EvaluateMultiDay(cfg, day20, true)
	if halved4 || f4 != 1.0 {
		t.Fatalf("day20 during recovery should not halve: f=%v halved=%v", f4, halved4)
	}

	// Daily disabled -> multi-day halving disabled simultaneously.
	cfgNoDaily := ClonePolicyConfig(cfg)
	cfgNoDaily.Daily.Enabled = false
	day21 := time.Date(2026, 12, 21, 0, 5, 0, 0, loc)
	reloaded.dailyTotals["2026-12-20"] = &DailyUsageEntry{Date: "2026-12-20", RawBytes: 7_000_000_000}
	f5, halved5, _ := reloaded.EvaluateMultiDay(cfgNoDaily, day21, false)
	if halved5 || f5 != 1.0 {
		t.Fatalf("daily disabled should disable multi-day: f=%v halved=%v", f5, halved5)
	}
}

func TestLedgerCorruptRecoveryAnd24hPenalty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "upload-ledger.json")
	if err := os.WriteFile(path, []byte("{corrupt json"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)
	l, wasReset, backup := LoadOrInitLedger(path, now)
	if !wasReset {
		t.Fatal("expected corrupt ledger to trigger reset")
	}
	expectedBackup := path + ".corrupt-" + strconv.FormatInt(now.Unix(), 10)
	if backup != expectedBackup {
		t.Fatalf("backup=%q, want %q", backup, expectedBackup)
	}
	if _, err := os.Stat(expectedBackup); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}

	// 0.5 factor active during 24h window.
	f, active := l.LedgerResetFactor(l.LogicalNow(now))
	if !active || f != 0.5 {
		t.Fatalf("expected 0.5 ledger reset factor, got f=%v active=%v", f, active)
	}
	// After 24h, factor expires back to 1.0.
	fAfter, activeAfter := l.LedgerResetFactor(l.LogicalNow(now) + 24*3600)
	if activeAfter || fAfter != 1.0 {
		t.Fatalf("expected ledger reset factor expired after 24h, got f=%v active=%v", fAfter, activeAfter)
	}
}

func TestLedgerSameProcessLongGapMarkedEstimated(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	wall := time.Date(2026, 12, 18, 10, 0, 0, 0, loc)
	var mono time.Duration
	var uploaded int64

	l := newUsageLedger()
	l.RecordSample(SessionStats{
		CumulativeUploadedBytes: uploaded,
		CumulativeSessionCount:  1,
		CurrentUploadedBytes:    uploaded,
		CurrentSecondsActive:    100,
	}, wall, mono)

	// 1. Normal 30s sample -> NOT estimated, continuous.
	wall = wall.Add(30 * time.Second)
	mono += 30 * time.Second
	uploaded += 3_000_000
	res := l.RecordSample(SessionStats{
		CumulativeUploadedBytes: uploaded,
		CumulativeSessionCount:  1,
		CurrentUploadedBytes:    uploaded,
		CurrentSecondsActive:    130,
	}, wall, mono)
	if res.DowntimeEst || !res.Continuous {
		t.Fatalf("30s sample must not be estimated: %+v", res)
	}

	// 2. Slight jitter (60s and boundary 90s) -> NOT estimated, continuous.
	for _, dt := range []time.Duration{60 * time.Second, 90 * time.Second} {
		wall = wall.Add(dt)
		mono += dt
		uploaded += 1_000_000
		res = l.RecordSample(SessionStats{
			CumulativeUploadedBytes: uploaded,
			CumulativeSessionCount:  1,
			CurrentUploadedBytes:    uploaded,
			CurrentSecondsActive:    130 + int64(mono/time.Second),
		}, wall, mono)
		if res.DowntimeEst || !res.Continuous {
			t.Fatalf("%v jitter sample must not be estimated: %+v", dt, res)
		}
	}
	if d := l.dailyTotals["2026-12-18"]; d == nil || d.RawBytes != 5_000_000 || d.EstimatedRawBytes != 0 {
		t.Fatalf("normal/jitter samples should have 0 estimated bytes, got %+v", d)
	}

	// 3. Same-process gap just over 90s (91s) -> MUST be marked estimated and not continuous.
	wall = wall.Add(91 * time.Second)
	mono += 91 * time.Second
	uploaded += 910_000
	res = l.RecordSample(SessionStats{
		CumulativeUploadedBytes: uploaded,
		CumulativeSessionCount:  1,
		CurrentUploadedBytes:    uploaded,
		CurrentSecondsActive:    130 + int64(mono/time.Second),
	}, wall, mono)
	if !res.DowntimeEst || res.Continuous || res.DeltaBytes != 910_000 {
		t.Fatalf("91s gap must be marked estimated and non-continuous: %+v", res)
	}
	if d := l.dailyTotals["2026-12-18"]; d == nil || d.EstimatedRawBytes != 910_000 {
		t.Fatalf("expected 910000 estimated bytes after 91s gap, got %+v", d)
	}

	// 4. Long same-process gap (10 minutes = 600s, e.g. daemon unreachable or policy off) ->
	// evenly distributed across 5-minute buckets and marked estimated.
	gapStartLogical := l.LogicalNow(wall)
	wall = wall.Add(10 * time.Minute)
	mono += 10 * time.Minute
	uploaded += 6_000_000
	res = l.RecordSample(SessionStats{
		CumulativeUploadedBytes: uploaded,
		CumulativeSessionCount:  1,
		CurrentUploadedBytes:    uploaded,
		CurrentSecondsActive:    130 + int64(mono/time.Second),
	}, wall, mono)
	if !res.DowntimeEst || res.Continuous || res.DeltaBytes != 6_000_000 {
		t.Fatalf("10m same-process gap must be marked estimated: %+v", res)
	}
	if d := l.dailyTotals["2026-12-18"]; d == nil || d.RawBytes != 11_910_000 || d.EstimatedRawBytes != 6_910_000 {
		t.Fatalf("unexpected daily totals after 10m gap: %+v", d)
	}
	// Verify buckets spanned by the 10m gap carry estimated bytes.
	gapEndLogical := l.LogicalNow(wall)
	firstB := floorDiv(gapStartLogical, bucketSeconds)
	lastB := floorDiv(gapEndLogical-1, bucketSeconds)
	var estSum int64
	nonZeroEstBuckets := 0
	for b := firstB; b <= lastB; b++ {
		slot := l.ring[b&bucketRingMask]
		if slot.Index == b && slot.EstimatedRawBytes > 0 {
			estSum += slot.EstimatedRawBytes
			nonZeroEstBuckets++
		}
	}
	if nonZeroEstBuckets < 2 || estSum < 6_000_000 {
		t.Fatalf("expected 10m gap distributed across >=2 estimated buckets (>=6000000), got buckets=%d estSum=%d", nonZeroEstBuckets, estSum)
	}
}
