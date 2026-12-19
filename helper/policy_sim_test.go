package main

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

const (
	simStepSec   = 30
	simTicksHour = 3600 / simStepSec  // 120
	simTicksDay  = 86400 / simStepSec // 2880
	simTicks30d  = 30 * simTicksDay   // 86400
	simTicks90d  = 90 * simTicksDay   // 259200
)

// independentSampleVerifier tracks exact 30-second sample deltas independently
// of UsageLedger's 5-minute buckets to verify rolling-window upper bounds.
type independentSampleVerifier struct {
	ring1h  [simTicksHour]int64
	ring24h [simTicksDay]int64
	ring30d [simTicks30d]int64
	pos1h   int
	pos24h  int
	pos30d  int
	sum1h   int64
	sum24h  int64
	sum30d  int64

	maxEst1h  float64
	maxEst24h float64
	maxEst30d float64
}

func (v *independentSampleVerifier) Push(rawBytes int64) (est1h, est24h, est30d float64) {
	v.sum1h += rawBytes - v.ring1h[v.pos1h]
	v.ring1h[v.pos1h] = rawBytes
	v.pos1h++
	if v.pos1h == simTicksHour {
		v.pos1h = 0
	}

	v.sum24h += rawBytes - v.ring24h[v.pos24h]
	v.ring24h[v.pos24h] = rawBytes
	v.pos24h++
	if v.pos24h == simTicksDay {
		v.pos24h = 0
	}

	v.sum30d += rawBytes - v.ring30d[v.pos30d]
	v.ring30d[v.pos30d] = rawBytes
	v.pos30d++
	if v.pos30d == simTicks30d {
		v.pos30d = 0
	}

	est1h = float64(v.sum1h) * policyOverheadMultiplier
	est24h = float64(v.sum24h) * policyOverheadMultiplier
	est30d = float64(v.sum30d) * policyOverheadMultiplier
	if est1h > v.maxEst1h {
		v.maxEst1h = est1h
	}
	if est24h > v.maxEst24h {
		v.maxEst24h = est24h
	}
	if est30d > v.maxEst30d {
		v.maxEst30d = est30d
	}
	return est1h, est24h, est30d
}

func windowUpperBound(budgetBytes int64, floorKBps int, windowSec int64) float64 {
	return float64(budgetBytes) + policyOverheadMultiplier*float64(floorKBps)*1000.0*float64(windowSec)
}

func newSimController(t *testing.T, dir string, start time.Time, cfg PolicyConfig) (*PolicyController, *fakePolicyDaemon, *fakePolicyClock) {
	t.Helper()
	clk := newFakePolicyClock(start)
	daemon := newFakePolicyDaemon("http://127.0.0.1:9093/transmission/rpc")
	ctrl := newPolicyControllerWithClock(dir, daemon, clk)
	// Avoid 25,920 fsyncs per 90-day scenario; dedicated persistence tests verify atomic disk I/O.
	ctrl.saveLedgerFn = func(string, *UsageLedger) error { return nil }

	ctx := context.Background()
	_, err := ctrl.ApplyPatch(ctx, PolicyPatchRequest{
		Enabled: boolPtr(true),
		Config: &PolicyConfigPatch{
			FloorKBps: intPtr(cfg.FloorKBps),
			Instant:   &InstantRuleConfigPatch{Enabled: boolPtr(cfg.Instant.Enabled), MaxKBps: intPtr(cfg.Instant.MaxKBps)},
			Periods:   &PeriodsRuleConfigPatch{Enabled: boolPtr(cfg.Periods.Enabled), Slots: cfg.Periods.Slots},
			Hourly:    &WindowBudgetRuleConfigPatch{Enabled: boolPtr(cfg.Hourly.Enabled), BudgetBytes: int64Ptr(cfg.Hourly.BudgetBytes)},
			Sustained: &SustainedRuleConfigPatch{
				Enabled:               boolPtr(cfg.Sustained.Enabled),
				HighSpeedKBps:         intPtr(cfg.Sustained.HighSpeedKBps),
				WindowMinutes:         intPtr(cfg.Sustained.WindowMinutes),
				TriggerMinutes:        intPtr(cfg.Sustained.TriggerMinutes),
				CooldownMinutes:       intPtr(cfg.Sustained.CooldownMinutes),
				DailyHighSpeedMinutes: intPtr(cfg.Sustained.DailyHighSpeedMinutes),
			},
			Daily:     &WindowBudgetRuleConfigPatch{Enabled: boolPtr(cfg.Daily.Enabled), BudgetBytes: int64Ptr(cfg.Daily.BudgetBytes)},
			MultiDay:  &MultiDayRuleConfigPatch{Enabled: boolPtr(cfg.MultiDay.Enabled), ThresholdPercent: intPtr(cfg.MultiDay.ThresholdPercent), ConsecutiveDays: intPtr(cfg.MultiDay.ConsecutiveDays), Factor: &cfg.MultiDay.Factor},
			Monthly:   &WindowBudgetRuleConfigPatch{Enabled: boolPtr(cfg.Monthly.Enabled), BudgetBytes: int64Ptr(cfg.Monthly.BudgetBytes)},
			PeerLimit: &PeerLimitRuleConfigPatch{Enabled: boolPtr(cfg.PeerLimit.Enabled), MaxPeers: intPtr(cfg.PeerLimit.MaxPeers)},
		},
	})
	if err != nil {
		t.Fatalf("sim enable failed: %v", err)
	}
	return ctrl, daemon, clk
}

func TestSimulation90DaysAllSixScenarios(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, loc)
	ctx := context.Background()

	var (
		mu                  sync.Mutex
		defaultLast30dAvgGB float64
		defaultMax30dGB     float64
		noMultiDayAvgGB     float64
		noMultiDayMax30dGB  float64
	)

	t.Run("scenarios", func(t *testing.T) {
		// Scenario 1: 满载（默认配置）
		t.Run("full_load_default", func(t *testing.T) {
			t.Parallel()
			cfg := DefaultPolicyConfig()
			ctrl, daemon, clk := newSimController(t, t.TempDir(), start, cfg)
			v := &independentSampleVerifier{}

			bound1h := windowUpperBound(cfg.Hourly.BudgetBytes, cfg.FloorKBps, hourWindowSeconds)
			bound24h := windowUpperBound(cfg.Daily.BudgetBytes, cfg.FloorKBps, dayWindowSeconds)
			bound30d := windowUpperBound(cfg.Monthly.BudgetBytes, cfg.FloorKBps, monthWindowSeconds)

			var last30dRaw int64
			for tick := 0; tick < simTicks90d; tick++ {
				if !daemon.session.SpeedLimitUpEnabled || daemon.session.SpeedLimitUp < cfg.FloorKBps {
					t.Fatalf("tick %d: invalid written daemon limit: %+v", tick, daemon.session)
				}
				actualKBps := daemon.session.SpeedLimitUp // full load demand > all caps
				rawBytes := int64(actualKBps) * 1000 * simStepSec

				clk.Advance(simStepSec * time.Second)
				daemon.addUpload(rawBytes, simStepSec)
				if tick >= simTicks90d-simTicks30d {
					last30dRaw += rawBytes
				}
				e1, e24, e30 := v.Push(rawBytes)
				if e1 > bound1h {
					t.Fatalf("tick %d: 1h est %.0f > upper bound %.0f", tick, e1, bound1h)
				}
				if e24 > bound24h {
					t.Fatalf("tick %d: 24h est %.0f > upper bound %.0f", tick, e24, bound24h)
				}
				if e30 > bound30d {
					t.Fatalf("tick %d: 30d est %.0f > upper bound %.0f", tick, e30, bound30d)
				}
				_ = ctrl.StepOnce(ctx)
			}
			avg := float64(last30dRaw) / 30.0 / 1e9
			max30 := v.maxEst30d / 1e9
			mu.Lock()
			defaultLast30dAvgGB = avg
			defaultMax30dGB = max30
			mu.Unlock()
			t.Logf("full_load_default: last30d_raw_avg=%.2f GB/day, max1h=%.2f GB, max24h=%.2f GB, max30d=%.2f GB",
				avg, v.maxEst1h/1e9, v.maxEst24h/1e9, max30)
			if avg < 4.5 || avg > 8.5 {
				t.Fatalf("unexpected default daily raw avg %.2f GB/day", avg)
			}
		})

		// Scenario 2: 关闭多日减半
		t.Run("full_load_no_multi_day", func(t *testing.T) {
			t.Parallel()
			cfg := DefaultPolicyConfig()
			cfg.MultiDay.Enabled = false
			ctrl, daemon, clk := newSimController(t, t.TempDir(), start, cfg)
			v := &independentSampleVerifier{}

			bound1h := windowUpperBound(cfg.Hourly.BudgetBytes, cfg.FloorKBps, hourWindowSeconds)
			bound24h := windowUpperBound(cfg.Daily.BudgetBytes, cfg.FloorKBps, dayWindowSeconds)
			bound30d := windowUpperBound(cfg.Monthly.BudgetBytes, cfg.FloorKBps, monthWindowSeconds)

			var last30dRaw int64
			for tick := 0; tick < simTicks90d; tick++ {
				actualKBps := daemon.session.SpeedLimitUp
				rawBytes := int64(actualKBps) * 1000 * simStepSec

				clk.Advance(simStepSec * time.Second)
				daemon.addUpload(rawBytes, simStepSec)
				if tick >= simTicks90d-simTicks30d {
					last30dRaw += rawBytes
				}
				e1, e24, e30 := v.Push(rawBytes)
				if e1 > bound1h || e24 > bound24h || e30 > bound30d {
					t.Fatalf("tick %d: bound exceeded (1h=%.0f/%.0f, 24h=%.0f/%.0f, 30d=%.0f/%.0f)",
						tick, e1, bound1h, e24, bound24h, e30, bound30d)
				}
				_ = ctrl.StepOnce(ctx)
			}
			avg := float64(last30dRaw) / 30.0 / 1e9
			max30 := v.maxEst30d / 1e9
			mu.Lock()
			noMultiDayAvgGB = avg
			noMultiDayMax30dGB = max30
			mu.Unlock()
			t.Logf("full_load_no_multi_day: last30d_raw_avg=%.2f GB/day, max24h=%.2f GB, max30d=%.2f GB",
				avg, v.maxEst24h/1e9, max30)
		})

		// Scenario 3: 突发（交替高突发与空闲，验证持续高速冷却与上界）
		t.Run("burst_traffic", func(t *testing.T) {
			t.Parallel()
			cfg := DefaultPolicyConfig()
			// Raise hourly budget slightly so bursts stay > 200 KB/s long enough to trigger sustained cooldown!
			cfg.Hourly.BudgetBytes = 2_000_000_000
			ctrl, daemon, clk := newSimController(t, t.TempDir(), start, cfg)
			v := &independentSampleVerifier{}

			bound1h := windowUpperBound(cfg.Hourly.BudgetBytes, cfg.FloorKBps, hourWindowSeconds)
			bound24h := windowUpperBound(cfg.Daily.BudgetBytes, cfg.FloorKBps, dayWindowSeconds)
			bound30d := windowUpperBound(cfg.Monthly.BudgetBytes, cfg.FloorKBps, monthWindowSeconds)

			cooldownHits := 0
			for tick := 0; tick < simTicks90d; tick++ {
				// Cycle every 6 hours: 2h full demand (1000 KB/s), 4h idle (0 KB/s).
				cyclePos := tick % (6 * simTicksHour)
				demandKBps := 0
				if cyclePos < 2*simTicksHour {
					demandKBps = 1000
				}
				actualKBps := daemon.session.SpeedLimitUp
				if demandKBps < actualKBps {
					actualKBps = demandKBps
				}
				rawBytes := int64(actualKBps) * 1000 * simStepSec

				clk.Advance(simStepSec * time.Second)
				daemon.addUpload(rawBytes, simStepSec)
				e1, e24, e30 := v.Push(rawBytes)
				if e1 > bound1h || e24 > bound24h || e30 > bound30d {
					t.Fatalf("tick %d: burst bound exceeded (1h=%.0f/%.0f, 24h=%.0f/%.0f, 30d=%.0f/%.0f)",
						tick, e1, bound1h, e24, bound24h, e30, bound30d)
				}
				_ = ctrl.StepOnce(ctx)
				if ctrl.lastLimiting == "sustained_cooldown" {
					cooldownHits++
				}
			}
			t.Logf("burst_traffic: cooldown_ticks=%d, max1h=%.2f GB, max24h=%.2f GB, max30d=%.2f GB",
				cooldownHits, v.maxEst1h/1e9, v.maxEst24h/1e9, v.maxEst30d/1e9)
			if cooldownHits == 0 {
				t.Fatal("expected sustained cooldown to trigger during repeated high-speed bursts")
			}
		})

		// Scenario 4: 线路模式加恢复期
		t.Run("throttled_mode_and_recovery", func(t *testing.T) {
			t.Parallel()
			cfg := DefaultPolicyConfig()
			ctrl, daemon, clk := newSimController(t, t.TempDir(), start, cfg)
			v := &independentSampleVerifier{}

			bound1h := windowUpperBound(cfg.Hourly.BudgetBytes, cfg.FloorKBps, hourWindowSeconds)
			bound24h := windowUpperBound(cfg.Daily.BudgetBytes, cfg.FloorKBps, dayWindowSeconds)
			bound30d := windowUpperBound(cfg.Monthly.BudgetBytes, cfg.FloorKBps, monthWindowSeconds)
			bound24hWeek1 := windowUpperBound(int64(float64(cfg.Daily.BudgetBytes)*0.4), cfg.FloorKBps, dayWindowSeconds)
			bound24hWeek2 := windowUpperBound(int64(float64(cfg.Daily.BudgetBytes)*0.7), cfg.FloorKBps, dayWindowSeconds)

			throttleStart := 20 * simTicksDay
			throttleEnd := 30 * simTicksDay
			week1End := 37 * simTicksDay
			week2End := 44 * simTicksDay

			sawWeek1 := false
			sawWeek2 := false
			sawFullAfterRecovery := false

			for tick := 0; tick < simTicks90d; tick++ {
				if tick == throttleStart {
					if _, err := ctrl.ApplyPatch(ctx, PolicyPatchRequest{ThrottledMode: boolPtr(true)}); err != nil {
						t.Fatal(err)
					}
				}
				if tick == throttleEnd {
					if _, err := ctrl.ApplyPatch(ctx, PolicyPatchRequest{ThrottledMode: boolPtr(false)}); err != nil {
						t.Fatal(err)
					}
				}
				if tick >= throttleStart && tick < throttleEnd {
					if daemon.session.SpeedLimitUp != cfg.FloorKBps {
						t.Fatalf("tick %d: throttled mode limit=%d, want floor %d", tick, daemon.session.SpeedLimitUp, cfg.FloorKBps)
					}
				}

				actualKBps := daemon.session.SpeedLimitUp
				rawBytes := int64(actualKBps) * 1000 * simStepSec
				clk.Advance(simStepSec * time.Second)
				daemon.addUpload(rawBytes, simStepSec)
				e1, e24, e30 := v.Push(rawBytes)
				if e1 > bound1h || e24 > bound24h || e30 > bound30d {
					t.Fatalf("tick %d: overall bound exceeded", tick)
				}
				// After 10 full days at floor speed, prior 24h usage has fully aged out,
				// so recovery week 1 (40%) and week 2 (70%) must strictly obey their reduced 24h bounds!
				if tick > throttleEnd+simTicksDay && tick < week1End {
					if e24 > bound24hWeek1 {
						t.Fatalf("tick %d (week1): 24h est %.0f > week1 bound %.0f", tick, e24, bound24hWeek1)
					}
				}
				if tick > week1End+simTicksDay && tick < week2End {
					if e24 > bound24hWeek2 {
						t.Fatalf("tick %d (week2): 24h est %.0f > week2 bound %.0f", tick, e24, bound24hWeek2)
					}
				}
				_ = ctrl.StepOnce(ctx)

				if tick == throttleEnd+simTicksDay {
					if ctrl.lastEval.DayBudgetFactor == 0.4 && ctrl.lastEval.MonthBudgetFactor == 0.4 {
						sawWeek1 = true
					}
				}
				if tick == week1End+simTicksDay {
					if ctrl.lastEval.DayBudgetFactor == 0.7 && ctrl.lastEval.MonthBudgetFactor == 0.7 {
						sawWeek2 = true
					}
				}
				if tick == week2End+simTicksDay {
					if ctrl.lastEval.MonthBudgetFactor == 1.0 {
						sawFullAfterRecovery = true
					}
				}
			}
			if !sawWeek1 || !sawWeek2 || !sawFullAfterRecovery {
				t.Fatalf("recovery phases not observed properly: w1=%v w2=%v full=%v", sawWeek1, sawWeek2, sawFullAfterRecovery)
			}
		})

		// Scenario 5: 预算下降（旧用量超新预算时保持最低速度，滑出窗口后严格满足新上界）
		t.Run("budget_decrease", func(t *testing.T) {
			t.Parallel()
			cfg := DefaultPolicyConfig()
			cfg.Daily.BudgetBytes = 15_000_000_000
			cfg.Monthly.BudgetBytes = 350_000_000_000
			ctrl, daemon, clk := newSimController(t, t.TempDir(), start, cfg)
			v := &independentSampleVerifier{}

			dropTick := 35 * simTicksDay
			newDaily := int64(10_000_000_000)
			newMonthly := int64(250_000_000_000)
			bound1h := windowUpperBound(cfg.Hourly.BudgetBytes, cfg.FloorKBps, hourWindowSeconds)
			bound24hNew := windowUpperBound(newDaily, cfg.FloorKBps, dayWindowSeconds)
			bound30dNew := windowUpperBound(newMonthly, cfg.FloorKBps, monthWindowSeconds)

			stayedAtFloorAfterDrop := true
			checkedFloorAfterDrop := false

			for tick := 0; tick < simTicks90d; tick++ {
				if tick == dropTick {
					if _, err := ctrl.ApplyPatch(ctx, PolicyPatchRequest{
						Config: &PolicyConfigPatch{
							Daily:   &WindowBudgetRuleConfigPatch{BudgetBytes: int64Ptr(newDaily)},
							Monthly: &WindowBudgetRuleConfigPatch{BudgetBytes: int64Ptr(newMonthly)},
						},
					}); err != nil {
						t.Fatal(err)
					}
				}

				actualKBps := daemon.session.SpeedLimitUp
				rawBytes := int64(actualKBps) * 1000 * simStepSec
				clk.Advance(simStepSec * time.Second)
				daemon.addUpload(rawBytes, simStepSec)
				e1, e24, e30 := v.Push(rawBytes)
				if e1 > bound1h {
					t.Fatalf("tick %d: 1h bound exceeded", tick)
				}
				// Right after budget decrease, while existing 30d usage > newMonthly, speed must stay at floor!
				if tick > dropTick && tick < dropTick+simTicksDay && e30 > float64(newMonthly) {
					checkedFloorAfterDrop = true
					if daemon.session.SpeedLimitUp != cfg.FloorKBps {
						stayedAtFloorAfterDrop = false
					}
				}
				// Once pre-drop usage has slid out of each window, the new upper bounds must strictly hold.
				if tick >= dropTick+simTicksDay && e24 > bound24hNew {
					t.Fatalf("tick %d: post-drop 24h est %.0f > new bound %.0f", tick, e24, bound24hNew)
				}
				if tick >= dropTick+simTicks30d && e30 > bound30dNew {
					t.Fatalf("tick %d: post-drop 30d est %.0f > new bound %.0f", tick, e30, bound30dNew)
				}
				_ = ctrl.StepOnce(ctx)
			}
			if !checkedFloorAfterDrop || !stayedAtFloorAfterDrop {
				t.Fatalf("expected floor speed while over new budget: checked=%v stayed=%v", checkedFloorAfterDrop, stayedAtFloorAfterDrop)
			}
		})

		// Scenario 6: 停机（退出降速 -> 停机 2 天期间 daemon 继续以退出限速上传 -> 重启均摊并标明估算 -> 滑出窗口后恢复上界）
		t.Run("service_downtime", func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			cfg := DefaultPolicyConfig()
			ctrl, daemon, clk := newSimController(t, dir, start, cfg)
			v := &independentSampleVerifier{}

			bound1h := windowUpperBound(cfg.Hourly.BudgetBytes, cfg.FloorKBps, hourWindowSeconds)
			bound24h := windowUpperBound(cfg.Daily.BudgetBytes, cfg.FloorKBps, dayWindowSeconds)
			bound30d := windowUpperBound(cfg.Monthly.BudgetBytes, cfg.FloorKBps, monthWindowSeconds)

			downStart := 30 * simTicksDay
			downTicks := 2 * simTicksDay // 2 days downtime
			downEnd := downStart + downTicks

			var shutdownLimit int
			for tick := 0; tick < simTicks90d; tick++ {
				if tick == downStart {
					// Enable real disk save right before shutdown so reload sees exact state!
					ctrl.saveLedgerFn = func(path string, l *UsageLedger) error {
						return l.SaveAtomic(path)
					}
					ctrl.ledger.dirty = true
					ctrl.Shutdown()
					shutdownLimit = daemon.session.SpeedLimitUp
					if shutdownLimit < cfg.FloorKBps || shutdownLimit > 85 {
						t.Fatalf("expected shutdown exit limit in [%d, 85], got %d", cfg.FloorKBps, shutdownLimit)
					}
				}

				if tick >= downStart && tick < downEnd {
					// Helper is stopped; daemon keeps uploading at shutdownLimit!
					rawBytes := int64(shutdownLimit) * 1000 * simStepSec
					clk.Advance(simStepSec * time.Second)
					daemon.addUpload(rawBytes, simStepSec)
					v.Push(rawBytes)
					continue
				}

				if tick == downEnd {
					// Helper restarts from persisted upload-policy.json + upload-ledger.json!
					reloaded := newPolicyControllerWithClock(dir, daemon, clk)
					reloaded.saveLedgerFn = func(string, *UsageLedger) error { return nil }
					ctrl = reloaded
					// First tick after restart ingests downtime delta and marks estimated!
					_ = ctrl.StepOnce(ctx)
					hist := ctrl.GetHistory(90)
					foundEst := false
					for _, h := range hist.Items {
						if h.HasEstimated {
							foundEst = true
							break
						}
					}
					if !foundEst {
						t.Fatalf("expected estimated daily history entries after downtime (dir=%s)", filepath.Base(dir))
					}
				}

				actualKBps := daemon.session.SpeedLimitUp
				rawBytes := int64(actualKBps) * 1000 * simStepSec
				clk.Advance(simStepSec * time.Second)
				daemon.addUpload(rawBytes, simStepSec)
				e1, e24, e30 := v.Push(rawBytes)
				// Before downtime, and after affected windows slide out, bounds must strictly hold.
				if tick < downStart || tick >= downEnd+simTicksHour {
					if e1 > bound1h {
						t.Fatalf("tick %d: 1h bound exceeded: %.0f > %.0f", tick, e1, bound1h)
					}
				}
				if tick < downStart || tick >= downEnd+simTicksDay {
					if e24 > bound24h {
						t.Fatalf("tick %d: 24h bound exceeded: %.0f > %.0f", tick, e24, bound24h)
					}
				}
				if tick < downStart || tick >= downEnd+simTicks30d {
					if e30 > bound30d {
						t.Fatalf("tick %d: 30d bound exceeded: %.0f > %.0f", tick, e30, bound30d)
					}
				}
				_ = ctrl.StepOnce(ctx)
			}
			t.Logf("service_downtime: shutdown_limit=%d KB/s, max24h=%.2f GB, max30d=%.2f GB",
				shutdownLimit, v.maxEst24h/1e9, v.maxEst30d/1e9)
		})
	})

	if noMultiDayAvgGB <= defaultLast30dAvgGB {
		t.Fatalf("disabling multi-day halving should yield higher avg than default (%.2f <= %.2f)", noMultiDayAvgGB, defaultLast30dAvgGB)
	}
	if noMultiDayMax30dGB <= defaultMax30dGB {
		t.Fatalf("disabling multi-day halving should yield higher 30d max (%.2f <= %.2f)", noMultiDayMax30dGB, defaultMax30dGB)
	}
}
