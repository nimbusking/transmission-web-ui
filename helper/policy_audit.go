package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	auditSchemaVersion       = 1
	auditFileName            = "upload-audit.jsonl"
	auditIntervalDuration    = 5 * time.Minute
	auditIntervalSeconds     = 300
	auditMaxAnomaliesPerItem = 20
	auditMaxGaps             = 20
	auditMinHours            = 1
	auditMaxHours            = 720
	auditDefaultHours        = 48
	auditMaxContinuousGapSec = 90
	defaultErrorReminderInt  = time.Hour
	defaultHourlySummaryInt  = time.Hour
)

var (
	urlTokenRe       = regexp.MustCompile(`(?i)\b(?:https?|wss?|ftp|udp)://[^\s"'<>)\],;]+`)
	basicAuthTokenRe = regexp.MustCompile(`(?i)\b(Basic|Bearer)\s+[A-Za-z0-9+/=._-]+`)
	userInfoHostRe   = regexp.MustCompile(`\b[^\s:@/"']+:[^\s:@/"']+@[^\s"'<>)\],;]+`)
)

// sanitizeLogText strips URLs, credential patterns, and control characters from
// error or detail messages before writing to normal logs or audit records.
func sanitizeLogText(s string) string {
	if s == "" {
		return ""
	}
	s = urlTokenRe.ReplaceAllString(s, "[url]")
	s = basicAuthTokenRe.ReplaceAllString(s, "$1 [redacted]")
	s = userInfoHostRe.ReplaceAllString(s, "[redacted]")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

// sanitizeError converts err to a privacy-safe single-line string without URLs or credentials.
func sanitizeError(err error) string {
	if err == nil {
		return ""
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		inner := sanitizeError(ue.Err)
		if ue.Op != "" {
			if inner != "" {
				return sanitizeLogText(ue.Op + ": " + inner)
			}
			return sanitizeLogText(ue.Op + " failed")
		}
		if inner != "" {
			return inner
		}
		return "request failed"
	}
	return sanitizeLogText(err.Error())
}

func sanitizeWithRPCURL(s, rpcURL string) string {
	if rpcURL != "" && strings.Contains(s, rpcURL) {
		s = strings.ReplaceAll(s, rpcURL, "[rpc]")
	}
	return sanitizeLogText(s)
}

type dedupErrorState struct {
	firstMono   time.Duration
	lastLogMono time.Duration
	count       int
	lastDetail  string
}

// policyErrorDeduper deduplicates persistent tick errors so they are logged on
// start, once per hour while ongoing, and once upon recovery.
// Owned exclusively by the PolicyController worker goroutine.
type policyErrorDeduper struct {
	reminderInterval time.Duration
	active           map[string]*dedupErrorState
}

func newPolicyErrorDeduper() *policyErrorDeduper {
	return &policyErrorDeduper{
		reminderInterval: defaultErrorReminderInt,
		active:           map[string]*dedupErrorState{},
	}
}

func (d *policyErrorDeduper) Report(key string, mono time.Duration, detail string) (shouldLog bool, isReminder bool, count int) {
	st, ok := d.active[key]
	if !ok {
		d.active[key] = &dedupErrorState{
			firstMono:   mono,
			lastLogMono: mono,
			count:       1,
			lastDetail:  detail,
		}
		return true, false, 1
	}
	st.count++
	st.lastDetail = detail
	interval := d.reminderInterval
	if interval <= 0 {
		interval = defaultErrorReminderInt
	}
	if mono-st.lastLogMono >= interval {
		st.lastLogMono = mono
		return true, true, st.count
	}
	return false, false, st.count
}

func (d *policyErrorDeduper) Resolve(key string, mono time.Duration) (wasActive bool, elapsed time.Duration, count int) {
	st, ok := d.active[key]
	if !ok {
		return false, 0, 0
	}
	delete(d.active, key)
	elapsed = mono - st.firstMono
	if elapsed < 0 {
		elapsed = 0
	}
	return true, elapsed, st.count
}

func (d *policyErrorDeduper) ClearAll() {
	clear(d.active)
}

// AuditIntervalRecord is a 5-minute (or shutdown-flushed partial) audit summary
// derived from session-stats deltas and daemon readback values.
type AuditIntervalRecord struct {
	V                    int              `json:"v"`
	Type                 string           `json:"type"`
	TS                   string           `json:"ts"`
	Start                string           `json:"start"`
	End                  string           `json:"end"`
	DurationSec          int64            `json:"duration_sec"`
	CoveredSec           int64            `json:"covered_sec"`
	RawBytes             int64            `json:"raw_bytes"`
	Estimated            bool             `json:"estimated"`
	EstimatedRawBytes    int64            `json:"estimated_raw_bytes,omitempty"`
	AllowedBytes         int64            `json:"allowed_bytes"`
	AllowedGapBytes      int64            `json:"allowed_gap_bytes,omitempty"`
	GapOverspeedExempt   bool             `json:"gap_overspeed_exempt,omitempty"`
	EffectiveMinKBps     int              `json:"effective_min_kbps"`
	EffectiveMaxKBps     int              `json:"effective_max_kbps"`
	TargetMinKBps        int              `json:"target_min_kbps"`
	TargetMaxKBps        int              `json:"target_max_kbps"`
	UnlimitedSec         int64            `json:"unlimited_sec"`
	OverrideSec          int64            `json:"override_sec"`
	UnreachableSec       int64            `json:"unreachable_sec"`
	LayerSec             map[string]int64 `json:"layer_sec"`
	HourlyBudgetBytes    int64            `json:"hourly_budget_bytes"`
	DailyBudgetBytes     int64            `json:"daily_budget_bytes"`
	MonthlyBudgetBytes   int64            `json:"monthly_budget_bytes"`
	FloorKBps            int              `json:"floor_kbps"`
	Writes               int              `json:"writes"`
	WriteFailures        int              `json:"write_failures"`
	UnrestrictedTorrents int              `json:"unrestricted_torrents"`
	ThrottledMode        bool             `json:"throttled_mode,omitempty"`
	Partial              bool             `json:"partial,omitempty"`
}

// AuditEventRecord records lifecycle, configuration, state, and failure events.
type AuditEventRecord struct {
	V      int            `json:"v"`
	Type   string         `json:"type"`
	TS     string         `json:"ts"`
	Event  string         `json:"event"`
	From   string         `json:"from,omitempty"`
	To     string         `json:"to,omitempty"`
	Detail string         `json:"detail,omitempty"`
	Before any            `json:"before,omitempty"`
	After  any            `json:"after,omitempty"`
	Fields map[string]any `json:"fields,omitempty"`
}

// auditLogWriter appends JSONL records to upload-audit.jsonl with independent
// size-based rotation (5 MiB, 5 backups, 0600 permissions) and lazy opening.
type auditLogWriter struct {
	mu          sync.Mutex
	path        string
	maxBytes    int64
	maxBackups  int
	perm        os.FileMode
	rf          *rotatingFile
	writeLineFn func([]byte) error
}

func newAuditLogWriter(path string) *auditLogWriter {
	return &auditLogWriter{
		path:       path,
		maxBytes:   defaultAuditMaxBytes,
		maxBackups: defaultAuditMaxBackups,
		perm:       0o600,
	}
}

// ensureAuditTrailingNewline checks an existing non-empty audit JSONL file and
// appends '\n' if its last byte is not a newline so a crash-truncated half-line
// cannot corrupt the next appended record.
func ensureAuditTrailingNewline(path string, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, perm)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() <= 0 {
		return nil
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], info.Size()-1); err != nil {
		return err
	}
	if last[0] == '\n' {
		return nil
	}
	_, err = f.Write([]byte{'\n'})
	return err
}

func (w *auditLogWriter) WriteRecord(rec any) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')

	w.mu.Lock()
	defer w.mu.Unlock()

	if w.writeLineFn != nil {
		return w.writeLineFn(raw)
	}
	if w.rf == nil {
		if err := ensureAuditTrailingNewline(w.path, w.perm); err != nil {
			return err
		}
		rf, err := newRotatingFileWithOptions(w.path, w.maxBytes, w.maxBackups, w.perm)
		if err != nil {
			return err
		}
		w.rf = rf
	}
	_, err = w.rf.Write(raw)
	if err != nil {
		// Close broken handle so future calls can retry cleanly.
		_ = w.rf.Close()
		w.rf = nil
		return err
	}
	return nil
}

// OpenFilesSnapshot acquires the writer mutex only long enough to open
// read-only handles for all existing rotated audit files (.maxBackups .. .1,
// current) atomically with respect to rotation, then releases the mutex before
// returning. No file contents are read while holding w.mu.
func (w *auditLogWriter) OpenFilesSnapshot() ([]*os.File, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return openAuditFileHandles(w.path, w.maxBackups)
}

func (w *auditLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.rf == nil {
		return nil
	}
	err := w.rf.Close()
	w.rf = nil
	return err
}

// auditSegmentAnchor holds the daemon readback and rule context observed at
// the start of the current sample segment.
type auditSegmentAnchor struct {
	valid              bool
	mono               time.Duration
	wall               time.Time
	monoCarry          time.Duration
	session            PolicySessionState
	targetKBps         int
	layer              string
	hourlyBudgetBytes  int64
	dailyBudgetBytes   int64
	monthlyBudgetBytes int64
	floorKBps          int
	throttledMode      bool
	unreachable        bool
}

// auditStatsBaseline stores raw SessionStats counters owned exclusively by the
// audit subsystem so audit upload accounting is independent of UsageLedger.
type auditStatsBaseline struct {
	valid            bool
	fromPersisted    bool
	cumUploadedBytes int64
	cumSessionCount  int64
	curUploadedBytes int64
	curSecondsActive int64
	wallUnix         int64
	mono             time.Duration
	monoCarry        time.Duration
}

// auditStatsObservation is the result of independently diffing SessionStats.
type auditStatsObservation struct {
	deltaBytes     int64
	sessionChanged bool
	dtSec          int64
	estimated      bool
	fromRestart    bool
	prevWallUnix   int64
}

// computeAuditStatsDelta independently computes raw upload bytes and daemon
// restart detection directly from consecutive SessionStats observations,
// without using UsageLedger's calculation.
func computeAuditStatsDelta(prev auditStatsBaseline, cur SessionStats) (deltaBytes int64, sessionChanged bool) {
	if !prev.valid {
		return 0, false
	}
	sessionChanged = cur.CurrentUploadedBytes < prev.curUploadedBytes ||
		cur.CurrentSecondsActive < prev.curSecondsActive ||
		cur.CumulativeSessionCount != prev.cumSessionCount
	if !sessionChanged {
		deltaBytes = cur.CurrentUploadedBytes - prev.curUploadedBytes
		if deltaBytes < 0 {
			deltaBytes = 0
		}
		return deltaBytes, false
	}
	cumDiff := cur.CumulativeUploadedBytes - prev.cumUploadedBytes
	deltaBytes = cumDiff
	if cur.CurrentUploadedBytes > deltaBytes {
		deltaBytes = cur.CurrentUploadedBytes
	}
	if deltaBytes < 0 {
		deltaBytes = 0
	}
	return deltaBytes, true
}

// auditSessionPolicyLimit returns the effective normal policy speed limit in KB/s
// and ok=true when the session is neither overridden by alt-speed nor unlimited.
func auditSessionPolicyLimit(sess PolicySessionState) (int, bool) {
	if sess.AltSpeedEnabled {
		return 0, false
	}
	if !sess.SpeedLimitUpEnabled || sess.SpeedLimitUp <= 0 {
		return 0, false
	}
	return sess.SpeedLimitUp, true
}

// auditIntervalAccumulator aggregates per-tick observations into 5-minute
// interval records without adding extra RPC calls.
type auditIntervalAccumulator struct {
	anchor auditSegmentAnchor

	// Independent SessionStats baseline and cross-interval unsettled gap state
	// (preserved across resetBuffer; cleared only by resetAll).
	statsBase        auditStatsBaseline
	pendingGapSec    int64
	hasGapPreSession bool
	gapPreSession    PolicySessionState

	active               bool
	startWall            time.Time
	endWall              time.Time
	durationSec          int64
	coveredSec           int64
	rawBytes             int64
	estimated            bool
	estimatedRawBytes    int64
	allowedBytes         int64
	allowedGapBytes      int64
	gapOverspeedExempt   bool
	hasEffective         bool
	effectiveMinKBps     int
	effectiveMaxKBps     int
	hasTarget            bool
	targetMinKBps        int
	targetMaxKBps        int
	unlimitedSec         int64
	overrideSec          int64
	unreachableSec       int64
	layerSec             map[string]int64
	hourlyBudgetBytes    int64
	dailyBudgetBytes     int64
	monthlyBudgetBytes   int64
	floorKBps            int
	writes               int
	writeFailures        int
	unrestrictedTorrents int
	throttledMode        bool
}

func (a *auditIntervalAccumulator) resetBuffer() {
	a.active = false
	a.startWall = time.Time{}
	a.endWall = time.Time{}
	a.durationSec = 0
	a.coveredSec = 0
	a.rawBytes = 0
	a.estimated = false
	a.estimatedRawBytes = 0
	a.allowedBytes = 0
	a.allowedGapBytes = 0
	a.gapOverspeedExempt = false
	a.hasEffective = false
	a.effectiveMinKBps = 0
	a.effectiveMaxKBps = 0
	a.hasTarget = false
	a.targetMinKBps = 0
	a.targetMaxKBps = 0
	a.unlimitedSec = 0
	a.overrideSec = 0
	a.unreachableSec = 0
	a.layerSec = nil
	a.hourlyBudgetBytes = 0
	a.dailyBudgetBytes = 0
	a.monthlyBudgetBytes = 0
	a.floorKBps = 0
	a.writes = 0
	a.writeFailures = 0
	a.unrestrictedTorrents = 0
	a.throttledMode = false
}

func (a *auditIntervalAccumulator) resetAll() {
	a.anchor = auditSegmentAnchor{}
	a.statsBase = auditStatsBaseline{}
	a.pendingGapSec = 0
	a.hasGapPreSession = false
	a.gapPreSession = PolicySessionState{}
	a.resetBuffer()
}

// seedPersistedStatsBaseline loads raw baseline counters persisted on disk so
// audit can independently compute upload during helper downtime after restart.
func (a *auditIntervalAccumulator) seedPersistedStatsBaseline(cumUp, cumSessions, curUp, curActive, wallUnix int64) {
	a.statsBase = auditStatsBaseline{
		valid:            true,
		fromPersisted:    true,
		cumUploadedBytes: cumUp,
		cumSessionCount:  cumSessions,
		curUploadedBytes: curUp,
		curSecondsActive: curActive,
		wallUnix:         wallUnix,
	}
}

func (a *auditIntervalAccumulator) setStatsBaseline(stats SessionStats, nowWall time.Time, nowMono time.Duration) {
	a.statsBase = auditStatsBaseline{
		valid:            true,
		fromPersisted:    false,
		cumUploadedBytes: stats.CumulativeUploadedBytes,
		cumSessionCount:  stats.CumulativeSessionCount,
		curUploadedBytes: stats.CurrentUploadedBytes,
		curSecondsActive: stats.CurrentSecondsActive,
		wallUnix:         nowWall.Unix(),
		mono:             nowMono,
		monoCarry:        0,
	}
}

// observeStats independently computes upload delta, daemon restart detection,
// and estimation status directly from raw SessionStats and audit's own clock.
func (a *auditIntervalAccumulator) observeStats(stats SessionStats, nowWall time.Time, nowMono time.Duration) auditStatsObservation {
	if !a.statsBase.valid {
		a.setStatsBaseline(stats, nowWall, nowMono)
		return auditStatsObservation{}
	}

	delta, sessionChanged := computeAuditStatsDelta(a.statsBase, stats)

	if a.statsBase.fromPersisted {
		prevWallUnix := a.statsBase.wallUnix
		dtSec := nowWall.Unix() - prevWallUnix
		if dtSec < 0 {
			dtSec = 0
		}
		a.setStatsBaseline(stats, nowWall, nowMono)
		return auditStatsObservation{
			deltaBytes:     delta,
			sessionChanged: sessionChanged,
			dtSec:          dtSec,
			estimated:      delta > 0,
			fromRestart:    true,
			prevWallUnix:   prevWallUnix,
		}
	}

	elapsed := nowMono - a.statsBase.mono
	if elapsed < 0 {
		elapsed = 0
	}
	total := elapsed + a.statsBase.monoCarry
	dtSec := int64(total / time.Second)
	a.statsBase.monoCarry = total % time.Second
	a.statsBase.mono = nowMono
	a.statsBase.wallUnix = nowWall.Unix()
	a.statsBase.cumUploadedBytes = stats.CumulativeUploadedBytes
	a.statsBase.cumSessionCount = stats.CumulativeSessionCount
	a.statsBase.curUploadedBytes = stats.CurrentUploadedBytes
	a.statsBase.curSecondsActive = stats.CurrentSecondsActive

	return auditStatsObservation{
		deltaBytes:     delta,
		sessionChanged: sessionChanged,
		dtSec:          dtSec,
		estimated:      dtSec > auditMaxContinuousGapSec && delta > 0,
	}
}

func (a *auditIntervalAccumulator) settlePendingGap(preWriteSess PolicySessionState) {
	if a.pendingGapSec <= 0 {
		a.hasGapPreSession = false
		a.gapPreSession = PolicySessionState{}
		return
	}
	preKBps, preOK := 0, false
	if a.hasGapPreSession {
		preKBps, preOK = auditSessionPolicyLimit(a.gapPreSession)
	}
	postKBps, postOK := auditSessionPolicyLimit(preWriteSess)
	if !preOK || !postOK {
		a.gapOverspeedExempt = true
	} else {
		maxKBps := preKBps
		if postKBps > maxKBps {
			maxKBps = postKBps
		}
		a.allowedGapBytes += a.pendingGapSec * int64(maxKBps) * 1000
	}
	a.pendingGapSec = 0
	a.hasGapPreSession = false
	a.gapPreSession = PolicySessionState{}
}

func (a *auditIntervalAccumulator) setAnchor(
	nowWall time.Time,
	nowMono time.Duration,
	sess PolicySessionState,
	eval RuleEvalOutput,
	cfg PolicyConfig,
	throttled bool,
	unreachable bool,
) {
	if unreachable && (!a.anchor.valid || !a.anchor.unreachable) && !a.hasGapPreSession {
		a.gapPreSession = sess
		a.hasGapPreSession = true
	}
	hourlyB, dailyB, monthlyB := effectiveBudgetsFromEval(eval, cfg)
	a.anchor.valid = true
	a.anchor.mono = nowMono
	a.anchor.wall = nowWall
	a.anchor.session = sess
	a.anchor.targetKBps = eval.TargetSpeedKBps
	a.anchor.layer = eval.LimitingLayer
	a.anchor.hourlyBudgetBytes = hourlyB
	a.anchor.dailyBudgetBytes = dailyB
	a.anchor.monthlyBudgetBytes = monthlyB
	a.anchor.floorKBps = cfg.FloorKBps
	a.anchor.throttledMode = throttled
	a.anchor.unreachable = unreachable
}

func effectiveBudgetsFromEval(eval RuleEvalOutput, cfg PolicyConfig) (hourlyB, dailyB, monthlyB int64) {
	if cfg.Hourly.Enabled {
		if eval.HourlyWindow != nil {
			hourlyB = eval.HourlyWindow.BudgetBytes
		} else {
			hourlyB = cfg.Hourly.BudgetBytes
		}
	}
	if cfg.Daily.Enabled {
		if eval.DailyWindow != nil {
			dailyB = eval.DailyWindow.BudgetBytes
		} else {
			dailyB = cfg.Daily.BudgetBytes
		}
	}
	if cfg.Monthly.Enabled {
		if eval.MonthlyWindow != nil {
			monthlyB = eval.MonthlyWindow.BudgetBytes
		} else {
			monthlyB = cfg.Monthly.BudgetBytes
		}
	}
	return hourlyB, dailyB, monthlyB
}

func (a *auditIntervalAccumulator) consumeMonoDelta(nowMono time.Duration) int64 {
	if !a.anchor.valid {
		return 0
	}
	elapsed := nowMono - a.anchor.mono
	if elapsed < 0 {
		elapsed = 0
	}
	total := elapsed + a.anchor.monoCarry
	dtSec := int64(total / time.Second)
	a.anchor.monoCarry = total % time.Second
	a.anchor.mono = nowMono
	return dtSec
}

func (a *auditIntervalAccumulator) ensureStarted(segStart, segEnd time.Time) {
	if !a.active {
		a.active = true
		a.startWall = segStart
		a.endWall = segEnd
		a.layerSec = map[string]int64{}
	} else {
		if segEnd.After(a.endWall) {
			a.endWall = segEnd
		}
	}
}

func (a *auditIntervalAccumulator) noteEffectiveSpeed(kbps int) {
	if !a.hasEffective {
		a.hasEffective = true
		a.effectiveMinKBps = kbps
		a.effectiveMaxKBps = kbps
		return
	}
	if kbps < a.effectiveMinKBps {
		a.effectiveMinKBps = kbps
	}
	if kbps > a.effectiveMaxKBps {
		a.effectiveMaxKBps = kbps
	}
}

func (a *auditIntervalAccumulator) noteTargetSpeed(kbps int) {
	if kbps <= 0 {
		return
	}
	if !a.hasTarget {
		a.hasTarget = true
		a.targetMinKBps = kbps
		a.targetMaxKBps = kbps
		return
	}
	if kbps < a.targetMinKBps {
		a.targetMinKBps = kbps
	}
	if kbps > a.targetMaxKBps {
		a.targetMaxKBps = kbps
	}
}

func (a *auditIntervalAccumulator) noteBudgets(hourlyB, dailyB, monthlyB int64, floorKBps int, throttled bool) {
	if hourlyB > a.hourlyBudgetBytes {
		a.hourlyBudgetBytes = hourlyB
	}
	if dailyB > a.dailyBudgetBytes {
		a.dailyBudgetBytes = dailyB
	}
	if monthlyB > a.monthlyBudgetBytes {
		a.monthlyBudgetBytes = monthlyB
	}
	if floorKBps > a.floorKBps {
		a.floorKBps = floorKBps
	}
	if throttled {
		a.throttledMode = true
	}
}

func (a *auditIntervalAccumulator) noteWrite(nowWall time.Time, failed bool) {
	if !a.active {
		a.ensureStarted(nowWall, nowWall)
	}
	a.writes++
	if failed {
		a.writeFailures++
	}
}

func (a *auditIntervalAccumulator) maybeFlush() *AuditIntervalRecord {
	if !a.active || a.durationSec < auditIntervalSeconds {
		return nil
	}
	rec := a.buildRecord(false)
	a.resetBuffer()
	return &rec
}

func (a *auditIntervalAccumulator) noteUnrestricted(cnt int) {
	if cnt > a.unrestrictedTorrents {
		a.unrestrictedTorrents = cnt
	}
}

// recordUnreachableSegment attributes elapsed monotonic time to unreachable_sec
// and accumulates unsettled gap seconds across intervals until recovery.
func (a *auditIntervalAccumulator) recordUnreachableSegment(
	nowWall time.Time,
	nowMono time.Duration,
	cfg PolicyConfig,
	throttled bool,
) *AuditIntervalRecord {
	if !a.anchor.valid {
		a.anchor.valid = true
		a.anchor.mono = nowMono
		a.anchor.wall = nowWall
		a.anchor.unreachable = true
		a.anchor.floorKBps = cfg.FloorKBps
		a.anchor.throttledMode = throttled
		a.hasGapPreSession = false
		return nil
	}

	if !a.anchor.unreachable {
		a.gapPreSession = a.anchor.session
		a.hasGapPreSession = true
	}

	segStart := a.anchor.wall
	dtSec := a.consumeMonoDelta(nowMono)
	a.anchor.wall = nowWall
	a.anchor.unreachable = true

	if dtSec <= 0 {
		return nil
	}
	segEnd := nowWall
	if !segEnd.After(segStart) && dtSec > 0 {
		segEnd = segStart.Add(time.Duration(dtSec) * time.Second)
	}
	a.ensureStarted(segStart, segEnd)
	a.durationSec += dtSec
	a.unreachableSec += dtSec
	a.pendingGapSec += dtSec
	a.noteBudgets(a.anchor.hourlyBudgetBytes, a.anchor.dailyBudgetBytes, a.anchor.monthlyBudgetBytes, a.anchor.floorKBps, a.anchor.throttledMode)
	return a.maybeFlush()
}

// recordDowntimeAfterRestart emits a standalone estimated interval covering
// upload observed during helper downtime before establishing a fresh anchor.
func (a *auditIntervalAccumulator) recordDowntimeAfterRestart(
	oldWallUnix int64,
	nowWall time.Time,
	deltaBytes int64,
	eval RuleEvalOutput,
	cfg PolicyConfig,
	throttled bool,
) *AuditIntervalRecord {
	if deltaBytes <= 0 {
		return nil
	}
	startWall := nowWall
	if oldWallUnix > 0 {
		candidate := time.Unix(oldWallUnix, 0).In(nowWall.Location())
		if candidate.Before(nowWall) {
			startWall = candidate
		}
	}
	dur := int64(nowWall.Sub(startWall).Seconds())
	if dur < 0 {
		dur = 0
	}
	hourlyB, dailyB, monthlyB := effectiveBudgetsFromEval(eval, cfg)
	return &AuditIntervalRecord{
		V:                  auditSchemaVersion,
		Type:               "interval",
		TS:                 nowWall.UTC().Format(time.RFC3339),
		Start:              startWall.UTC().Format(time.RFC3339),
		End:                nowWall.UTC().Format(time.RFC3339),
		DurationSec:        dur,
		CoveredSec:         0,
		RawBytes:           deltaBytes,
		Estimated:          true,
		EstimatedRawBytes:  deltaBytes,
		AllowedBytes:       0,
		LayerSec:           map[string]int64{},
		HourlyBudgetBytes:  hourlyB,
		DailyBudgetBytes:   dailyB,
		MonthlyBudgetBytes: monthlyB,
		FloorKBps:          cfg.FloorKBps,
		ThrottledMode:      throttled,
		Partial:            true,
	}
}

// recordSampleSegment attributes the interval [anchor, now] using the daemon
// readback state captured at the START of the segment (never using the newly
// computed policy target) and audit's own SessionStats delta. Caller must
// invoke maybeFlush() after recording any write attempts for this tick.
func (a *auditIntervalAccumulator) recordSampleSegment(
	nowWall time.Time,
	nowMono time.Duration,
	obs auditStatsObservation,
	preWriteSess PolicySessionState,
	unrestricted int,
) {
	if !a.anchor.valid {
		return
	}
	segStart := a.anchor.wall
	dtSec := a.consumeMonoDelta(nowMono)
	a.anchor.wall = nowWall

	if dtSec <= 0 && obs.deltaBytes <= 0 && a.pendingGapSec <= 0 {
		return
	}
	segEnd := nowWall
	if !segEnd.After(segStart) && dtSec > 0 {
		segEnd = segStart.Add(time.Duration(dtSec) * time.Second)
	}
	a.ensureStarted(segStart, segEnd)
	a.durationSec += dtSec
	a.rawBytes += obs.deltaBytes
	if obs.estimated {
		a.estimated = true
		a.estimatedRawBytes += obs.deltaBytes
	}
	a.noteBudgets(a.anchor.hourlyBudgetBytes, a.anchor.dailyBudgetBytes, a.anchor.monthlyBudgetBytes, a.anchor.floorKBps, a.anchor.throttledMode)
	a.noteTargetSpeed(a.anchor.targetKBps)
	a.noteUnrestricted(unrestricted)

	if a.anchor.unreachable {
		a.unreachableSec += dtSec
		a.pendingGapSec += dtSec
		a.settlePendingGap(preWriteSess)
		if dtSec > 0 && !preWriteSess.AltSpeedEnabled && (!preWriteSess.SpeedLimitUpEnabled || preWriteSess.SpeedLimitUp <= 0) {
			// Daemon recovered with upload limit disabled/unset (e.g. crash restart
			// reverting to persisted settings). Conservatively attribute only the
			// final unreachable-to-recovery segment to unlimited_sec.
			a.unlimitedSec += dtSec
			a.noteEffectiveSpeed(0)
		}
	} else if dtSec > 0 {
		if a.pendingGapSec > 0 {
			a.settlePendingGap(preWriteSess)
		}
		a.coveredSec += dtSec
		if a.anchor.layer != "" {
			if a.layerSec == nil {
				a.layerSec = map[string]int64{}
			}
			a.layerSec[a.anchor.layer] += dtSec
		}

		startSess := a.anchor.session
		switch {
		case startSess.AltSpeedEnabled:
			a.overrideSec += dtSec
			effKBps := startSess.AltSpeedUp
			if effKBps < 0 {
				effKBps = 0
			}
			a.noteEffectiveSpeed(effKBps)
			a.allowedBytes += int64(effKBps) * 1000 * dtSec
		case !startSess.SpeedLimitUpEnabled || startSess.SpeedLimitUp <= 0:
			a.unlimitedSec += dtSec
			a.noteEffectiveSpeed(0)
		case !preWriteSess.AltSpeedEnabled && (!preWriteSess.SpeedLimitUpEnabled || preWriteSess.SpeedLimitUp <= 0):
			// Daemon transitioned to unlimited during this segment (e.g. crash restart
			// or external modification). Conservatively attribute this segment to unlimited_sec.
			a.unlimitedSec += dtSec
			a.noteEffectiveSpeed(0)
		default:
			effKBps := startSess.SpeedLimitUp
			a.noteEffectiveSpeed(effKBps)
			a.allowedBytes += int64(effKBps) * 1000 * dtSec
		}
	}
}

// flushPartial emits any non-empty buffered interval (e.g. on shutdown or disable).
func (a *auditIntervalAccumulator) flushPartial(nowWall time.Time) *AuditIntervalRecord {
	if !a.active {
		return nil
	}
	if a.durationSec <= 0 && a.coveredSec <= 0 && a.unreachableSec <= 0 && a.rawBytes <= 0 && a.writes <= 0 && a.writeFailures <= 0 {
		a.resetBuffer()
		return nil
	}
	if a.endWall.IsZero() || nowWall.After(a.endWall) {
		a.endWall = nowWall
	}
	rec := a.buildRecord(true)
	a.resetBuffer()
	return &rec
}

func (a *auditIntervalAccumulator) buildRecord(partial bool) AuditIntervalRecord {
	endWall := a.endWall
	if !endWall.After(a.startWall) && a.durationSec > 0 {
		endWall = a.startWall.Add(time.Duration(a.durationSec) * time.Second)
	}
	layers := make(map[string]int64, len(a.layerSec))
	for k, v := range a.layerSec {
		if v > 0 {
			layers[k] = v
		}
	}
	return AuditIntervalRecord{
		V:                    auditSchemaVersion,
		Type:                 "interval",
		TS:                   endWall.UTC().Format(time.RFC3339),
		Start:                a.startWall.UTC().Format(time.RFC3339),
		End:                  endWall.UTC().Format(time.RFC3339),
		DurationSec:          a.durationSec,
		CoveredSec:           a.coveredSec,
		RawBytes:             a.rawBytes,
		Estimated:            a.estimated,
		EstimatedRawBytes:    a.estimatedRawBytes,
		AllowedBytes:         a.allowedBytes,
		AllowedGapBytes:      a.allowedGapBytes,
		GapOverspeedExempt:   a.gapOverspeedExempt,
		EffectiveMinKBps:     a.effectiveMinKBps,
		EffectiveMaxKBps:     a.effectiveMaxKBps,
		TargetMinKBps:        a.targetMinKBps,
		TargetMaxKBps:        a.targetMaxKBps,
		UnlimitedSec:         a.unlimitedSec,
		OverrideSec:          a.overrideSec,
		UnreachableSec:       a.unreachableSec,
		LayerSec:             layers,
		HourlyBudgetBytes:    a.hourlyBudgetBytes,
		DailyBudgetBytes:     a.dailyBudgetBytes,
		MonthlyBudgetBytes:   a.monthlyBudgetBytes,
		FloorKBps:            a.floorKBps,
		Writes:               a.writes,
		WriteFailures:        a.writeFailures,
		UnrestrictedTorrents: a.unrestrictedTorrents,
		ThrottledMode:        a.throttledMode,
		Partial:              partial,
	}
}

func formatPolicyConfigSummary(cfg PolicyConfig, throttled bool) string {
	return fmt.Sprintf("floor=%dKB/s instant=%dKB/s hourly=%v/%dB daily=%v/%dB monthly=%v/%dB peers=%v/%d throttled=%v",
		cfg.FloorKBps, cfg.Instant.MaxKBps,
		cfg.Hourly.Enabled, cfg.Hourly.BudgetBytes,
		cfg.Daily.Enabled, cfg.Daily.BudgetBytes,
		cfg.Monthly.Enabled, cfg.Monthly.BudgetBytes,
		cfg.PeerLimit.Enabled, cfg.PeerLimit.MaxPeers,
		throttled)
}

func policyConfigsEqual(a, b PolicyConfig) bool {
	if a.FloorKBps != b.FloorKBps ||
		a.Instant != b.Instant ||
		a.Periods.Enabled != b.Periods.Enabled ||
		len(a.Periods.Slots) != len(b.Periods.Slots) ||
		a.Hourly != b.Hourly ||
		a.Sustained != b.Sustained ||
		a.Daily != b.Daily ||
		a.MultiDay != b.MultiDay ||
		a.Monthly != b.Monthly ||
		a.PeerLimit != b.PeerLimit {
		return false
	}
	for i := range a.Periods.Slots {
		if a.Periods.Slots[i] != b.Periods.Slots[i] {
			return false
		}
	}
	return true
}
