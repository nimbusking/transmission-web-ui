package main

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"time"
)

const (
	policyOverheadMultiplier = 1.1

	bucketSeconds       int64 = 300        // 5 minutes
	hourWindowSeconds   int64 = 3600       // 1 hour
	hourHorizonSeconds  int64 = 900        // 15 minutes
	dayWindowSeconds    int64 = 86400      // 24 hours
	dayHorizonSeconds   int64 = 21600      // 6 hours
	monthWindowSeconds  int64 = 30 * 86400 // 30 days
	monthHorizonSeconds int64 = 3 * 86400  // 3 days

	minPeriodHorizonSeconds float64 = 900    // 15 minutes
	shutdownDivisorSeconds  float64 = 116640 // 32.4 hours = 1.1*24h + 6h

	minFloorKBps = 10
	maxFloorKBps = 1000

	recoveryWeek1Factor = 0.4
	recoveryWeek2Factor = 0.7
	recoveryWeekSeconds = 7 * 86400

	ledgerResetFactor = 0.5
	ledgerResetWindow = 24 * 3600

	maxBudgetBytes int64 = 1_000_000_000_000_000 // 1 PB sanity cap
)

// InstantRuleConfig defines the mandatory instant upload speed cap.
type InstantRuleConfig struct {
	Enabled bool `json:"enabled"`
	MaxKBps int  `json:"max_kbps"`
}

// PeriodSlot defines one time-of-day upload band in local time.
type PeriodSlot struct {
	StartHour     int `json:"start_hour"`
	EndHour       int `json:"end_hour"`
	MaxKBps       int `json:"max_kbps"`
	BudgetPercent int `json:"budget_percent"`
}

// PeriodsRuleConfig defines time-of-day speed and budget sharing rules.
type PeriodsRuleConfig struct {
	Enabled bool         `json:"enabled"`
	Slots   []PeriodSlot `json:"slots"`
}

// WindowBudgetRuleConfig defines a rolling-window byte budget rule.
type WindowBudgetRuleConfig struct {
	Enabled     bool  `json:"enabled"`
	BudgetBytes int64 `json:"budget_bytes"`
}

// SustainedRuleConfig defines short-term burst cooldown and 24h high-speed duration cap.
type SustainedRuleConfig struct {
	Enabled               bool `json:"enabled"`
	HighSpeedKBps         int  `json:"high_speed_kbps"`
	WindowMinutes         int  `json:"window_minutes"`
	TriggerMinutes        int  `json:"trigger_minutes"`
	CooldownMinutes       int  `json:"cooldown_minutes"`
	DailyHighSpeedMinutes int  `json:"daily_high_speed_minutes"`
}

// MultiDayRuleConfig defines consecutive high-usage halving.
type MultiDayRuleConfig struct {
	Enabled          bool    `json:"enabled"`
	ThresholdPercent int     `json:"threshold_percent"`
	ConsecutiveDays  int     `json:"consecutive_days"`
	Factor           float64 `json:"factor"`
}

// PeerLimitRuleConfig defines the global peer cap applied during policy takeover.
type PeerLimitRuleConfig struct {
	Enabled  bool `json:"enabled"`
	MaxPeers int  `json:"max_peers"`
}

// PolicyConfig holds all user-configurable upload policy parameters.
type PolicyConfig struct {
	FloorKBps int                    `json:"floor_kbps"`
	Instant   InstantRuleConfig      `json:"instant"`
	Periods   PeriodsRuleConfig      `json:"periods"`
	Hourly    WindowBudgetRuleConfig `json:"hourly"`
	Sustained SustainedRuleConfig    `json:"sustained"`
	Daily     WindowBudgetRuleConfig `json:"daily"`
	MultiDay  MultiDayRuleConfig     `json:"multi_day"`
	Monthly   WindowBudgetRuleConfig `json:"monthly"`
	PeerLimit PeerLimitRuleConfig    `json:"peer_limit"`
}

// DefaultPolicyConfig returns the conservative defaults from the proposal/design.
func DefaultPolicyConfig() PolicyConfig {
	return PolicyConfig{
		FloorKBps: 30,
		Instant: InstantRuleConfig{
			Enabled: true,
			MaxKBps: 500,
		},
		Periods: PeriodsRuleConfig{
			Enabled: true,
			Slots: []PeriodSlot{
				{StartHour: 0, EndHour: 7, MaxKBps: 500, BudgetPercent: 40},
				{StartHour: 7, EndHour: 18, MaxKBps: 400, BudgetPercent: 40},
				{StartHour: 18, EndHour: 24, MaxKBps: 150, BudgetPercent: 20},
			},
		},
		Hourly: WindowBudgetRuleConfig{
			Enabled:     true,
			BudgetBytes: 1_000_000_000, // 1 GB
		},
		Sustained: SustainedRuleConfig{
			Enabled:               true,
			HighSpeedKBps:         200,
			WindowMinutes:         75,
			TriggerMinutes:        60,
			CooldownMinutes:       30,
			DailyHighSpeedMinutes: 240,
		},
		Daily: WindowBudgetRuleConfig{
			Enabled:     true,
			BudgetBytes: 10_000_000_000, // 10 GB
		},
		MultiDay: MultiDayRuleConfig{
			Enabled:          true,
			ThresholdPercent: 75,
			ConsecutiveDays:  2,
			Factor:           0.5,
		},
		Monthly: WindowBudgetRuleConfig{
			Enabled:     true,
			BudgetBytes: 250_000_000_000, // 250 GB
		},
		PeerLimit: PeerLimitRuleConfig{
			Enabled:  true,
			MaxPeers: 200,
		},
	}
}

// ClonePolicyConfig returns a deep copy of cfg.
func ClonePolicyConfig(cfg PolicyConfig) PolicyConfig {
	cp := cfg
	if cfg.Periods.Slots != nil {
		cp.Periods.Slots = append([]PeriodSlot(nil), cfg.Periods.Slots...)
	}
	return cp
}

// PolicyConfigPatch represents partial updates to PolicyConfig.
type PolicyConfigPatch struct {
	FloorKBps *int                         `json:"floor_kbps,omitempty"`
	Instant   *InstantRuleConfigPatch      `json:"instant,omitempty"`
	Periods   *PeriodsRuleConfigPatch      `json:"periods,omitempty"`
	Hourly    *WindowBudgetRuleConfigPatch `json:"hourly,omitempty"`
	Sustained *SustainedRuleConfigPatch    `json:"sustained,omitempty"`
	Daily     *WindowBudgetRuleConfigPatch `json:"daily,omitempty"`
	MultiDay  *MultiDayRuleConfigPatch     `json:"multi_day,omitempty"`
	Monthly   *WindowBudgetRuleConfigPatch `json:"monthly,omitempty"`
	PeerLimit *PeerLimitRuleConfigPatch    `json:"peer_limit,omitempty"`
}

type InstantRuleConfigPatch struct {
	Enabled *bool `json:"enabled,omitempty"`
	MaxKBps *int  `json:"max_kbps,omitempty"`
}

type PeriodsRuleConfigPatch struct {
	Enabled *bool        `json:"enabled,omitempty"`
	Slots   []PeriodSlot `json:"slots,omitempty"`
}

type WindowBudgetRuleConfigPatch struct {
	Enabled     *bool  `json:"enabled,omitempty"`
	BudgetBytes *int64 `json:"budget_bytes,omitempty"`
}

type SustainedRuleConfigPatch struct {
	Enabled               *bool `json:"enabled,omitempty"`
	HighSpeedKBps         *int  `json:"high_speed_kbps,omitempty"`
	WindowMinutes         *int  `json:"window_minutes,omitempty"`
	TriggerMinutes        *int  `json:"trigger_minutes,omitempty"`
	CooldownMinutes       *int  `json:"cooldown_minutes,omitempty"`
	DailyHighSpeedMinutes *int  `json:"daily_high_speed_minutes,omitempty"`
}

type MultiDayRuleConfigPatch struct {
	Enabled          *bool    `json:"enabled,omitempty"`
	ThresholdPercent *int     `json:"threshold_percent,omitempty"`
	ConsecutiveDays  *int     `json:"consecutive_days,omitempty"`
	Factor           *float64 `json:"factor,omitempty"`
}

type PeerLimitRuleConfigPatch struct {
	Enabled  *bool `json:"enabled,omitempty"`
	MaxPeers *int  `json:"max_peers,omitempty"`
}

// ApplyPolicyConfigPatch merges non-nil fields from patch onto a copy of base.
func ApplyPolicyConfigPatch(base PolicyConfig, patch *PolicyConfigPatch) PolicyConfig {
	next := ClonePolicyConfig(base)
	if patch == nil {
		return next
	}
	if patch.FloorKBps != nil {
		next.FloorKBps = *patch.FloorKBps
	}
	if patch.Instant != nil {
		if patch.Instant.Enabled != nil {
			next.Instant.Enabled = *patch.Instant.Enabled
		}
		if patch.Instant.MaxKBps != nil {
			next.Instant.MaxKBps = *patch.Instant.MaxKBps
		}
	}
	if patch.Periods != nil {
		if patch.Periods.Enabled != nil {
			next.Periods.Enabled = *patch.Periods.Enabled
		}
		if patch.Periods.Slots != nil {
			next.Periods.Slots = append([]PeriodSlot(nil), patch.Periods.Slots...)
		}
	}
	if patch.Hourly != nil {
		if patch.Hourly.Enabled != nil {
			next.Hourly.Enabled = *patch.Hourly.Enabled
		}
		if patch.Hourly.BudgetBytes != nil {
			next.Hourly.BudgetBytes = *patch.Hourly.BudgetBytes
		}
	}
	if patch.Sustained != nil {
		if patch.Sustained.Enabled != nil {
			next.Sustained.Enabled = *patch.Sustained.Enabled
		}
		if patch.Sustained.HighSpeedKBps != nil {
			next.Sustained.HighSpeedKBps = *patch.Sustained.HighSpeedKBps
		}
		if patch.Sustained.WindowMinutes != nil {
			next.Sustained.WindowMinutes = *patch.Sustained.WindowMinutes
		}
		if patch.Sustained.TriggerMinutes != nil {
			next.Sustained.TriggerMinutes = *patch.Sustained.TriggerMinutes
		}
		if patch.Sustained.CooldownMinutes != nil {
			next.Sustained.CooldownMinutes = *patch.Sustained.CooldownMinutes
		}
		if patch.Sustained.DailyHighSpeedMinutes != nil {
			next.Sustained.DailyHighSpeedMinutes = *patch.Sustained.DailyHighSpeedMinutes
		}
	}
	if patch.Daily != nil {
		if patch.Daily.Enabled != nil {
			next.Daily.Enabled = *patch.Daily.Enabled
		}
		if patch.Daily.BudgetBytes != nil {
			next.Daily.BudgetBytes = *patch.Daily.BudgetBytes
		}
	}
	if patch.MultiDay != nil {
		if patch.MultiDay.Enabled != nil {
			next.MultiDay.Enabled = *patch.MultiDay.Enabled
		}
		if patch.MultiDay.ThresholdPercent != nil {
			next.MultiDay.ThresholdPercent = *patch.MultiDay.ThresholdPercent
		}
		if patch.MultiDay.ConsecutiveDays != nil {
			next.MultiDay.ConsecutiveDays = *patch.MultiDay.ConsecutiveDays
		}
		if patch.MultiDay.Factor != nil {
			next.MultiDay.Factor = *patch.MultiDay.Factor
		}
	}
	if patch.Monthly != nil {
		if patch.Monthly.Enabled != nil {
			next.Monthly.Enabled = *patch.Monthly.Enabled
		}
		if patch.Monthly.BudgetBytes != nil {
			next.Monthly.BudgetBytes = *patch.Monthly.BudgetBytes
		}
	}
	if patch.PeerLimit != nil {
		if patch.PeerLimit.Enabled != nil {
			next.PeerLimit.Enabled = *patch.PeerLimit.Enabled
		}
		if patch.PeerLimit.MaxPeers != nil {
			next.PeerLimit.MaxPeers = *patch.PeerLimit.MaxPeers
		}
	}
	return next
}

// ValidatePolicyConfig validates all enabled layers and cross-layer constraints.
// Disabled layers do not participate in validation; instant cannot be disabled.
func ValidatePolicyConfig(cfg PolicyConfig) error {
	if cfg.FloorKBps < minFloorKBps || cfg.FloorKBps > maxFloorKBps {
		return fmt.Errorf("floor_kbps (%d) must be between %d and %d", cfg.FloorKBps, minFloorKBps, maxFloorKBps)
	}
	if !cfg.Instant.Enabled {
		return errors.New("instant rule cannot be disabled")
	}
	if cfg.Instant.MaxKBps < minPolicySpeedLimitKBps || cfg.Instant.MaxKBps > maxPolicySpeedLimitKBps {
		return fmt.Errorf("instant.max_kbps (%d) must be between %d and %d", cfg.Instant.MaxKBps, minPolicySpeedLimitKBps, maxPolicySpeedLimitKBps)
	}
	if cfg.FloorKBps > cfg.Instant.MaxKBps {
		return fmt.Errorf("floor_kbps (%d) exceeds instant.max_kbps (%d)", cfg.FloorKBps, cfg.Instant.MaxKBps)
	}

	if cfg.Periods.Enabled {
		if len(cfg.Periods.Slots) == 0 {
			return errors.New("periods.slots must not be empty when periods rule is enabled")
		}
		slots := append([]PeriodSlot(nil), cfg.Periods.Slots...)
		for i, sl := range slots {
			if sl.StartHour < 0 || sl.StartHour > 23 || sl.EndHour < 1 || sl.EndHour > 24 || sl.StartHour >= sl.EndHour {
				return fmt.Errorf("periods.slots[%d] (%d-%d) must not cross midnight and must satisfy 0 <= start_hour < end_hour <= 24", i, sl.StartHour, sl.EndHour)
			}
			if sl.MaxKBps < minPolicySpeedLimitKBps || sl.MaxKBps > maxPolicySpeedLimitKBps {
				return fmt.Errorf("periods.slots[%d].max_kbps (%d) must be between %d and %d", i, sl.MaxKBps, minPolicySpeedLimitKBps, maxPolicySpeedLimitKBps)
			}
			if cfg.FloorKBps > sl.MaxKBps {
				return fmt.Errorf("floor_kbps (%d) exceeds periods.slots[%d].max_kbps (%d)", cfg.FloorKBps, i, sl.MaxKBps)
			}
			if sl.BudgetPercent < 0 || sl.BudgetPercent > 100 {
				return fmt.Errorf("periods.slots[%d].budget_percent (%d) must be between 0 and 100", i, sl.BudgetPercent)
			}
		}
		sort.Slice(slots, func(i, j int) bool {
			if slots[i].StartHour != slots[j].StartHour {
				return slots[i].StartHour < slots[j].StartHour
			}
			return slots[i].EndHour < slots[j].EndHour
		})
		if slots[0].StartHour != 0 {
			return fmt.Errorf("periods.slots must cover full day starting at 0 (starts at %d)", slots[0].StartHour)
		}
		sumPct := 0
		for i, sl := range slots {
			if i > 0 {
				if sl.StartHour < slots[i-1].EndHour {
					return fmt.Errorf("periods.slots overlap between %d-%d and %d-%d", slots[i-1].StartHour, slots[i-1].EndHour, sl.StartHour, sl.EndHour)
				}
				if sl.StartHour > slots[i-1].EndHour {
					return fmt.Errorf("periods.slots have a gap between %d and %d", slots[i-1].EndHour, sl.StartHour)
				}
			}
			sumPct += sl.BudgetPercent
		}
		if slots[len(slots)-1].EndHour != 24 {
			return fmt.Errorf("periods.slots must cover full day ending at 24 (ends at %d)", slots[len(slots)-1].EndHour)
		}
		if sumPct != 100 {
			return fmt.Errorf("periods.slots budget_percent must sum to 100 (got %d)", sumPct)
		}
	}

	if cfg.Hourly.Enabled {
		if cfg.Hourly.BudgetBytes <= 0 || cfg.Hourly.BudgetBytes > maxBudgetBytes {
			return fmt.Errorf("hourly.budget_bytes (%d) out of valid range", cfg.Hourly.BudgetBytes)
		}
		// Hourly budget does not multiply by 0.4:
		// budget >= F_bps * (1.1 * 3600 + 900) = F_kbps * 1000 * 4860
		minHourly := int64(cfg.FloorKBps) * 1000 * 4860
		if cfg.Hourly.BudgetBytes < minHourly {
			return fmt.Errorf("hourly.budget_bytes (%d) too low for floor_kbps (%d): requires at least %d bytes", cfg.Hourly.BudgetBytes, cfg.FloorKBps, minHourly)
		}
	}

	if cfg.Sustained.Enabled {
		if cfg.Sustained.HighSpeedKBps < minPolicySpeedLimitKBps || cfg.Sustained.HighSpeedKBps > maxPolicySpeedLimitKBps {
			return fmt.Errorf("sustained.high_speed_kbps (%d) must be between %d and %d", cfg.Sustained.HighSpeedKBps, minPolicySpeedLimitKBps, maxPolicySpeedLimitKBps)
		}
		if cfg.FloorKBps > cfg.Sustained.HighSpeedKBps {
			return fmt.Errorf("floor_kbps (%d) exceeds sustained.high_speed_kbps (%d)", cfg.FloorKBps, cfg.Sustained.HighSpeedKBps)
		}
		if cfg.Sustained.WindowMinutes < 5 || cfg.Sustained.WindowMinutes > 1440 || cfg.Sustained.WindowMinutes%5 != 0 {
			return fmt.Errorf("sustained.window_minutes (%d) must be a multiple of 5 between 5 and 1440", cfg.Sustained.WindowMinutes)
		}
		if cfg.Sustained.TriggerMinutes < 5 || cfg.Sustained.TriggerMinutes > cfg.Sustained.WindowMinutes || cfg.Sustained.TriggerMinutes%5 != 0 {
			return fmt.Errorf("sustained.trigger_minutes (%d) must be a multiple of 5 between 5 and window_minutes (%d)", cfg.Sustained.TriggerMinutes, cfg.Sustained.WindowMinutes)
		}
		if cfg.Sustained.CooldownMinutes < 5 || cfg.Sustained.CooldownMinutes > 1440 {
			return fmt.Errorf("sustained.cooldown_minutes (%d) must be between 5 and 1440", cfg.Sustained.CooldownMinutes)
		}
		if cfg.Sustained.DailyHighSpeedMinutes < 0 || cfg.Sustained.DailyHighSpeedMinutes > 1440 || cfg.Sustained.DailyHighSpeedMinutes%5 != 0 {
			return fmt.Errorf("sustained.daily_high_speed_minutes (%d) must be a multiple of 5 between 0 and 1440", cfg.Sustained.DailyHighSpeedMinutes)
		}
	}

	if cfg.Daily.Enabled {
		if cfg.Daily.BudgetBytes <= 0 || cfg.Daily.BudgetBytes > maxBudgetBytes {
			return fmt.Errorf("daily.budget_bytes (%d) out of valid range", cfg.Daily.BudgetBytes)
		}
		// 0.4 * budget >= F_bps * (1.1 * 86400 + 21600) = F_kbps * 1000 * 116640
		// Exact integer check: 4 * budget >= 10 * F_kbps * 1000 * 116640
		minDaily := int64(cfg.FloorKBps) * 1000 * 116640 * 10 / 4
		if cfg.Daily.BudgetBytes < minDaily {
			return fmt.Errorf("daily.budget_bytes (%d) too low for floor_kbps (%d): requires at least %d bytes", cfg.Daily.BudgetBytes, cfg.FloorKBps, minDaily)
		}
	}

	if cfg.MultiDay.Enabled {
		if cfg.MultiDay.ThresholdPercent < 1 || cfg.MultiDay.ThresholdPercent > 100 {
			return fmt.Errorf("multi_day.threshold_percent (%d) must be between 1 and 100", cfg.MultiDay.ThresholdPercent)
		}
		if cfg.MultiDay.ConsecutiveDays < 1 || cfg.MultiDay.ConsecutiveDays > 7 {
			return fmt.Errorf("multi_day.consecutive_days (%d) must be between 1 and 7", cfg.MultiDay.ConsecutiveDays)
		}
		if math.IsNaN(cfg.MultiDay.Factor) || math.IsInf(cfg.MultiDay.Factor, 0) || cfg.MultiDay.Factor < recoveryWeek1Factor || cfg.MultiDay.Factor >= 1.0 {
			return fmt.Errorf("multi_day.factor (%v) must be in [0.4, 1.0)", cfg.MultiDay.Factor)
		}
	}

	if cfg.Monthly.Enabled {
		if cfg.Monthly.BudgetBytes <= 0 || cfg.Monthly.BudgetBytes > maxBudgetBytes {
			return fmt.Errorf("monthly.budget_bytes (%d) out of valid range", cfg.Monthly.BudgetBytes)
		}
		// 0.4 * budget >= F_bps * (1.1 * 2592000 + 259200) = F_kbps * 1000 * 3110400
		minMonthly := int64(cfg.FloorKBps) * 1000 * 3110400 * 10 / 4
		if cfg.Monthly.BudgetBytes < minMonthly {
			return fmt.Errorf("monthly.budget_bytes (%d) too low for floor_kbps (%d): requires at least %d bytes", cfg.Monthly.BudgetBytes, cfg.FloorKBps, minMonthly)
		}
	}

	if cfg.PeerLimit.Enabled {
		if cfg.PeerLimit.MaxPeers < 1 || cfg.PeerLimit.MaxPeers > maxPolicyPeerLimitGlobal {
			return fmt.Errorf("peer_limit.max_peers (%d) must be between 1 and %d", cfg.PeerLimit.MaxPeers, maxPolicyPeerLimitGlobal)
		}
	}
	return nil
}

// NormalizePolicyConfig returns a copy of cfg with period slots sorted by start_hour.
func NormalizePolicyConfig(cfg PolicyConfig) PolicyConfig {
	out := ClonePolicyConfig(cfg)
	if len(out.Periods.Slots) > 1 {
		sort.Slice(out.Periods.Slots, func(i, j int) bool {
			return out.Periods.Slots[i].StartHour < out.Periods.Slots[j].StartHour
		})
	}
	return out
}

// RecoveryFactor computes the current recovery week and budget factor from
// elapsed logical seconds since throttled mode was disabled.
func RecoveryFactor(active bool, elapsedSec int64) (factor float64, week int, finished bool) {
	if !active {
		return 1.0, 0, true
	}
	if elapsedSec < 0 {
		elapsedSec = 0
	}
	if elapsedSec < recoveryWeekSeconds {
		return recoveryWeek1Factor, 1, false
	}
	if elapsedSec < 2*recoveryWeekSeconds {
		return recoveryWeek2Factor, 2, false
	}
	return 1.0, 0, true
}

// ComposeBudgetFactors combines multi-day halving, ledger-reset penalty, and
// recovery period factors by taking the minimum (never multiplying).
// Recovery factor also applies to the 30-day window.
func ComposeBudgetFactors(multiDayFactor, resetFactor, recoveryFactor float64) (dayFactor, monthFactor float64) {
	dayFactor = 1.0
	for _, f := range []float64{multiDayFactor, resetFactor, recoveryFactor} {
		if f > 0 && f < dayFactor {
			dayFactor = f
		}
	}
	monthFactor = 1.0
	if recoveryFactor > 0 && recoveryFactor < monthFactor {
		monthFactor = recoveryFactor
	}
	return dayFactor, monthFactor
}

// FindPeriodSlot locates the active local-time period slot and its start/end boundaries.
func FindPeriodSlot(cfg PolicyConfig, nowWall time.Time) (slot PeriodSlot, startWall, endWall time.Time, ok bool) {
	if !cfg.Periods.Enabled || len(cfg.Periods.Slots) == 0 {
		return PeriodSlot{}, time.Time{}, time.Time{}, false
	}
	h := nowWall.Hour()
	y, m, d := nowWall.Date()
	loc := nowWall.Location()
	for _, sl := range cfg.Periods.Slots {
		if h >= sl.StartHour && h < sl.EndHour {
			startWall = time.Date(y, m, d, sl.StartHour, 0, 0, 0, loc)
			if sl.EndHour == 24 {
				endWall = time.Date(y, m, d+1, 0, 0, 0, 0, loc)
			} else {
				endWall = time.Date(y, m, d, sl.EndHour, 0, 0, 0, loc)
			}
			return sl, startWall, endWall, true
		}
	}
	return PeriodSlot{}, time.Time{}, time.Time{}, false
}

// RuleEvalInput contains all pure inputs needed to evaluate all upload policy layers.
type RuleEvalInput struct {
	Config               PolicyConfig
	ThrottledMode        bool
	NowWall              time.Time
	NowLogical           int64
	PeriodRawBytes       int64
	HourlyRawBytes       int64
	DailyRawBytes        int64
	MonthlyRawBytes      int64
	SustainedHighSlots   int
	DailyHighSlots       int
	InCooldown           bool
	MultiDayFactor       float64 // 1.0 when inactive or daily/multi_day disabled or in recovery
	LedgerResetFactor    float64 // 0.5 during 24h post-reset, else 1.0
	RecoveryFactor       float64 // 0.4 week 1, 0.7 week 2, else 1.0
	OriginalPeerLimit    int
	HasOriginalPeerLimit bool
}

// RuleWindowEval summarizes computed metrics for one budget window.
type RuleWindowEval struct {
	RawBytes        int64 `json:"raw_bytes"`
	EstimatedBytes  int64 `json:"estimated_bytes"`
	BudgetBytes     int64 `json:"budget_bytes"`
	BaseBudgetBytes int64 `json:"base_budget_bytes"`
	AllowedKBps     int   `json:"allowed_kbps"`
	StartHour       int   `json:"start_hour,omitempty"`
	EndHour         int   `json:"end_hour,omitempty"`
}

// RuleEvalOutput is the deterministic result of evaluating all policy layers.
type RuleEvalOutput struct {
	TargetSpeedKBps   int
	TargetPeerLimit   int
	LimitingLayer     string
	AtFloor           bool
	TriggerCooldown   bool
	DayBudgetFactor   float64
	MonthBudgetFactor float64
	PeriodWindow      *RuleWindowEval
	HourlyWindow      *RuleWindowEval
	DailyWindow       *RuleWindowEval
	MonthlyWindow     *RuleWindowEval
}

func estimatedBytesInt64(raw int64) int64 {
	return int64(math.Round(float64(raw) * policyOverheadMultiplier))
}

func bpsToFlooredKBps(bps float64) int {
	if bps <= 0 {
		return 0
	}
	return int(math.Floor(bps / 1000.0))
}

// ComputeTargetPeerLimit enforces min(original, max_peers), preserving 0 when original is 0.
func ComputeTargetPeerLimit(cfg PeerLimitRuleConfig, original int) int {
	if original <= 0 {
		return 0
	}
	if !cfg.Enabled {
		return original
	}
	if original < cfg.MaxPeers {
		return original
	}
	return cfg.MaxPeers
}

// EvaluateRules is a pure function computing allowed upload speed and peer limit
// across all enabled layers. The returned TargetSpeedKBps is guaranteed >= FloorKBps >= 10.
func EvaluateRules(in RuleEvalInput) RuleEvalOutput {
	cfg := in.Config
	dayFactor, monthFactor := ComposeBudgetFactors(in.MultiDayFactor, in.LedgerResetFactor, in.RecoveryFactor)

	out := RuleEvalOutput{
		DayBudgetFactor:   dayFactor,
		MonthBudgetFactor: monthFactor,
	}
	if in.HasOriginalPeerLimit {
		out.TargetPeerLimit = ComputeTargetPeerLimit(cfg.PeerLimit, in.OriginalPeerLimit)
	} else if cfg.PeerLimit.Enabled {
		out.TargetPeerLimit = cfg.PeerLimit.MaxPeers
	}

	// Precompute window metrics for visibility even in throttled mode.
	var periodAllowedBps float64
	hasPeriod := false
	if slot, _, endWall, ok := FindPeriodSlot(cfg, in.NowWall); ok {
		hasPeriod = true
		capBps := float64(slot.MaxKBps) * 1000.0
		allowedBps := capBps
		var baseBudget, effBudget int64
		if cfg.Daily.Enabled {
			baseBudget = int64(math.Round(float64(cfg.Daily.BudgetBytes) * float64(slot.BudgetPercent) / 100.0))
			effBudget = int64(math.Round(float64(cfg.Daily.BudgetBytes) * dayFactor * float64(slot.BudgetPercent) / 100.0))
			remSec := endWall.Sub(in.NowWall).Seconds()
			if remSec < 0 {
				remSec = 0
			}
			horizon := math.Max(minPeriodHorizonSeconds, remSec/2.0)
			usedEst := float64(in.PeriodRawBytes) * policyOverheadMultiplier
			pacing := (float64(effBudget) - usedEst) / horizon
			if pacing < 0 {
				pacing = 0
			}
			if pacing < allowedBps {
				allowedBps = pacing
			}
		}
		periodAllowedBps = allowedBps
		out.PeriodWindow = &RuleWindowEval{
			RawBytes:        in.PeriodRawBytes,
			EstimatedBytes:  estimatedBytesInt64(in.PeriodRawBytes),
			BudgetBytes:     effBudget,
			BaseBudgetBytes: baseBudget,
			AllowedKBps:     bpsToFlooredKBps(allowedBps),
			StartHour:       slot.StartHour,
			EndHour:         slot.EndHour,
		}
	}

	var hourlyAllowedBps float64
	if cfg.Hourly.Enabled {
		usedEst := float64(in.HourlyRawBytes) * policyOverheadMultiplier
		hourlyAllowedBps = (float64(cfg.Hourly.BudgetBytes) - usedEst) / float64(hourHorizonSeconds)
		if hourlyAllowedBps < 0 {
			hourlyAllowedBps = 0
		}
		out.HourlyWindow = &RuleWindowEval{
			RawBytes:        in.HourlyRawBytes,
			EstimatedBytes:  estimatedBytesInt64(in.HourlyRawBytes),
			BudgetBytes:     cfg.Hourly.BudgetBytes,
			BaseBudgetBytes: cfg.Hourly.BudgetBytes,
			AllowedKBps:     bpsToFlooredKBps(hourlyAllowedBps),
		}
	}

	var dailyAllowedBps float64
	if cfg.Daily.Enabled {
		effDaily := float64(cfg.Daily.BudgetBytes) * dayFactor
		usedEst := float64(in.DailyRawBytes) * policyOverheadMultiplier
		dailyAllowedBps = (effDaily - usedEst) / float64(dayHorizonSeconds)
		if dailyAllowedBps < 0 {
			dailyAllowedBps = 0
		}
		out.DailyWindow = &RuleWindowEval{
			RawBytes:        in.DailyRawBytes,
			EstimatedBytes:  estimatedBytesInt64(in.DailyRawBytes),
			BudgetBytes:     int64(math.Round(effDaily)),
			BaseBudgetBytes: cfg.Daily.BudgetBytes,
			AllowedKBps:     bpsToFlooredKBps(dailyAllowedBps),
		}
	}

	var monthlyAllowedBps float64
	if cfg.Monthly.Enabled {
		effMonthly := float64(cfg.Monthly.BudgetBytes) * monthFactor
		usedEst := float64(in.MonthlyRawBytes) * policyOverheadMultiplier
		monthlyAllowedBps = (effMonthly - usedEst) / float64(monthHorizonSeconds)
		if monthlyAllowedBps < 0 {
			monthlyAllowedBps = 0
		}
		out.MonthlyWindow = &RuleWindowEval{
			RawBytes:        in.MonthlyRawBytes,
			EstimatedBytes:  estimatedBytesInt64(in.MonthlyRawBytes),
			BudgetBytes:     int64(math.Round(effMonthly)),
			BaseBudgetBytes: cfg.Monthly.BudgetBytes,
			AllowedKBps:     bpsToFlooredKBps(monthlyAllowedBps),
		}
	}

	floorKBps := cfg.FloorKBps
	if floorKBps < minFloorKBps {
		floorKBps = minFloorKBps
	}

	// Throttled line mode overrides all layers to floor speed.
	if in.ThrottledMode {
		out.TargetSpeedKBps = floorKBps
		out.LimitingLayer = "throttled_mode"
		out.AtFloor = true
		return out
	}

	// Start with mandatory instant cap.
	minBps := float64(cfg.Instant.MaxKBps) * 1000.0
	limiting := "instant"

	consider := func(layer string, bps float64) {
		if bps < minBps {
			minBps = bps
			limiting = layer
		}
	}

	if hasPeriod {
		consider("period", periodAllowedBps)
	}
	if cfg.Hourly.Enabled {
		consider("hourly", hourlyAllowedBps)
	}
	if cfg.Sustained.Enabled {
		triggerSlots := cfg.Sustained.TriggerMinutes / 5
		if in.InCooldown {
			consider("sustained_cooldown", float64(floorKBps)*1000.0)
		} else if triggerSlots > 0 && in.SustainedHighSlots >= triggerSlots {
			out.TriggerCooldown = true
			consider("sustained_cooldown", float64(floorKBps)*1000.0)
		}
		if cfg.Sustained.DailyHighSpeedMinutes > 0 {
			dailyHighLimitSlots := cfg.Sustained.DailyHighSpeedMinutes / 5
			if in.DailyHighSlots >= dailyHighLimitSlots {
				consider("sustained_daily", float64(cfg.Sustained.HighSpeedKBps)*1000.0)
			}
		}
	}
	if cfg.Daily.Enabled {
		consider("daily", dailyAllowedBps)
	}
	if cfg.Monthly.Enabled {
		consider("monthly", monthlyAllowedBps)
	}

	kbps := bpsToFlooredKBps(minBps)
	if kbps <= floorKBps {
		kbps = floorKBps
		out.AtFloor = true
	}
	if kbps < minPolicySpeedLimitKBps {
		kbps = minPolicySpeedLimitKBps
	}
	if kbps > maxPolicySpeedLimitKBps {
		kbps = maxPolicySpeedLimitKBps
	}
	out.TargetSpeedKBps = kbps
	out.LimitingLayer = limiting
	return out
}

// ComputeShutdownTargetKBps implements D4 graceful exit speed reduction:
// max(F, min(currentLimit, effectiveDailyBudget / 32.4h)).
// When daily rule is disabled, returns shouldApply=false (keep current speed).
func ComputeShutdownTargetKBps(cfg PolicyConfig, currentLimitKBps int, dayFactor float64) (targetKBps int, shouldApply bool) {
	if !cfg.Daily.Enabled {
		return currentLimitKBps, false
	}
	if dayFactor <= 0 || dayFactor > 1.0 {
		dayFactor = 1.0
	}
	effDaily := float64(cfg.Daily.BudgetBytes) * dayFactor
	longTermKBps := bpsToFlooredKBps(effDaily / shutdownDivisorSeconds)

	target := currentLimitKBps
	if target <= 0 || longTermKBps < target {
		target = longTermKBps
	}
	floorKBps := cfg.FloorKBps
	if floorKBps < minFloorKBps {
		floorKBps = minFloorKBps
	}
	if target < floorKBps {
		target = floorKBps
	}
	if target < minPolicySpeedLimitKBps {
		target = minPolicySpeedLimitKBps
	}
	if target > maxPolicySpeedLimitKBps {
		target = maxPolicySpeedLimitKBps
	}
	return target, true
}
