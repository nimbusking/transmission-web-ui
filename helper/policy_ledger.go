package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"time"
)

const (
	ledgerSchemaVersion       = 1
	ledgerRetainDays          = 31
	ledgerRetainBuckets       = ledgerRetainDays * 288 // 8928 5-minute buckets
	dailyRetainDays           = 400
	bucketRingSize            = 16384 // power of 2 > ledgerRetainBuckets
	bucketRingMask            = bucketRingSize - 1
	maxLedgerEvents           = 50
	maxContinuousSampleGapSec = 90
)

// LedgerBucket stores 5-minute raw upload bytes and how much of it came from
// downtime estimation.
type LedgerBucket struct {
	Index             int64 `json:"i"`
	RawBytes          int64 `json:"r"`
	EstimatedRawBytes int64 `json:"e,omitempty"`
}

// DailyUsageEntry stores one local calendar day's raw upload bytes and
// downtime-estimated raw bytes.
type DailyUsageEntry struct {
	Date              string `json:"date"`
	RawBytes          int64  `json:"raw_bytes"`
	EstimatedRawBytes int64  `json:"estimated_raw_bytes,omitempty"`
}

// LedgerEvent records notable events such as daemon restarts, ledger resets,
// or external modifications.
type LedgerEvent struct {
	At   string `json:"at"`
	Type string `json:"type"`
	Msg  string `json:"msg"`
}

// LedgerSnapshot is the single atomic JSON representation persisted to upload-ledger.json.
type LedgerSnapshot struct {
	Version int `json:"version"`

	HasBaseline          bool  `json:"has_baseline"`
	LastCumUploaded      int64 `json:"last_cum_uploaded"`
	LastCumSessionCount  int64 `json:"last_cum_session_count"`
	LastCurUploaded      int64 `json:"last_cur_uploaded"`
	LastCurSecondsActive int64 `json:"last_cur_seconds_active"`
	LastWallUnix         int64 `json:"last_wall_unix"`
	LastLogicalSec       int64 `json:"last_logical_sec"`

	Buckets     []LedgerBucket    `json:"buckets"`
	DailyTotals []DailyUsageEntry `json:"daily_totals"`

	MultiDayEvalDate   string  `json:"multi_day_eval_date,omitempty"`
	MultiDayHalved     bool    `json:"multi_day_halved,omitempty"`
	MultiDayHalvedDate string  `json:"multi_day_halved_date,omitempty"`
	MultiDayFactor     float64 `json:"multi_day_factor,omitempty"`

	CooldownUntilLogical  int64 `json:"cooldown_until_logical,omitempty"`
	SustainedResetLogical int64 `json:"sustained_reset_logical,omitempty"`

	LedgerReset             bool  `json:"ledger_reset,omitempty"`
	LedgerResetAtUnix       int64 `json:"ledger_reset_at_unix,omitempty"`
	LedgerResetUntilLogical int64 `json:"ledger_reset_until_logical,omitempty"`

	RecoveryActive       bool  `json:"recovery_active,omitempty"`
	RecoveryStartLogical int64 `json:"recovery_start_logical,omitempty"`
	RecoveryStartUnix    int64 `json:"recovery_start_unix,omitempty"`

	Events []LedgerEvent `json:"events,omitempty"`
}

type slidingSumCache struct {
	valid  bool
	firstB int64
	lastB  int64
	total  int64
}

type highSpeedCountCache struct {
	valid     bool
	threshold int64
	firstB    int64
	lastB     int64
	count     int
}

// UsageLedger manages 5-minute upload buckets, 400-day daily totals, session
// restart detection, downtime estimation, cooldowns, multi-day halving, and
// recovery state within a single atomic snapshot.
type UsageLedger struct {
	hasBaseline          bool
	lastCumUploaded      int64
	lastCumSessionCount  int64
	lastCurUploaded      int64
	lastCurSecondsActive int64
	lastWallUnix         int64
	lastLogicalSec       int64

	// Runtime monotonic anchor (not persisted; re-anchored on process start).
	inMemorySynced bool
	lastMono       time.Duration
	monoCarry      time.Duration

	ring            [bucketRingSize]LedgerBucket
	minRetainedB    int64
	maxWrittenB     int64
	hasBuckets      bool
	dailyTotals     map[string]*DailyUsageEntry
	dailySumCache   slidingSumCache
	monthlySumCache slidingSumCache
	periodSumCache  slidingSumCache
	dailyHighCache  highSpeedCountCache

	multiDayEvalDate   string
	multiDayHalved     bool
	multiDayHalvedDate string
	multiDayFactor     float64

	cooldownUntilLogical  int64
	sustainedResetLogical int64

	ledgerReset             bool
	ledgerResetAtUnix       int64
	ledgerResetUntilLogical int64

	recoveryActive       bool
	recoveryStartLogical int64
	recoveryStartUnix    int64

	events []LedgerEvent
	dirty  bool

	// testDeltaTransform is an optional test-only hook applied to the computed
	// upload delta in RecordSample (e.g. to inject ledger undercounting faults).
	testDeltaTransform func(int64) int64
}

func newUsageLedger() *UsageLedger {
	return &UsageLedger{
		dailyTotals: map[string]*DailyUsageEntry{},
	}
}

func floorDiv(a, b int64) int64 {
	q := a / b
	r := a % b
	if r < 0 {
		q--
	}
	return q
}

func startOfLocalDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// LoadOrInitLedger loads upload-ledger.json. If missing, returns an empty ledger.
// If corrupt, renames the file to upload-ledger.json.corrupt-<unix> and returns
// a fresh ledger with ledger_reset active for 24 hours (0.5x daily budget).
func LoadOrInitLedger(path string, nowWall time.Time) (ledger *UsageLedger, wasReset bool, corruptBackup string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return newUsageLedger(), false, ""
		}
		// Unreadable file: treat as corrupt and reset cleanly without blocking startup.
		return resetCorruptLedger(path, nowWall, fmt.Sprintf("unreadable ledger: %v", err))
	}
	var snap LedgerSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return resetCorruptLedger(path, nowWall, fmt.Sprintf("corrupt json: %v", err))
	}
	l, err := ledgerFromSnapshot(snap)
	if err != nil {
		return resetCorruptLedger(path, nowWall, fmt.Sprintf("invalid snapshot: %v", err))
	}
	return l, false, ""
}

func resetCorruptLedger(path string, nowWall time.Time, reason string) (*UsageLedger, bool, string) {
	backup := fmt.Sprintf("%s.corrupt-%d", path, nowWall.Unix())
	if err := os.Rename(path, backup); err != nil {
		backup = ""
	}
	l := newUsageLedger()
	nowUnix := nowWall.Unix()
	l.lastWallUnix = nowUnix
	l.lastLogicalSec = nowUnix
	l.ledgerReset = true
	l.ledgerResetAtUnix = nowUnix
	l.ledgerResetUntilLogical = nowUnix + ledgerResetWindow
	l.addEvent(nowWall, "ledger_reset", reason)
	l.dirty = true
	return l, true, backup
}

func ledgerFromSnapshot(snap LedgerSnapshot) (*UsageLedger, error) {
	if snap.Version != ledgerSchemaVersion {
		return nil, fmt.Errorf("unsupported ledger version %d", snap.Version)
	}
	if snap.LastCumUploaded < 0 || snap.LastCurUploaded < 0 || snap.LastCumSessionCount < 0 || snap.LastCurSecondsActive < 0 {
		return nil, errors.New("negative baseline counters in ledger")
	}
	l := newUsageLedger()
	l.hasBaseline = snap.HasBaseline
	l.lastCumUploaded = snap.LastCumUploaded
	l.lastCumSessionCount = snap.LastCumSessionCount
	l.lastCurUploaded = snap.LastCurUploaded
	l.lastCurSecondsActive = snap.LastCurSecondsActive
	l.lastWallUnix = snap.LastWallUnix
	l.lastLogicalSec = snap.LastLogicalSec
	l.multiDayEvalDate = snap.MultiDayEvalDate
	l.multiDayHalved = snap.MultiDayHalved
	l.multiDayHalvedDate = snap.MultiDayHalvedDate
	l.multiDayFactor = snap.MultiDayFactor
	l.cooldownUntilLogical = snap.CooldownUntilLogical
	l.sustainedResetLogical = snap.SustainedResetLogical
	l.ledgerReset = snap.LedgerReset
	l.ledgerResetAtUnix = snap.LedgerResetAtUnix
	l.ledgerResetUntilLogical = snap.LedgerResetUntilLogical
	l.recoveryActive = snap.RecoveryActive
	l.recoveryStartLogical = snap.RecoveryStartLogical
	l.recoveryStartUnix = snap.RecoveryStartUnix
	l.events = append([]LedgerEvent(nil), snap.Events...)

	if l.hasBaseline {
		curB := floorDiv(l.lastLogicalSec, bucketSeconds)
		l.minRetainedB = curB - ledgerRetainBuckets
	}
	for _, b := range snap.Buckets {
		if b.RawBytes < 0 || b.EstimatedRawBytes < 0 || b.EstimatedRawBytes > b.RawBytes {
			return nil, fmt.Errorf("invalid bucket %+v", b)
		}
		if b.RawBytes == 0 {
			continue
		}
		if l.hasBaseline && b.Index < l.minRetainedB {
			continue
		}
		l.ring[b.Index&bucketRingMask] = b
		if !l.hasBuckets || b.Index > l.maxWrittenB {
			l.maxWrittenB = b.Index
			l.hasBuckets = true
		}
		if !l.hasBaseline && (!l.hasBuckets || b.Index < l.minRetainedB) {
			l.minRetainedB = b.Index
		}
	}
	for _, d := range snap.DailyTotals {
		if d.Date == "" || d.RawBytes < 0 || d.EstimatedRawBytes < 0 || d.EstimatedRawBytes > d.RawBytes {
			return nil, fmt.Errorf("invalid daily entry %+v", d)
		}
		if _, err := time.Parse("2006-01-02", d.Date); err != nil {
			return nil, fmt.Errorf("invalid daily date %q: %w", d.Date, err)
		}
		cp := d
		l.dailyTotals[d.Date] = &cp
	}
	return l, nil
}

// Snapshot creates a serializable copy of the ledger state.
func (l *UsageLedger) Snapshot() LedgerSnapshot {
	var buckets []LedgerBucket
	if l.hasBuckets {
		startB := l.minRetainedB
		if l.maxWrittenB-startB > bucketRingSize-1 {
			startB = l.maxWrittenB - (bucketRingSize - 1)
		}
		for b := startB; b <= l.maxWrittenB; b++ {
			slot := l.ring[b&bucketRingMask]
			if slot.Index == b && slot.RawBytes > 0 {
				buckets = append(buckets, slot)
			}
		}
	}
	daily := make([]DailyUsageEntry, 0, len(l.dailyTotals))
	for _, e := range l.dailyTotals {
		if e.RawBytes > 0 {
			daily = append(daily, *e)
		}
	}
	sort.Slice(daily, func(i, j int) bool {
		return daily[i].Date < daily[j].Date
	})
	return LedgerSnapshot{
		Version:                 ledgerSchemaVersion,
		HasBaseline:             l.hasBaseline,
		LastCumUploaded:         l.lastCumUploaded,
		LastCumSessionCount:     l.lastCumSessionCount,
		LastCurUploaded:         l.lastCurUploaded,
		LastCurSecondsActive:    l.lastCurSecondsActive,
		LastWallUnix:            l.lastWallUnix,
		LastLogicalSec:          l.lastLogicalSec,
		Buckets:                 buckets,
		DailyTotals:             daily,
		MultiDayEvalDate:        l.multiDayEvalDate,
		MultiDayHalved:          l.multiDayHalved,
		MultiDayHalvedDate:      l.multiDayHalvedDate,
		MultiDayFactor:          l.multiDayFactor,
		CooldownUntilLogical:    l.cooldownUntilLogical,
		SustainedResetLogical:   l.sustainedResetLogical,
		LedgerReset:             l.ledgerReset,
		LedgerResetAtUnix:       l.ledgerResetAtUnix,
		LedgerResetUntilLogical: l.ledgerResetUntilLogical,
		RecoveryActive:          l.recoveryActive,
		RecoveryStartLogical:    l.recoveryStartLogical,
		RecoveryStartUnix:       l.recoveryStartUnix,
		Events:                  append([]LedgerEvent(nil), l.events...),
	}
}

// SaveAtomic persists the ledger snapshot atomically to path with mode 0600.
func (l *UsageLedger) SaveAtomic(path string) error {
	if err := writeJSONAtomic(path, l.Snapshot(), 0o600); err != nil {
		return err
	}
	l.dirty = false
	return nil
}

func (l *UsageLedger) addEvent(at time.Time, typ, msg string) {
	l.events = append(l.events, LedgerEvent{
		At:   at.UTC().Format(time.RFC3339),
		Type: typ,
		Msg:  msg,
	})
	if len(l.events) > maxLedgerEvents {
		l.events = append([]LedgerEvent(nil), l.events[len(l.events)-maxLedgerEvents:]...)
	}
	l.dirty = true
}

func (l *UsageLedger) invalidateCaches() {
	l.dailySumCache.valid = false
	l.monthlySumCache.valid = false
	l.periodSumCache.valid = false
	l.dailyHighCache.valid = false
}

func (l *UsageLedger) bucketRaw(idx int64) int64 {
	if !l.hasBuckets || idx < l.minRetainedB || idx > l.maxWrittenB {
		return 0
	}
	slot := l.ring[idx&bucketRingMask]
	if slot.Index != idx {
		return 0
	}
	return slot.RawBytes
}

func (l *UsageLedger) addToBucket(idx, rawDelta int64, estimated bool) {
	if rawDelta <= 0 {
		return
	}
	slot := &l.ring[idx&bucketRingMask]
	if slot.Index != idx {
		*slot = LedgerBucket{Index: idx}
	}
	oldRaw := slot.RawBytes
	slot.RawBytes += rawDelta
	if estimated {
		slot.EstimatedRawBytes += rawDelta
	}
	if !l.hasBuckets || idx > l.maxWrittenB {
		l.maxWrittenB = idx
		l.hasBuckets = true
	}

	// Update incremental sliding window caches in O(1).
	if l.dailySumCache.valid && idx >= l.dailySumCache.firstB && idx <= l.dailySumCache.lastB {
		l.dailySumCache.total += rawDelta
	}
	if l.monthlySumCache.valid && idx >= l.monthlySumCache.firstB && idx <= l.monthlySumCache.lastB {
		l.monthlySumCache.total += rawDelta
	}
	if l.periodSumCache.valid && idx >= l.periodSumCache.firstB && idx <= l.periodSumCache.lastB {
		l.periodSumCache.total += rawDelta
	}
	if l.dailyHighCache.valid && idx >= l.dailyHighCache.firstB && idx <= l.dailyHighCache.lastB {
		wasHigh := oldRaw > l.dailyHighCache.threshold
		isHigh := slot.RawBytes > l.dailyHighCache.threshold
		if !wasHigh && isHigh {
			l.dailyHighCache.count++
		}
	}
}

func (l *UsageLedger) pruneBuckets(nowLogical int64) {
	curB := floorDiv(nowLogical, bucketSeconds)
	newMin := curB - ledgerRetainBuckets
	if newMin > l.minRetainedB {
		l.minRetainedB = newMin
	}
}

func (l *UsageLedger) pruneDaily(nowWall time.Time) {
	cutoff := startOfLocalDay(nowWall).AddDate(0, 0, -dailyRetainDays).Format("2006-01-02")
	for k := range l.dailyTotals {
		if k < cutoff {
			delete(l.dailyTotals, k)
		}
	}
}

// SampleResult describes what happened on a single RecordSample call.
type SampleResult struct {
	DeltaBytes     int64
	DtSeconds      int64
	SessionChanged bool
	DowntimeEst    bool
	Continuous     bool
	Significant    bool
}

// RecordSample ingests a session-stats observation using monotonic time while
// running and wall-clock delta across restarts.
func (l *UsageLedger) RecordSample(stats SessionStats, nowWall time.Time, nowMono time.Duration) SampleResult {
	// First sample ever: establish baseline from zero without guessing past usage.
	if !l.hasBaseline {
		l.hasBaseline = true
		l.lastCumUploaded = stats.CumulativeUploadedBytes
		l.lastCumSessionCount = stats.CumulativeSessionCount
		l.lastCurUploaded = stats.CurrentUploadedBytes
		l.lastCurSecondsActive = stats.CurrentSecondsActive
		// If ledger was just reset (corrupt file), advance logical timeline only forward
		// so the 24h penalty window cannot be shortened by a clock rollback.
		if nowWall.Unix() > l.lastLogicalSec {
			l.lastLogicalSec = nowWall.Unix()
		}
		if nowWall.Unix() > l.lastWallUnix {
			l.lastWallUnix = nowWall.Unix()
		}
		l.inMemorySynced = true
		l.lastMono = nowMono
		l.monoCarry = 0
		l.pruneBuckets(l.lastLogicalSec)
		l.dirty = true
		return SampleResult{Continuous: false, Significant: true}
	}

	var dtSec int64
	var isDowntime bool
	var continuous bool
	oldLogical := l.lastLogicalSec
	oldWallUnix := l.lastWallUnix

	if !l.inMemorySynced {
		// First sample after helper process restart: compute gap from wall clock.
		dtWall := nowWall.Unix() - l.lastWallUnix
		if dtWall <= 0 {
			// Wall clock rolled back while stopped: treat interval as zero so no quota is released.
			dtSec = 0
		} else {
			dtSec = dtWall
		}
		isDowntime = true
		continuous = false
		l.inMemorySynced = true
		l.lastMono = nowMono
		l.monoCarry = 0
	} else {
		// Same process: advance strictly by monotonic clock.
		elapsed := nowMono - l.lastMono
		if elapsed < 0 {
			elapsed = 0
		}
		total := elapsed + l.monoCarry
		dtSec = int64(total / time.Second)
		l.monoCarry = total % time.Second
		l.lastMono = nowMono
		if dtSec > maxContinuousSampleGapSec {
			isDowntime = true
			continuous = false
		} else {
			continuous = dtSec > 0
		}
	}

	// Detect daemon restart (D3):
	// current uploadedBytes decreased, current secondsActive decreased, or sessionCount changed.
	sessionChanged := stats.CurrentUploadedBytes < l.lastCurUploaded ||
		stats.CurrentSecondsActive < l.lastCurSecondsActive ||
		stats.CumulativeSessionCount != l.lastCumSessionCount

	var delta int64
	if !sessionChanged {
		delta = stats.CurrentUploadedBytes - l.lastCurUploaded
		if delta < 0 {
			delta = 0
		}
	} else {
		cumDiff := stats.CumulativeUploadedBytes - l.lastCumUploaded
		cur := stats.CurrentUploadedBytes
		delta = cumDiff
		if cur > delta {
			delta = cur
		}
		if delta < 0 {
			delta = 0
		}
		continuous = false
		l.addEvent(nowWall, "daemon_restart", fmt.Sprintf("session change detected (sessionCount %d->%d, delta=%d)", l.lastCumSessionCount, stats.CumulativeSessionCount, delta))
	}

	if l.testDeltaTransform != nil {
		delta = l.testDeltaTransform(delta)
		if delta < 0 {
			delta = 0
		}
	}

	newLogical := oldLogical + dtSec
	l.lastLogicalSec = newLogical
	if nowWall.Unix() > l.lastWallUnix {
		l.lastWallUnix = nowWall.Unix()
	}
	l.lastCumUploaded = stats.CumulativeUploadedBytes
	l.lastCumSessionCount = stats.CumulativeSessionCount
	l.lastCurUploaded = stats.CurrentUploadedBytes
	l.lastCurSecondsActive = stats.CurrentSecondsActive

	l.pruneBuckets(newLogical)
	if delta > 0 {
		l.distributeBuckets(oldLogical, newLogical, delta, isDowntime)
		l.distributeDaily(time.Unix(oldWallUnix, 0).In(nowWall.Location()), nowWall, delta, isDowntime)
		l.dirty = true
	}
	l.pruneDaily(nowWall)

	// Expire cooldown if logical time passed cooldownUntilLogical.
	significant := sessionChanged || isDowntime
	if l.cooldownUntilLogical > 0 && newLogical >= l.cooldownUntilLogical {
		l.sustainedResetLogical = l.cooldownUntilLogical
		l.cooldownUntilLogical = 0
		l.dirty = true
		significant = true
	}
	// Expire ledger reset penalty after 24h.
	if l.ledgerReset && l.ledgerResetUntilLogical > 0 && newLogical >= l.ledgerResetUntilLogical {
		l.ledgerReset = false
		l.dirty = true
		significant = true
	}

	return SampleResult{
		DeltaBytes:     delta,
		DtSeconds:      dtSec,
		SessionChanged: sessionChanged,
		DowntimeEst:    isDowntime && delta > 0,
		Continuous:     continuous,
		Significant:    significant,
	}
}

func (l *UsageLedger) distributeBuckets(t0, t1, delta int64, estimated bool) {
	if delta <= 0 {
		return
	}
	dt := t1 - t0
	if dt <= 0 {
		l.addToBucket(floorDiv(t1, bucketSeconds), delta, estimated)
		return
	}
	firstB := floorDiv(t0, bucketSeconds)
	lastB := floorDiv(t1-1, bucketSeconds)
	startB := firstB
	if startB < l.minRetainedB {
		startB = l.minRetainedB
	}
	if startB > lastB {
		return
	}
	// If spanning more than a few buckets (e.g. long downtime), invalidate caches once.
	if lastB-startB > 32 {
		l.invalidateCaches()
	}
	fDelta := float64(delta)
	fDt := float64(dt)
	for b := startB; b <= lastB; b++ {
		bStart := b * bucketSeconds
		if bStart < t0 {
			bStart = t0
		}
		bEnd := (b + 1) * bucketSeconds
		if bEnd > t1 {
			bEnd = t1
		}
		if bEnd <= bStart {
			continue
		}
		prevCum := int64(math.Round(fDelta * float64(bStart-t0) / fDt))
		nextCum := int64(math.Round(fDelta * float64(bEnd-t0) / fDt))
		share := nextCum - prevCum
		if share > 0 {
			l.addToBucket(b, share, estimated)
		}
	}
}

func (l *UsageLedger) distributeDaily(w0, w1 time.Time, delta int64, estimated bool) {
	if delta <= 0 {
		return
	}
	addDay := func(dayKey string, share int64) {
		if share <= 0 {
			return
		}
		e, ok := l.dailyTotals[dayKey]
		if !ok {
			e = &DailyUsageEntry{Date: dayKey}
			l.dailyTotals[dayKey] = e
		}
		e.RawBytes += share
		if estimated {
			e.EstimatedRawBytes += share
		}
	}

	if !w1.After(w0) {
		addDay(w1.Format("2006-01-02"), delta)
		return
	}
	totalSec := w1.Sub(w0).Seconds()
	if totalSec <= 0 {
		addDay(w1.Format("2006-01-02"), delta)
		return
	}

	loc := w1.Location()
	w0Loc := w0.In(loc)
	cutoffDay := startOfLocalDay(w1).AddDate(0, 0, -dailyRetainDays)
	curDay := startOfLocalDay(w0Loc)
	if curDay.Before(cutoffDay) {
		curDay = cutoffDay
	}
	endDay := startOfLocalDay(w1)

	fDelta := float64(delta)
	for !curDay.After(endDay) {
		nextDay := curDay.AddDate(0, 0, 1)
		segStart := curDay
		if segStart.Before(w0Loc) {
			segStart = w0Loc
		}
		segEnd := nextDay
		if segEnd.After(w1) {
			segEnd = w1
		}
		if segEnd.After(segStart) {
			prevCum := int64(math.Round(fDelta * segStart.Sub(w0Loc).Seconds() / totalSec))
			nextCum := int64(math.Round(fDelta * segEnd.Sub(w0Loc).Seconds() / totalSec))
			addDay(curDay.Format("2006-01-02"), nextCum-prevCum)
		}
		curDay = nextDay
	}
}

// LogicalNow returns the current logical ledger time in seconds.
func (l *UsageLedger) LogicalNow(nowWall time.Time) int64 {
	if l.lastLogicalSec != 0 {
		return l.lastLogicalSec
	}
	return nowWall.Unix()
}

func (l *UsageLedger) queryCachedRange(cache *slidingSumCache, firstB, lastB int64) int64 {
	if lastB < firstB || !l.hasBuckets {
		return 0
	}
	if firstB < l.minRetainedB {
		firstB = l.minRetainedB
	}
	if lastB < firstB {
		return 0
	}
	if !cache.valid || firstB < cache.firstB || lastB < cache.lastB || (firstB-cache.firstB)+(lastB-cache.lastB) > 64 {
		var sum int64
		for b := firstB; b <= lastB; b++ {
			sum += l.bucketRaw(b)
		}
		*cache = slidingSumCache{valid: true, firstB: firstB, lastB: lastB, total: sum}
		return sum
	}
	for cache.firstB < firstB {
		cache.total -= l.bucketRaw(cache.firstB)
		cache.firstB++
	}
	for cache.lastB < lastB {
		cache.lastB++
		cache.total += l.bucketRaw(cache.lastB)
	}
	return cache.total
}

// WindowRawBytes sums all 5-minute buckets intersecting [nowLogical - windowSec, nowLogical],
// including the current incomplete bucket (conservative upper estimate).
func (l *UsageLedger) WindowRawBytes(nowLogical, windowSec int64) int64 {
	if !l.hasBuckets {
		return 0
	}
	winStart := nowLogical - windowSec
	firstB := floorDiv(winStart, bucketSeconds)
	lastB := floorDiv(nowLogical, bucketSeconds)
	switch windowSec {
	case dayWindowSeconds:
		return l.queryCachedRange(&l.dailySumCache, firstB, lastB)
	case monthWindowSeconds:
		return l.queryCachedRange(&l.monthlySumCache, firstB, lastB)
	default:
		if firstB < l.minRetainedB {
			firstB = l.minRetainedB
		}
		var sum int64
		for b := firstB; b <= lastB; b++ {
			sum += l.bucketRaw(b)
		}
		return sum
	}
}

// PeriodRawBytes sums all 5-minute buckets intersecting the current period slot
// [startWall, nowWall] mapped onto logical time.
func (l *UsageLedger) PeriodRawBytes(nowLogical int64, nowWall, periodStartWall time.Time) int64 {
	if !l.hasBuckets {
		return 0
	}
	elapsed := int64(nowWall.Sub(periodStartWall).Seconds())
	if elapsed < 0 {
		elapsed = 0
	}
	firstB := floorDiv(nowLogical-elapsed, bucketSeconds)
	lastB := floorDiv(nowLogical, bucketSeconds)
	return l.queryCachedRange(&l.periodSumCache, firstB, lastB)
}

// SustainedHighSpeedCounts returns the count of complete 5-minute buckets with
// raw average speed strictly greater than highSpeedKBps in:
// 1. the last burstWindowSlots complete buckets after sustainedResetLogical, and
// 2. the last 288 complete buckets (24 hours, NOT reset by cooldown).
func (l *UsageLedger) SustainedHighSpeedCounts(nowLogical int64, highSpeedKBps, burstWindowSlots int) (burstCount, dailyCount int) {
	if !l.hasBuckets || highSpeedKBps <= 0 {
		return 0, 0
	}
	thresholdBytes := int64(highSpeedKBps) * 1000 * bucketSeconds
	lastCompleteB := floorDiv(nowLogical, bucketSeconds) - 1

	// Burst window (typically 15 slots): scan directly.
	if burstWindowSlots > 0 {
		firstBurstB := lastCompleteB - int64(burstWindowSlots) + 1
		if firstBurstB < l.minRetainedB {
			firstBurstB = l.minRetainedB
		}
		for b := firstBurstB; b <= lastCompleteB; b++ {
			slotEnd := (b + 1) * bucketSeconds
			if slotEnd <= l.sustainedResetLogical {
				continue
			}
			if l.bucketRaw(b) > thresholdBytes {
				burstCount++
			}
		}
	}

	// Daily high-speed count (last 288 complete slots): O(1) sliding cache.
	firstDailyB := lastCompleteB - 287
	if firstDailyB < l.minRetainedB {
		firstDailyB = l.minRetainedB
	}
	if lastCompleteB < firstDailyB {
		return burstCount, 0
	}
	c := &l.dailyHighCache
	if !c.valid || c.threshold != thresholdBytes || firstDailyB < c.firstB || lastCompleteB < c.lastB || (firstDailyB-c.firstB)+(lastCompleteB-c.lastB) > 64 {
		cnt := 0
		for b := firstDailyB; b <= lastCompleteB; b++ {
			if l.bucketRaw(b) > thresholdBytes {
				cnt++
			}
		}
		*c = highSpeedCountCache{
			valid:     true,
			threshold: thresholdBytes,
			firstB:    firstDailyB,
			lastB:     lastCompleteB,
			count:     cnt,
		}
		return burstCount, cnt
	}
	for c.firstB < firstDailyB {
		if l.bucketRaw(c.firstB) > thresholdBytes {
			c.count--
		}
		c.firstB++
	}
	for c.lastB < lastCompleteB {
		c.lastB++
		if l.bucketRaw(c.lastB) > thresholdBytes {
			c.count++
		}
	}
	return burstCount, c.count
}

// InCooldown reports whether sustained cooldown is active at nowLogical.
func (l *UsageLedger) InCooldown(nowLogical int64) bool {
	return l.cooldownUntilLogical > 0 && nowLogical < l.cooldownUntilLogical
}

// StartCooldown activates sustained cooldown for cooldownMinutes from nowLogical.
func (l *UsageLedger) StartCooldown(nowLogical int64, cooldownMinutes int) {
	l.cooldownUntilLogical = nowLogical + int64(cooldownMinutes)*60
	l.dirty = true
}

// LedgerResetFactor returns 0.5 during the 24h window after a corrupt ledger reset.
func (l *UsageLedger) LedgerResetFactor(nowLogical int64) (float64, bool) {
	if l.ledgerReset && l.ledgerResetUntilLogical > 0 && nowLogical < l.ledgerResetUntilLogical {
		return ledgerResetFactor, true
	}
	return 1.0, false
}

// StartRecovery starts the 2-week progressive recovery period from nowLogical.
func (l *UsageLedger) StartRecovery(nowLogical int64, nowWall time.Time) {
	l.recoveryActive = true
	l.recoveryStartLogical = nowLogical
	l.recoveryStartUnix = nowWall.Unix()
	l.dirty = true
}

// ClearRecovery ends or skips any active recovery period.
func (l *UsageLedger) ClearRecovery() {
	if l.recoveryActive {
		l.recoveryActive = false
		l.recoveryStartLogical = 0
		l.recoveryStartUnix = 0
		l.dirty = true
	}
}

// CurrentRecovery evaluates recovery progress at nowLogical and clears it if completed.
func (l *UsageLedger) CurrentRecovery(nowLogical int64) (active bool, week int, factor float64, finishedNow bool) {
	if !l.recoveryActive {
		return false, 0, 1.0, false
	}
	elapsed := nowLogical - l.recoveryStartLogical
	f, w, done := RecoveryFactor(true, elapsed)
	if done {
		l.recoveryActive = false
		l.recoveryStartLogical = 0
		l.recoveryStartUnix = 0
		l.dirty = true
		return false, 0, 1.0, true
	}
	return true, w, f, false
}

// EvaluateMultiDay evaluates the multi-day halving rule once per local calendar
// day and persists the result. Disabled when daily or multi_day is off, or in recovery.
func (l *UsageLedger) EvaluateMultiDay(cfg PolicyConfig, nowWall time.Time, inRecovery bool) (factor float64, halved bool, changed bool) {
	today := nowWall.Format("2006-01-02")
	if l.multiDayEvalDate != today {
		l.multiDayEvalDate = today
		l.multiDayHalved = false
		l.multiDayFactor = 1.0
		l.dirty = true
		changed = true

		if cfg.Daily.Enabled && cfg.MultiDay.Enabled && !inRecovery {
			dayStart := startOfLocalDay(nowWall)
			yesterday := dayStart.AddDate(0, 0, -1).Format("2006-01-02")
			if l.multiDayHalvedDate != yesterday {
				threshEst := float64(cfg.Daily.BudgetBytes) * float64(cfg.MultiDay.ThresholdPercent) / 100.0
				metAll := true
				for k := 1; k <= cfg.MultiDay.ConsecutiveDays; k++ {
					dayKey := dayStart.AddDate(0, 0, -k).Format("2006-01-02")
					var raw int64
					if e := l.dailyTotals[dayKey]; e != nil {
						raw = e.RawBytes
					}
					if float64(raw)*policyOverheadMultiplier < threshEst {
						metAll = false
						break
					}
				}
				if metAll {
					l.multiDayHalved = true
					l.multiDayHalvedDate = today
					l.multiDayFactor = cfg.MultiDay.Factor
				}
			}
		}
	}
	if !cfg.Daily.Enabled || !cfg.MultiDay.Enabled || inRecovery || !l.multiDayHalved {
		return 1.0, false, changed
	}
	return l.multiDayFactor, true, changed
}

// History returns daily usage entries within the last `days` local calendar days
// sorted chronologically ascending.
func (l *UsageLedger) History(nowWall time.Time, days int) []DailyUsageEntry {
	if days < 1 {
		days = 1
	}
	if days > dailyRetainDays {
		days = dailyRetainDays
	}
	cutoff := startOfLocalDay(nowWall).AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	out := make([]DailyUsageEntry, 0, len(l.dailyTotals))
	for _, e := range l.dailyTotals {
		if e.Date >= cutoff && e.RawBytes > 0 {
			out = append(out, *e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Date < out[j].Date
	})
	return out
}
