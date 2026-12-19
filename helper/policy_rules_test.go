package main

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestValidatePolicyConfigDefaultsAndErrors(t *testing.T) {
	def := DefaultPolicyConfig()
	if err := ValidatePolicyConfig(def); err != nil {
		t.Fatalf("default policy config invalid: %v", err)
	}

	// Exact boundary values at default F=30 KB/s:
	// hourly min = 30 * 1000 * 4860 = 145,800,000
	// daily min  = 30 * 1000 * 116640 * 10 / 4 = 8,748,000,000 (~8.75 GB)
	// monthly min = 30 * 1000 * 3110400 * 10 / 4 = 233,280,000,000 (~233.28 GB)
	exact := ClonePolicyConfig(def)
	exact.Hourly.BudgetBytes = 145_800_000
	exact.Daily.BudgetBytes = 8_748_000_000
	exact.Monthly.BudgetBytes = 233_280_000_000
	if err := ValidatePolicyConfig(exact); err != nil {
		t.Fatalf("exact minimum budgets should pass: %v", err)
	}

	cases := []struct {
		name      string
		mutate    func(*PolicyConfig)
		wantInErr string
	}{
		{"disable instant", func(c *PolicyConfig) { c.Instant.Enabled = false }, "instant"},
		{"floor too low", func(c *PolicyConfig) { c.FloorKBps = 9 }, "floor_kbps"},
		{"floor too high", func(c *PolicyConfig) { c.FloorKBps = 1001 }, "floor_kbps"},
		{"floor > instant", func(c *PolicyConfig) { c.FloorKBps = 600 }, "instant"},
		{"floor > period slot", func(c *PolicyConfig) {
			c.FloorKBps = 160
			c.Daily.BudgetBytes = 100_000_000_000
			c.Monthly.BudgetBytes = 3_000_000_000_000
		}, "periods.slots"},
		{"floor > sustained high speed", func(c *PolicyConfig) {
			c.FloorKBps = 250
			c.Periods.Enabled = false
			c.Hourly.BudgetBytes = 2_000_000_000
			c.Daily.BudgetBytes = 100_000_000_000
			c.Monthly.BudgetBytes = 3_000_000_000_000
		}, "sustained.high_speed_kbps"},
		{"hourly budget below floor recovery", func(c *PolicyConfig) { c.Hourly.BudgetBytes = 145_799_999 }, "hourly.budget_bytes"},
		{"daily budget below floor recovery", func(c *PolicyConfig) { c.Daily.BudgetBytes = 8_747_999_999 }, "daily.budget_bytes"},
		{"monthly budget below floor recovery", func(c *PolicyConfig) { c.Monthly.BudgetBytes = 233_279_999_999 }, "monthly.budget_bytes"},
		{"period crosses midnight", func(c *PolicyConfig) {
			c.Periods.Slots = []PeriodSlot{
				{StartHour: 22, EndHour: 6, MaxKBps: 200, BudgetPercent: 50},
				{StartHour: 6, EndHour: 22, MaxKBps: 200, BudgetPercent: 50},
			}
		}, "midnight"},
		{"period overlap", func(c *PolicyConfig) {
			c.Periods.Slots = []PeriodSlot{
				{StartHour: 0, EndHour: 12, MaxKBps: 200, BudgetPercent: 50},
				{StartHour: 10, EndHour: 24, MaxKBps: 200, BudgetPercent: 50},
			}
		}, "overlap"},
		{"period gap", func(c *PolicyConfig) {
			c.Periods.Slots = []PeriodSlot{
				{StartHour: 0, EndHour: 10, MaxKBps: 200, BudgetPercent: 50},
				{StartHour: 12, EndHour: 24, MaxKBps: 200, BudgetPercent: 50},
			}
		}, "gap"},
		{"period incomplete day start", func(c *PolicyConfig) {
			c.Periods.Slots = []PeriodSlot{
				{StartHour: 1, EndHour: 24, MaxKBps: 200, BudgetPercent: 100},
			}
		}, "starting at 0"},
		{"period incomplete day end", func(c *PolicyConfig) {
			c.Periods.Slots = []PeriodSlot{
				{StartHour: 0, EndHour: 23, MaxKBps: 200, BudgetPercent: 100},
			}
		}, "ending at 24"},
		{"period sum != 100", func(c *PolicyConfig) {
			c.Periods.Slots[0].BudgetPercent = 30
		}, "sum to 100"},
		{"multi_day factor < 0.4", func(c *PolicyConfig) { c.MultiDay.Factor = 0.3 }, "multi_day.factor"},
		{"multi_day factor >= 1.0", func(c *PolicyConfig) { c.MultiDay.Factor = 1.0 }, "multi_day.factor"},
		{"sustained trigger > window", func(c *PolicyConfig) { c.Sustained.TriggerMinutes = 80 }, "sustained.trigger_minutes"},
		{"peer_limit max_peers 0", func(c *PolicyConfig) { c.PeerLimit.MaxPeers = 0 }, "peer_limit.max_peers"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := ClonePolicyConfig(def)
			tc.mutate(&c)
			err := ValidatePolicyConfig(c)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantInErr)
			}
			if !strings.Contains(err.Error(), tc.wantInErr) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantInErr)
			}
		})
	}

	// Disabled layers must not fail validation even with otherwise invalid values.
	disabled := ClonePolicyConfig(def)
	disabled.Periods.Enabled = false
	disabled.Periods.Slots = nil
	disabled.Hourly.Enabled = false
	disabled.Hourly.BudgetBytes = 1
	disabled.Sustained.Enabled = false
	disabled.Sustained.HighSpeedKBps = 1
	disabled.Daily.Enabled = false
	disabled.Daily.BudgetBytes = 1
	disabled.MultiDay.Enabled = false
	disabled.MultiDay.Factor = 0.1
	disabled.Monthly.Enabled = false
	disabled.Monthly.BudgetBytes = 1
	disabled.PeerLimit.Enabled = false
	disabled.PeerLimit.MaxPeers = 0
	if err := ValidatePolicyConfig(disabled); err != nil {
		t.Fatalf("disabled layers should be skipped in validation, got %v", err)
	}
}

func TestEvaluateRulesMultiLayerAndToggles(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 18, 2, 0, 0, 0, loc) // 00-07 slot (500 KB/s, 40%)
	def := DefaultPolicyConfig()

	// Fresh 0 usage during 00-07:
	// instant = 500, period cap = 500 (pacing = 4GB/2.5h = 444 KB/s), daily = 10GB/6h = 462 KB/s,
	// hourly = 1GB/15m = 1111 KB/s, monthly = 250GB/3d = 964 KB/s -> period pacing wins at 444 KB/s.
	out := EvaluateRules(RuleEvalInput{
		Config:               def,
		NowWall:              now,
		MultiDayFactor:       1.0,
		LedgerResetFactor:    1.0,
		RecoveryFactor:       1.0,
		OriginalPeerLimit:    500,
		HasOriginalPeerLimit: true,
	})
	if out.TargetSpeedKBps != 444 || out.LimitingLayer != "period" {
		t.Fatalf("got speed=%d layer=%s, want 444/period", out.TargetSpeedKBps, out.LimitingLayer)
	}
	if out.TargetPeerLimit != 200 {
		t.Fatalf("target peer limit=%d, want 200", out.TargetPeerLimit)
	}

	// Disable periods and daily -> instant 500 wins.
	cfgNoPeriodDaily := ClonePolicyConfig(def)
	cfgNoPeriodDaily.Periods.Enabled = false
	cfgNoPeriodDaily.Daily.Enabled = false
	out = EvaluateRules(RuleEvalInput{
		Config:            cfgNoPeriodDaily,
		NowWall:           now,
		MultiDayFactor:    1.0,
		LedgerResetFactor: 1.0,
		RecoveryFactor:    1.0,
	})
	if out.TargetSpeedKBps != 500 || out.LimitingLayer != "instant" {
		t.Fatalf("got %d/%s, want 500/instant", out.TargetSpeedKBps, out.LimitingLayer)
	}

	// Hourly exhausted -> floor 30 KB/s with limiting_layer=hourly.
	out = EvaluateRules(RuleEvalInput{
		Config:            def,
		NowWall:           now,
		HourlyRawBytes:    1_000_000_000, // est = 1.1 GB > 1 GB
		MultiDayFactor:    1.0,
		LedgerResetFactor: 1.0,
		RecoveryFactor:    1.0,
	})
	if out.TargetSpeedKBps != 30 || out.LimitingLayer != "hourly" || !out.AtFloor {
		t.Fatalf("exhausted hourly: got %+v", out)
	}

	// Sustained cooldown triggered (12 high slots) -> floor 30 KB/s.
	out = EvaluateRules(RuleEvalInput{
		Config:             def,
		NowWall:            now,
		SustainedHighSlots: 12,
		MultiDayFactor:     1.0,
		LedgerResetFactor:  1.0,
		RecoveryFactor:     1.0,
	})
	if out.TargetSpeedKBps != 30 || out.LimitingLayer != "sustained_cooldown" || !out.TriggerCooldown {
		t.Fatalf("sustained trigger: got %+v", out)
	}

	// Daily high speed total reached (48 slots) -> capped at 200 KB/s.
	out = EvaluateRules(RuleEvalInput{
		Config:            def,
		NowWall:           now,
		DailyHighSlots:    48,
		MultiDayFactor:    1.0,
		LedgerResetFactor: 1.0,
		RecoveryFactor:    1.0,
	})
	if out.TargetSpeedKBps != 200 || out.LimitingLayer != "sustained_daily" {
		t.Fatalf("sustained daily cap: got %+v", out)
	}

	// Monthly nearly exhausted -> monthly limits speed.
	out = EvaluateRules(RuleEvalInput{
		Config:            def,
		NowWall:           now,
		MonthlyRawBytes:   220_000_000_000, // est = 242 GB, rem = 8 GB / 3d = 30.86 KB/s -> 30 KB/s
		MultiDayFactor:    1.0,
		LedgerResetFactor: 1.0,
		RecoveryFactor:    1.0,
	})
	if out.TargetSpeedKBps != 30 || out.LimitingLayer != "monthly" {
		t.Fatalf("monthly limit: got %+v", out)
	}

	// Throttled mode overrides everything to floor_kbps.
	out = EvaluateRules(RuleEvalInput{
		Config:            def,
		ThrottledMode:     true,
		NowWall:           now,
		MultiDayFactor:    1.0,
		LedgerResetFactor: 1.0,
		RecoveryFactor:    1.0,
	})
	if out.TargetSpeedKBps != 30 || out.LimitingLayer != "throttled_mode" || !out.AtFloor {
		t.Fatalf("throttled mode: got %+v", out)
	}
}

func TestComposeBudgetFactorsAndRecovery(t *testing.T) {
	// Minimum, never multiplied.
	dayF, monthF := ComposeBudgetFactors(0.5, 0.5, 0.4)
	if math.Abs(dayF-0.4) > 1e-9 || math.Abs(monthF-0.4) > 1e-9 {
		t.Fatalf("got day=%v month=%v, want 0.4/0.4", dayF, monthF)
	}

	// Multi-day + ledger reset do NOT affect monthly budget.
	dayF, monthF = ComposeBudgetFactors(0.5, 0.5, 1.0)
	if math.Abs(dayF-0.5) > 1e-9 || math.Abs(monthF-1.0) > 1e-9 {
		t.Fatalf("got day=%v month=%v, want 0.5/1.0", dayF, monthF)
	}

	// Recovery week 1, week 2, week 3+.
	f, w, done := RecoveryFactor(true, 0)
	if f != 0.4 || w != 1 || done {
		t.Fatalf("day 0 recovery: %v %d %v", f, w, done)
	}
	f, w, done = RecoveryFactor(true, 7*86400-1)
	if f != 0.4 || w != 1 || done {
		t.Fatalf("end week 1 recovery: %v %d %v", f, w, done)
	}
	f, w, done = RecoveryFactor(true, 7*86400)
	if f != 0.7 || w != 2 || done {
		t.Fatalf("start week 2 recovery: %v %d %v", f, w, done)
	}
	f, w, done = RecoveryFactor(true, 14*86400)
	if f != 1.0 || w != 0 || !done {
		t.Fatalf("start week 3 recovery: %v %d %v", f, w, done)
	}
}

func TestPeerLimitAndTimezoneAndShutdownTarget(t *testing.T) {
	// Peer limit rules.
	if got := ComputeTargetPeerLimit(PeerLimitRuleConfig{Enabled: true, MaxPeers: 200}, 500); got != 200 {
		t.Fatalf("expected 200, got %d", got)
	}
	if got := ComputeTargetPeerLimit(PeerLimitRuleConfig{Enabled: true, MaxPeers: 200}, 120); got != 120 {
		t.Fatalf("expected original lower 120, got %d", got)
	}
	if got := ComputeTargetPeerLimit(PeerLimitRuleConfig{Enabled: true, MaxPeers: 200}, 0); got != 0 {
		t.Fatalf("expected original 0 preserved, got %d", got)
	}
	if got := ComputeTargetPeerLimit(PeerLimitRuleConfig{Enabled: false, MaxPeers: 200}, 500); got != 500 {
		t.Fatalf("disabled peer limit should keep 500, got %d", got)
	}

	// Timezone: same UTC instant falls into different local period slots.
	def := DefaultPolicyConfig()
	utcTime := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC) // 12:00 UTC -> 20:00 CST (evening 150 KB/s)
	cst := time.FixedZone("CST", 8*3600)
	slotUTC, _, _, ok := FindPeriodSlot(def, utcTime)
	if !ok || slotUTC.MaxKBps != 400 {
		t.Fatalf("UTC 12:00 should be 07-18 slot (400 KB/s), got %+v", slotUTC)
	}
	slotCST, _, _, ok := FindPeriodSlot(def, utcTime.In(cst))
	if !ok || slotCST.MaxKBps != 150 {
		t.Fatalf("CST 20:00 should be 18-24 slot (150 KB/s), got %+v", slotCST)
	}

	// Shutdown target speed: default 10 GB / 32.4h = 85 KB/s.
	target, apply := ComputeShutdownTargetKBps(def, 400, 1.0)
	if !apply || target != 85 {
		t.Fatalf("default shutdown target=%d apply=%v, want 85/true", target, apply)
	}
	// Current speed already below 85 -> keep current speed (never raise on shutdown).
	target, apply = ComputeShutdownTargetKBps(def, 50, 1.0)
	if !apply || target != 50 {
		t.Fatalf("lower current shutdown target=%d, want 50", target)
	}
	// Clamped to floor when dayFactor is 0.4 (4 GB / 116640 = 34 KB/s -> 34; if floor=40 -> 40).
	cfg40 := ClonePolicyConfig(def)
	cfg40.FloorKBps = 40
	target, apply = ComputeShutdownTargetKBps(cfg40, 400, 0.4)
	if !apply || target != 40 {
		t.Fatalf("floor clamped shutdown target=%d, want 40", target)
	}
	// Daily disabled -> keep current limit (shouldApply=false).
	cfgNoDaily := ClonePolicyConfig(def)
	cfgNoDaily.Daily.Enabled = false
	_, apply = ComputeShutdownTargetKBps(cfgNoDaily, 400, 1.0)
	if apply {
		t.Fatal("daily disabled should not apply shutdown reduction")
	}
}
