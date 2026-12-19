package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const (
	policySchemaVersion = 1
	policyFileName      = "upload-policy.json"
	ledgerFileName      = "upload-ledger.json"

	defaultPolicyPollInterval    = 30 * time.Second
	defaultLedgerSaveInterval    = 5 * time.Minute
	defaultHonorCheckInterval    = 10 * time.Minute
	defaultIneffectiveWindow     = 10 * time.Minute
	defaultMinIncreaseInterval   = 60 * time.Second
	defaultSmallIncreaseHold     = 10 * time.Minute
	defaultPolicyShutdownTimeout = 5 * time.Second
	ineffectiveSpeedRatio        = 1.5
)

// PolicyPhase represents the persisted lifecycle phase of upload policy takeover.
type PolicyPhase string

const (
	PhaseOff       PolicyPhase = "off"
	PhaseEnabling  PolicyPhase = "enabling"
	PhaseActive    PolicyPhase = "active"
	PhaseRestoring PolicyPhase = "restoring"
)

// PolicyStoreData is persisted atomically to upload-policy.json.
type PolicyStoreData struct {
	Version       int                      `json:"version"`
	Phase         PolicyPhase              `json:"phase"`
	ThrottledMode bool                     `json:"throttled_mode"`
	Config        PolicyConfig             `json:"config"`
	Snapshot      *OriginalSessionSnapshot `json:"snapshot,omitempty"`
}

// policyRPC abstracts the RPC methods used by PolicyController so production
// uses *RPC while unit/simulation tests can inject deterministic fakes.
type policyRPC interface {
	URL() string
	GetPolicySession(ctx context.Context) (PolicySessionState, error)
	GetSessionStats(ctx context.Context) (SessionStats, error)
	SetSessionPolicy(ctx context.Context, w PolicySessionWrite) error
	RestoreSessionOriginal(ctx context.Context, snap OriginalSessionSnapshot) error
	CountUnrestrictedTorrents(ctx context.Context) (int, error)
}

// policyClock provides both wall time (for local periods/calendar days) and
// monotonic elapsed time (for rolling windows, cooldowns, and throttling timers).
type policyClock interface {
	Now() time.Time
	Mono() time.Duration
}

type realPolicyClock struct {
	base time.Time
}

func newRealPolicyClock() *realPolicyClock {
	return &realPolicyClock{base: time.Now()}
}

func (c *realPolicyClock) Now() time.Time      { return time.Now() }
func (c *realPolicyClock) Mono() time.Duration { return time.Since(c.base) }

// policyError carries an HTTP status code and machine-readable error code.
type policyError struct {
	Status  int
	Code    string
	Message string
}

func (e *policyError) Error() string { return e.Message }

// PolicyPatchRequest is the strict payload accepted by PUT /upload-policy.
type PolicyPatchRequest struct {
	Enabled               *bool              `json:"enabled,omitempty"`
	AcceptAltOverride     *bool              `json:"accept_alt_override,omitempty"`
	ThrottledMode         *bool              `json:"throttled_mode,omitempty"`
	SkipRecovery          *bool              `json:"skip_recovery,omitempty"`
	ResetDefaults         *bool              `json:"reset_defaults,omitempty"`
	TargetMismatchAction  *string            `json:"target_mismatch_action,omitempty"`
	SnapshotInvalidAction *string            `json:"snapshot_invalid_action,omitempty"`
	Config                *PolicyConfigPatch `json:"config,omitempty"`
}

// PolicyRuntimeView exposes live control-loop status for GET /upload-policy.
type PolicyRuntimeView struct {
	TargetSpeedKBps      int     `json:"target_speed_kbps"`
	TargetPeerLimit      int     `json:"target_peer_limit"`
	LimitingLayer        string  `json:"limiting_layer,omitempty"`
	AtFloor              bool    `json:"at_floor"`
	EffectiveSpeedKBps   int     `json:"effective_speed_kbps"`
	EffectiveUnlimited   bool    `json:"effective_unlimited"`
	EffectiveSource      string  `json:"effective_source,omitempty"`
	ObservedAt           string  `json:"observed_at,omitempty"`
	LastWrittenSpeedKBps int     `json:"last_written_speed_kbps"`
	LastWrittenPeerLimit int     `json:"last_written_peer_limit"`
	LastWrittenAt        string  `json:"last_written_at,omitempty"`
	ActualSpeedKBps      int     `json:"actual_speed_kbps"`
	UnrestrictedTorrents int     `json:"unrestricted_torrents"`
	CooldownUntil        string  `json:"cooldown_until,omitempty"`
	MultiDayHalved       bool    `json:"multi_day_halved"`
	DayBudgetFactor      float64 `json:"day_budget_factor"`
	MonthBudgetFactor    float64 `json:"month_budget_factor"`
	LedgerReset          bool    `json:"ledger_reset"`
	LedgerResetUntil     string  `json:"ledger_reset_until,omitempty"`
	LastError            string  `json:"last_error,omitempty"`
}

// PolicyWindowsView groups current window usages and budgets.
type PolicyWindowsView struct {
	Period  *RuleWindowEval `json:"period,omitempty"`
	Hourly  *RuleWindowEval `json:"hourly,omitempty"`
	Daily   *RuleWindowEval `json:"daily,omitempty"`
	Monthly *RuleWindowEval `json:"monthly,omitempty"`
}

// PolicyRecoveryView reports progressive recovery progress after throttled mode.
type PolicyRecoveryView struct {
	Active    bool    `json:"active"`
	Week      int     `json:"week"`
	Factor    float64 `json:"factor"`
	StartedAt string  `json:"started_at,omitempty"`
	EndsAt    string  `json:"ends_at,omitempty"`
}

// PolicyResponse is the immutable response snapshot served by GET/PUT /upload-policy.
type PolicyResponse struct {
	Enabled          bool                     `json:"enabled"`
	Phase            PolicyPhase              `json:"phase"`
	Status           string                   `json:"status"`
	ThrottledMode    bool                     `json:"throttled_mode"`
	Config           PolicyConfig             `json:"config"`
	Runtime          PolicyRuntimeView        `json:"runtime"`
	Windows          PolicyWindowsView        `json:"windows"`
	Recovery         PolicyRecoveryView       `json:"recovery"`
	OriginalSnapshot *OriginalSessionSnapshot `json:"original_snapshot,omitempty"`
	Warnings         []string                 `json:"warnings"`
}

// PolicyHistoryItem is one day's entry in GET /upload-policy/history.
type PolicyHistoryItem struct {
	Date              string `json:"date"`
	RawBytes          int64  `json:"raw_bytes"`
	EstimatedBytes    int64  `json:"estimated_bytes"`
	EstimatedRawBytes int64  `json:"estimated_raw_bytes"`
	HasEstimated      bool   `json:"has_estimated"`
}

// PolicyHistoryResponse is returned by GET /upload-policy/history.
type PolicyHistoryResponse struct {
	Days  int                 `json:"days"`
	Items []PolicyHistoryItem `json:"items"`
}

type policySnapshotBundle struct {
	response PolicyResponse
}

// PolicyController serializes all upload-policy mutations, ticks, takeover,
// restore, and shutdown through a single worker queue while serving GET requests
// lock-free from published immutable snapshots.
type PolicyController struct {
	policyPath string
	ledgerPath string
	auditPath  string
	rpc        policyRPC
	clock      policyClock

	pollInterval       time.Duration
	ledgerSaveInterval time.Duration
	honorCheckInterval time.Duration
	shutdownTimeout    time.Duration

	savePolicyFn func(path string, data PolicyStoreData) error
	saveLedgerFn func(path string, ledger *UsageLedger) error
	logf         func(format string, args ...any)
	auditWriter  *auditLogWriter

	// All fields below are owned exclusively by the single worker goroutine
	// (or accessed before Start / after Shutdown).
	data            PolicyStoreData
	ledger          *UsageLedger
	snapshotInvalid bool
	targetMismatch  bool
	unreachable     bool
	overridden      bool
	ineffective     bool
	altTimeWarning  bool

	hasLastWritten       bool
	daemonSpeedUncertain bool
	lastWrittenSpeed     int
	lastWrittenPeers     int
	lastWrittenAt        time.Time
	lastWriteMono        time.Duration

	hasHigherSince  bool
	higherSinceMono time.Duration

	lastTargetSpeed    int
	lastTargetPeers    int
	lastLimiting       string
	lastAtFloor        bool
	lastEval           RuleEvalOutput
	hasLastEval        bool
	lastActualKBps     int
	lastSession        PolicySessionState
	hasLastSession     bool
	lastObservedAt     time.Time
	lastError          string
	unrestrictedCnt    int
	hasHonorCheck      bool
	lastHonorMono      time.Duration
	overspeedAccum     time.Duration
	lastLedgerSaveM    time.Duration
	hasLedgerSaved     bool
	prevRecoveryWeek   int
	prevInCooldown     bool
	prevOverridden     bool
	prevUnreachable    bool
	prevMultiDayHalved bool
	prevMultiDayDate   string
	pendingStateChg    bool

	errDeduper        *policyErrorDeduper
	hasHourlyLog      bool
	lastHourlyLogMono time.Duration
	auditAcc          auditIntervalAccumulator
	auditWriteFailed  bool
	auditEverTouched  bool

	// Concurrency / queue machinery.
	cmdCh      chan func(context.Context)
	stopCh     chan struct{}
	workerDone chan struct{}
	stopping   atomic.Bool
	started    atomic.Bool
	startMu    sync.Mutex
	lifeCtx    context.Context
	lifeCancel context.CancelFunc
	stopParent func() bool
	view       atomic.Pointer[policySnapshotBundle]

	// historyMu protects only the lightweight read copy of daily totals; never held across RPCs.
	historyMu   sync.RWMutex
	historyData map[string]DailyUsageEntry
}

func newPolicyController(dataDir string, rpc policyRPC) *PolicyController {
	return newPolicyControllerWithClock(dataDir, rpc, newRealPolicyClock())
}

func newPolicyControllerWithClock(dataDir string, rpc policyRPC, clk policyClock) *PolicyController {
	lifeCtx, lifeCancel := context.WithCancel(context.Background())
	c := &PolicyController{
		policyPath:         filepath.Join(dataDir, policyFileName),
		ledgerPath:         filepath.Join(dataDir, ledgerFileName),
		auditPath:          filepath.Join(dataDir, auditFileName),
		rpc:                rpc,
		clock:              clk,
		pollInterval:       defaultPolicyPollInterval,
		ledgerSaveInterval: defaultLedgerSaveInterval,
		honorCheckInterval: defaultHonorCheckInterval,
		shutdownTimeout:    defaultPolicyShutdownTimeout,
		savePolicyFn: func(path string, data PolicyStoreData) error {
			return writeJSONAtomic(path, data, 0o600)
		},
		saveLedgerFn: func(path string, ledger *UsageLedger) error {
			return ledger.SaveAtomic(path)
		},
		logf:        log.Printf,
		auditWriter: newAuditLogWriter(filepath.Join(dataDir, auditFileName)),
		errDeduper:  newPolicyErrorDeduper(),
		data: PolicyStoreData{
			Version: policySchemaVersion,
			Phase:   PhaseOff,
			Config:  DefaultPolicyConfig(),
		},
		ledger:      newUsageLedger(),
		cmdCh:       make(chan func(context.Context), 32),
		stopCh:      make(chan struct{}),
		workerDone:  make(chan struct{}),
		lifeCtx:     lifeCtx,
		lifeCancel:  lifeCancel,
		historyData: map[string]DailyUsageEntry{},
	}
	if _, err := os.Stat(c.auditPath); err == nil {
		c.auditEverTouched = true
	}
	c.loadFromDisk()
	c.syncHistoryCacheLocked(c.clock.Now())
	c.publishView()
	return c
}

func (c *PolicyController) loadFromDisk() {
	now := c.clock.Now()

	// Load upload-policy.json; corruption NEVER fails startup.
	raw, err := os.ReadFile(c.policyPath)
	if err == nil {
		var loaded PolicyStoreData
		if uerr := json.Unmarshal(raw, &loaded); uerr != nil {
			c.markSnapshotInvalid(fmt.Sprintf("corrupt %s: %v", policyFileName, uerr))
		} else if verr := validatePolicyStoreData(loaded); verr != nil {
			c.markSnapshotInvalid(fmt.Sprintf("invalid %s: %v", policyFileName, verr))
		} else {
			loaded.Config = NormalizePolicyConfig(loaded.Config)
			c.data = loaded
			if loaded.Phase != PhaseOff {
				if loaded.Snapshot == nil || loaded.Snapshot.Validate() != nil {
					c.markSnapshotInvalid("missing or invalid original snapshot for active/pending policy")
				} else if loaded.Snapshot.RPCURL != c.rpc.URL() {
					c.targetMismatch = true
					c.lastError = fmt.Sprintf("RPC target changed from %q to %q", loaded.Snapshot.RPCURL, c.rpc.URL())
				}
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		c.markSnapshotInvalid(fmt.Sprintf("cannot read %s: %v", policyFileName, err))
	}

	// Load upload-ledger.json; corrupt ledger is renamed and reset cleanly.
	ledger, wasReset, backup := LoadOrInitLedger(c.ledgerPath, now)
	c.ledger = ledger
	if c.ledger.hasBaseline {
		// Seed audit with only the persisted raw SessionStats counters so
		// post-restart downtime upload is computed independently by audit.
		c.auditAcc.seedPersistedStatsBaseline(
			c.ledger.lastCumUploaded,
			c.ledger.lastCumSessionCount,
			c.ledger.lastCurUploaded,
			c.ledger.lastCurSecondsActive,
			c.ledger.lastWallUnix,
		)
	}
	if wasReset {
		c.logInfo("corrupt ledger reset (backup=%q)", filepath.Base(backup))
		_ = c.persistLedger()
	}

	nowLogical := c.ledger.LogicalNow(now)
	inRec, recWeek, recFactor, _ := c.ledger.CurrentRecovery(nowLogical)
	c.prevRecoveryWeek = recWeek
	c.prevInCooldown = c.ledger.InCooldown(nowLogical)
	c.prevMultiDayHalved = c.ledger.multiDayHalved
	c.prevMultiDayDate = c.ledger.multiDayEvalDate

	c.logInfo("startup phase=%s snapshot_invalid=%v target_mismatch=%v ledger_reset=%v recovery=%v(week=%d,factor=%.2f) %s",
		c.data.Phase, c.snapshotInvalid, c.targetMismatch, wasReset, inRec, recWeek, recFactor,
		formatPolicyConfigSummary(c.data.Config, c.data.ThrottledMode))

	if c.data.Phase != PhaseOff || c.snapshotInvalid || c.targetMismatch || wasReset || c.auditEverTouched {
		c.emitAuditEvent(now, "service_start", "", string(c.data.Phase), "", nil, nil, map[string]any{
			"phase":            string(c.data.Phase),
			"throttled_mode":   c.data.ThrottledMode,
			"snapshot_invalid": c.snapshotInvalid,
			"target_mismatch":  c.targetMismatch,
			"ledger_reset":     wasReset,
			"recovery_active":  inRec,
			"recovery_week":    recWeek,
		})
		if c.snapshotInvalid {
			c.emitAuditEvent(now, "snapshot_invalid", "", "", c.lastError, nil, nil, nil)
		}
		if c.targetMismatch {
			c.emitAuditEvent(now, "target_mismatch", "", "", "Transmission RPC target differs from saved snapshot", nil, nil, nil)
		}
		if wasReset {
			c.emitAuditEvent(now, "ledger_reset", "", "", "corrupt usage ledger reset", nil, nil, nil)
		}
	}
}

func (c *PolicyController) markSnapshotInvalid(reason string) {
	c.snapshotInvalid = true
	c.lastError = reason
	c.logInfo("snapshot_invalid: %s", sanitizeWithRPCURL(reason, c.rpcURL()))
}

func (c *PolicyController) rpcURL() string {
	if c.rpc == nil {
		return ""
	}
	return c.rpc.URL()
}

func (c *PolicyController) logInfo(format string, args ...any) {
	fn := c.logf
	if fn == nil {
		fn = log.Printf
	}
	fn("upload-policy: "+format, args...)
}

func (c *PolicyController) logDedupError(key string, mono time.Duration, detail string) {
	clean := sanitizeWithRPCURL(detail, c.rpcURL())
	shouldLog, isReminder, count := c.errDeduper.Report(key, mono, clean)
	if !shouldLog {
		return
	}
	if isReminder {
		c.logInfo("%s error ongoing (count=%d): %s", key, count, clean)
	} else {
		c.logInfo("%s error: %s", key, clean)
	}
}

func (c *PolicyController) logDedupResolve(key string, mono time.Duration, label string) {
	wasActive, elapsed, count := c.errDeduper.Resolve(key, mono)
	if !wasActive {
		return
	}
	c.logInfo("%s recovered after %s (errors=%d)", label, elapsed.Round(time.Second), count)
}

func (c *PolicyController) emitAuditRecord(rec any) {
	if c.auditWriter == nil {
		return
	}
	c.auditEverTouched = true
	if err := c.auditWriter.WriteRecord(rec); err != nil {
		c.auditWriteFailed = true
		c.logDedupError("audit_write", c.clock.Mono(), sanitizeError(err))
		return
	}
	if c.auditWriteFailed {
		c.auditWriteFailed = false
		c.logDedupResolve("audit_write", c.clock.Mono(), "audit write")
	}
}

func (c *PolicyController) emitAuditEvent(at time.Time, event, from, to, detail string, before, after any, fields map[string]any) {
	c.emitAuditRecord(AuditEventRecord{
		V:      auditSchemaVersion,
		Type:   "event",
		TS:     at.UTC().Format(time.RFC3339),
		Event:  event,
		From:   from,
		To:     to,
		Detail: sanitizeWithRPCURL(detail, c.rpcURL()),
		Before: before,
		After:  after,
		Fields: fields,
	})
}

// DailyTotalsMap returns a lock-free copy of ledger daily raw upload bytes
// (date -> raw_bytes) for audit report reconciliation without blocking cmdCh.
func (c *PolicyController) DailyTotalsMap() map[string]int64 {
	c.historyMu.RLock()
	out := make(map[string]int64, len(c.historyData))
	for k, v := range c.historyData {
		if v.RawBytes > 0 {
			out[k] = v.RawBytes
		}
	}
	c.historyMu.RUnlock()
	return out
}

// GetAuditReport generates an independent acceptance report from on-disk audit
// files without touching the controller execution queue.
func (c *PolicyController) GetAuditReport(hours int) (AuditReport, error) {
	return generateAuditReportWithWriter(c.auditWriter, c.auditPath, c.clock.Now(), hours, c.DailyTotalsMap())
}

// StreamAuditLog streams raw audit JSONL records for the requested hours
// without touching the controller execution queue.
func (c *PolicyController) StreamAuditLog(w io.Writer, hours int) error {
	return streamAuditJSONLWithWriter(w, c.auditWriter, c.auditPath, c.clock.Now(), hours)
}

func validatePolicyStoreData(d PolicyStoreData) error {
	if d.Version != policySchemaVersion {
		return fmt.Errorf("unsupported policy version %d", d.Version)
	}
	switch d.Phase {
	case PhaseOff, PhaseEnabling, PhaseActive, PhaseRestoring:
	default:
		return fmt.Errorf("unknown phase %q", d.Phase)
	}
	if err := ValidatePolicyConfig(d.Config); err != nil {
		return err
	}
	return nil
}

func (c *PolicyController) persistPolicy(data PolicyStoreData) error {
	data.Version = policySchemaVersion
	return c.savePolicyFn(c.policyPath, data)
}

func (c *PolicyController) persistLedger() error {
	if err := c.saveLedgerFn(c.ledgerPath, c.ledger); err != nil {
		return err
	}
	c.ledger.dirty = false
	c.lastLedgerSaveM = c.clock.Mono()
	c.hasLedgerSaved = true
	return nil
}

func (c *PolicyController) needsPolling() bool {
	if c.snapshotInvalid || c.targetMismatch {
		return false
	}
	return c.data.Phase == PhaseActive || c.data.Phase == PhaseEnabling || c.data.Phase == PhaseRestoring
}

// Start launches the single serial worker goroutine. Safe to call once.
func (c *PolicyController) Start(ctx context.Context) {
	c.startMu.Lock()
	if c.started.Load() {
		c.startMu.Unlock()
		return
	}
	if ctx != nil {
		c.stopParent = context.AfterFunc(ctx, c.lifeCancel)
	}
	c.started.Store(true)
	c.startMu.Unlock()

	go c.run(c.lifeCtx)
}

func (c *PolicyController) run(loopCtx context.Context) {
	defer close(c.workerDone)

	// If restored into active/enabling/restoring on startup, run first tick immediately.
	if c.needsPolling() && loopCtx.Err() == nil {
		c.tick(loopCtx)
	}

	ticker := time.NewTicker(c.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-c.stopCh:
			return
		case <-loopCtx.Done():
			return
		case fn := <-c.cmdCh:
			fn(loopCtx)
		case <-ticker.C:
			if c.needsPolling() && loopCtx.Err() == nil {
				c.tick(loopCtx)
			}
		}
	}
}

// Shutdown stops accepting new control operations, terminates the control queue,
// performs graceful exit speed reduction with an independent 5-second context
// (only when phase == active), and flushes upload-ledger.json.
func (c *PolicyController) Shutdown() {
	if !c.stopping.CompareAndSwap(false, true) {
		return
	}
	close(c.stopCh)
	c.lifeCancel()

	c.startMu.Lock()
	stopParent := c.stopParent
	started := c.started.Load()
	c.startMu.Unlock()

	if stopParent != nil {
		stopParent()
	}
	if started {
		<-c.workerDone
	}

	// Now exclusive owner of state: run exit speed-down with independent 5s context.
	nowWall := c.clock.Now()
	var shutdownTarget int
	var shutdownApplied bool
	if c.data.Phase == PhaseActive && !c.snapshotInvalid && !c.targetMismatch {
		nowLogical := c.ledger.LogicalNow(nowWall)
		inRec, _, recFactor, _ := c.ledger.CurrentRecovery(nowLogical)
		mdFactor, _, _ := c.ledger.EvaluateMultiDay(c.data.Config, nowWall, inRec)
		resetFactor, _ := c.ledger.LedgerResetFactor(nowLogical)
		dayFactor, _ := ComposeBudgetFactors(mdFactor, resetFactor, recFactor)

		uncertain := c.daemonSpeedUncertain || !c.hasLastWritten
		oldSpeed := c.lastWrittenSpeed
		var target int
		var shouldApply bool
		if uncertain {
			if c.data.Config.Daily.Enabled {
				target, shouldApply = ComputeShutdownTargetKBps(c.data.Config, c.data.Config.Instant.MaxKBps, dayFactor)
			} else {
				target = c.data.Config.Instant.MaxKBps
				floorKBps := c.data.Config.FloorKBps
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
				shouldApply = true
			}
		} else {
			target, shouldApply = ComputeShutdownTargetKBps(c.data.Config, c.lastWrittenSpeed, dayFactor)
		}
		if shouldApply {
			exitCtx, exitCancel := context.WithTimeout(context.Background(), c.shutdownTimeout)
			err := c.rpc.SetSessionPolicy(exitCtx, PolicySessionWrite{SpeedLimitUp: target})
			exitCancel()
			if err != nil {
				c.logInfo("shutdown speed reduction failed: %s", sanitizeWithRPCURL(sanitizeError(err), c.rpcURL()))
				c.emitAuditEvent(nowWall, "write_failed", "", "", "shutdown speed reduction failed: "+sanitizeError(err), nil, nil, map[string]any{
					"target_kbps": target,
				})
			} else {
				c.logInfo("shutdown speed reduction old_kbps=%d new_kbps=%d", oldSpeed, target)
				c.lastWrittenSpeed = target
				c.hasLastWritten = true
				c.daemonSpeedUncertain = false
				c.lastWrittenAt = nowWall
				shutdownTarget = target
				shutdownApplied = true
			}
		}
	}

	if rec := c.auditAcc.flushPartial(nowWall); rec != nil {
		c.emitAuditRecord(rec)
	}
	if c.data.Phase != PhaseOff || c.auditEverTouched {
		fields := map[string]any{"phase": string(c.data.Phase)}
		if shutdownApplied {
			fields["shutdown_speed_kbps"] = shutdownTarget
		}
		c.emitAuditEvent(nowWall, "service_shutdown", string(c.data.Phase), "", "", nil, nil, fields)
	}
	if c.auditWriter != nil {
		_ = c.auditWriter.Close()
	}

	if c.ledger.dirty {
		if err := c.persistLedger(); err != nil {
			c.logInfo("shutdown ledger flush failed: %s", sanitizeError(err))
		}
	}
	c.publishView()
}

// GetView returns the latest immutable PolicyResponse snapshot without blocking on RPCs.
func (c *PolicyController) GetView() PolicyResponse {
	b := c.view.Load()
	if b == nil {
		return PolicyResponse{Config: DefaultPolicyConfig(), Phase: PhaseOff, Status: "off", Warnings: []string{}}
	}
	return b.response
}

// GetHistory returns daily usage entries from the published cache without blocking on RPCs.
func (c *PolicyController) GetHistory(days int) PolicyHistoryResponse {
	if days < 1 {
		days = 1
	}
	if days > dailyRetainDays {
		days = dailyRetainDays
	}
	nowWall := c.clock.Now()
	cutoff := startOfLocalDay(nowWall).AddDate(0, 0, -(days - 1)).Format("2006-01-02")
	c.historyMu.RLock()
	items := make([]PolicyHistoryItem, 0, len(c.historyData))
	for _, e := range c.historyData {
		if e.Date >= cutoff && e.RawBytes > 0 {
			items = append(items, PolicyHistoryItem{
				Date:              e.Date,
				RawBytes:          e.RawBytes,
				EstimatedBytes:    estimatedBytesInt64(e.RawBytes),
				EstimatedRawBytes: e.EstimatedRawBytes,
				HasEstimated:      e.EstimatedRawBytes > 0,
			})
		}
	}
	c.historyMu.RUnlock()

	// Sort chronologically ascending.
	for i := 1; i < len(items); i++ {
		cur := items[i]
		j := i - 1
		for j >= 0 && items[j].Date > cur.Date {
			items[j+1] = items[j]
			j--
		}
		items[j+1] = cur
	}
	return PolicyHistoryResponse{Days: days, Items: items}
}

func (c *PolicyController) syncHistoryCacheLocked(nowWall time.Time) {
	c.historyMu.Lock()
	if len(c.historyData) != len(c.ledger.dailyTotals) {
		m := make(map[string]DailyUsageEntry, len(c.ledger.dailyTotals))
		for k, v := range c.ledger.dailyTotals {
			if v != nil && v.RawBytes > 0 {
				m[k] = *v
			}
		}
		c.historyData = m
	} else {
		// Fast path: update today's (and yesterday's on midnight cross) entries in-place.
		today := nowWall.Format("2006-01-02")
		if v := c.ledger.dailyTotals[today]; v != nil {
			c.historyData[today] = *v
		}
		yesterday := startOfLocalDay(nowWall).AddDate(0, 0, -1).Format("2006-01-02")
		if v := c.ledger.dailyTotals[yesterday]; v != nil {
			c.historyData[yesterday] = *v
		}
	}
	c.historyMu.Unlock()
}

// execute runs fn serially on the controller queue if started, or directly if
// Start has not been called (for deterministic unit/simulation tests).
// Every queued operation receives an opCtx bounded by both reqCtx and controller lifecycle.
func (c *PolicyController) execute(ctx context.Context, fn func(context.Context)) error {
	if c.stopping.Load() || c.lifeCtx.Err() != nil {
		return &policyError{Status: http.StatusServiceUnavailable, Code: "service_stopping", Message: "service is shutting down"}
	}
	runWithOpCtx := func(lifeCtx context.Context) {
		opCtx, cancel := context.WithCancel(ctx)
		stopLife := context.AfterFunc(lifeCtx, cancel)
		defer func() {
			stopLife()
			cancel()
		}()
		fn(opCtx)
	}
	if !c.started.Load() {
		runWithOpCtx(c.lifeCtx)
		return nil
	}
	done := make(chan struct{})
	wrapped := func(lifeCtx context.Context) {
		if c.stopping.Load() || lifeCtx.Err() != nil {
			return
		}
		defer close(done)
		runWithOpCtx(lifeCtx)
	}
	select {
	case <-c.stopCh:
		return &policyError{Status: http.StatusServiceUnavailable, Code: "service_stopping", Message: "service is shutting down"}
	case <-c.lifeCtx.Done():
		return &policyError{Status: http.StatusServiceUnavailable, Code: "service_stopping", Message: "service is shutting down"}
	case <-ctx.Done():
		return ctx.Err()
	case c.cmdCh <- wrapped:
	}
	select {
	case <-done:
		return nil
	case <-c.stopCh:
		return &policyError{Status: http.StatusServiceUnavailable, Code: "service_stopping", Message: "service is shutting down"}
	case <-c.lifeCtx.Done():
		return &policyError{Status: http.StatusServiceUnavailable, Code: "service_stopping", Message: "service is shutting down"}
	}
}

// StepOnce runs one control loop iteration serially (primarily for deterministic tests).
func (c *PolicyController) StepOnce(ctx context.Context) error {
	return c.execute(ctx, func(opCtx context.Context) {
		if c.needsPolling() {
			c.tick(opCtx)
		}
	})
}

// ApplyPatch processes PUT /upload-policy serially on the controller queue.
func (c *PolicyController) ApplyPatch(ctx context.Context, req PolicyPatchRequest) (PolicyResponse, error) {
	var resp PolicyResponse
	var opErr error
	err := c.execute(ctx, func(opCtx context.Context) {
		opErr = c.applyPatchLocked(opCtx, req)
		resp = c.buildResponseLocked()
		c.publishView()
	})
	if err != nil {
		return PolicyResponse{}, err
	}
	if opErr != nil {
		return resp, opErr
	}
	return resp, nil
}

func (c *PolicyController) applyPatchLocked(ctx context.Context, req PolicyPatchRequest) error {
	// 1. Handle explicit snapshot_invalid resolution.
	if req.SnapshotInvalidAction != nil {
		if !c.snapshotInvalid {
			return &policyError{Status: http.StatusBadRequest, Code: "invalid_policy", Message: "snapshot_invalid is not active"}
		}
		if *req.SnapshotInvalidAction != "accept_current" {
			return &policyError{Status: http.StatusBadRequest, Code: "invalid_policy", Message: "snapshot_invalid_action must be \"accept_current\""}
		}
		baseCfg := DefaultPolicyConfig()
		if req.Config != nil {
			baseCfg = ApplyPolicyConfigPatch(baseCfg, req.Config)
		}
		if err := ValidatePolicyConfig(baseCfg); err != nil {
			return &policyError{Status: http.StatusBadRequest, Code: "invalid_policy", Message: err.Error()}
		}
		next := PolicyStoreData{
			Version:       policySchemaVersion,
			Phase:         PhaseOff,
			ThrottledMode: false,
			Config:        NormalizePolicyConfig(baseCfg),
			Snapshot:      nil,
		}
		if err := c.persistPolicy(next); err != nil {
			return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: fmt.Sprintf("persist policy failed: %v", err)}
		}
		prevPhase := c.data.Phase
		c.data = next
		c.snapshotInvalid = false
		c.lastError = ""
		c.hasLastSession = false
		c.lastSession = PolicySessionState{}
		c.lastObservedAt = time.Time{}
		c.resetRuntimeCountersLocked()
		nowWall := c.clock.Now()
		c.logInfo("snapshot_invalid resolved (action=accept_current) phase=%s->off", prevPhase)
		c.emitAuditEvent(nowWall, "snapshot_invalid_resolved", string(prevPhase), string(PhaseOff), "accept_current", nil, nil, nil)
		if prevPhase != PhaseOff {
			c.emitAuditEvent(nowWall, "phase_change", string(prevPhase), string(PhaseOff), "snapshot_invalid accepted", nil, nil, nil)
		}
		return nil
	}

	// 2. Handle explicit target_mismatch resolution.
	if req.TargetMismatchAction != nil {
		if !c.targetMismatch {
			return &policyError{Status: http.StatusBadRequest, Code: "invalid_policy", Message: "target_mismatch is not active"}
		}
		switch *req.TargetMismatchAction {
		case "confirm_same_instance":
			next := c.cloneStoreData()
			if next.Snapshot == nil {
				c.markSnapshotInvalid("snapshot missing during target_mismatch confirmation")
				c.emitAuditEvent(c.clock.Now(), "snapshot_invalid", "", "", "snapshot missing during target_mismatch confirmation", nil, nil, nil)
				return &policyError{Status: http.StatusConflict, Code: "snapshot_invalid", Message: "snapshot missing"}
			}
			next.Snapshot.RPCURL = c.rpc.URL()
			if err := c.persistPolicy(next); err != nil {
				return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: fmt.Sprintf("persist policy failed: %v", err)}
			}
			c.data = next
			c.targetMismatch = false
			c.lastError = ""
			c.pendingStateChg = true
			c.logInfo("target_mismatch resolved (action=confirm_same_instance) phase=%s", c.data.Phase)
			c.emitAuditEvent(c.clock.Now(), "target_mismatch_resolved", "", "", "confirm_same_instance", nil, nil, nil)
			if c.needsPolling() {
				c.tick(ctx)
			}
			return nil
		case "discard_snapshot":
			prevPhase := c.data.Phase
			next := c.cloneStoreData()
			next.Phase = PhaseOff
			next.Snapshot = nil
			if err := c.persistPolicy(next); err != nil {
				return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: fmt.Sprintf("persist policy failed: %v", err)}
			}
			c.data = next
			c.targetMismatch = false
			c.lastError = ""
			c.hasLastSession = false
			c.lastSession = PolicySessionState{}
			c.lastObservedAt = time.Time{}
			c.resetRuntimeCountersLocked()
			nowWall := c.clock.Now()
			c.logInfo("target_mismatch resolved (action=discard_snapshot) phase=%s->off", prevPhase)
			c.emitAuditEvent(nowWall, "target_mismatch_resolved", string(prevPhase), string(PhaseOff), "discard_snapshot", nil, nil, nil)
			if prevPhase != PhaseOff {
				c.emitAuditEvent(nowWall, "phase_change", string(prevPhase), string(PhaseOff), "target_mismatch discarded", nil, nil, nil)
			}
			return nil
		default:
			return &policyError{Status: http.StatusBadRequest, Code: "invalid_policy", Message: "target_mismatch_action must be \"confirm_same_instance\" or \"discard_snapshot\""}
		}
	}

	// Block all normal mutations while snapshot_invalid or target_mismatch is unresolved.
	if c.snapshotInvalid {
		return &policyError{Status: http.StatusConflict, Code: "snapshot_invalid", Message: "policy snapshot is invalid; confirm current daemon settings before modifying policy"}
	}
	if c.targetMismatch {
		return &policyError{Status: http.StatusConflict, Code: "target_mismatch", Message: "Transmission RPC URL changed; confirm same instance or discard old snapshot first"}
	}

	// Reject re-enabling during restoring phase (D4).
	if req.Enabled != nil && *req.Enabled && c.data.Phase == PhaseRestoring {
		return &policyError{Status: http.StatusConflict, Code: "restoring_in_progress", Message: "cannot re-enable upload policy while restore is still in progress"}
	}

	// Compute and validate candidate config before mutating anything.
	nextCfg := ClonePolicyConfig(c.data.Config)
	if req.ResetDefaults != nil && *req.ResetDefaults {
		nextCfg = DefaultPolicyConfig()
	}
	if req.Config != nil {
		nextCfg = ApplyPolicyConfigPatch(nextCfg, req.Config)
	}
	if err := ValidatePolicyConfig(nextCfg); err != nil {
		return &policyError{Status: http.StatusBadRequest, Code: "invalid_policy", Message: err.Error()}
	}
	nextCfg = NormalizePolicyConfig(nextCfg)

	nextThrottled := c.data.ThrottledMode
	throttledToggled := false
	if req.ThrottledMode != nil && *req.ThrottledMode != c.data.ThrottledMode {
		nextThrottled = *req.ThrottledMode
		throttledToggled = true
	}

	skipRecovery := req.SkipRecovery != nil && *req.SkipRecovery

	// Case A: Enable requested (off -> enabling -> active, or retry enabling).
	if req.Enabled != nil && *req.Enabled && (c.data.Phase == PhaseOff || c.data.Phase == PhaseEnabling) {
		acceptAlt := req.AcceptAltOverride != nil && *req.AcceptAltOverride
		return c.enableLocked(ctx, nextCfg, nextThrottled, acceptAlt, skipRecovery)
	}

	// Case B: Disable requested (enabling/active/restoring -> restoring -> off).
	if req.Enabled != nil && !*req.Enabled && c.data.Phase != PhaseOff {
		// Persist any config updates along with phase=restoring.
		return c.disableLocked(ctx, nextCfg, nextThrottled, skipRecovery)
	}

	// Case C: Config / throttled mode / skip_recovery update without phase toggle.
	nowWall := c.clock.Now()
	nowLogical := c.ledger.LogicalNow(nowWall)

	next := c.cloneStoreData()
	next.Config = nextCfg
	next.ThrottledMode = nextThrottled

	startRecovery := throttledToggled && !nextThrottled && !skipRecovery
	clearRecovery := (throttledToggled && nextThrottled) || skipRecovery

	// When disabling throttled mode, persist recovery start in upload-ledger.json FIRST
	// so a failure or crash between steps never loses the recovery period.
	if startRecovery {
		prevRecActive := c.ledger.recoveryActive
		prevRecStartLogical := c.ledger.recoveryStartLogical
		prevRecStartUnix := c.ledger.recoveryStartUnix
		prevDirty := c.ledger.dirty

		c.ledger.StartRecovery(nowLogical, nowWall)
		if err := c.persistLedger(); err != nil {
			c.ledger.recoveryActive = prevRecActive
			c.ledger.recoveryStartLogical = prevRecStartLogical
			c.ledger.recoveryStartUnix = prevRecStartUnix
			c.ledger.dirty = prevDirty
			return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: fmt.Sprintf("persist ledger recovery failed: %v", err)}
		}
	}

	// Persist upload-policy.json BEFORE applying any in-memory or RPC change.
	oldCfg := ClonePolicyConfig(c.data.Config)
	oldThrottled := c.data.ThrottledMode
	wasRecoveryActive := c.ledger.recoveryActive && !startRecovery
	if err := c.persistPolicy(next); err != nil {
		return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: fmt.Sprintf("persist policy failed: %v", err)}
	}
	c.data = next

	if clearRecovery {
		prevRecActive := c.ledger.recoveryActive
		prevRecStartLogical := c.ledger.recoveryStartLogical
		prevRecStartUnix := c.ledger.recoveryStartUnix
		prevDirty := c.ledger.dirty

		c.ledger.ClearRecovery()
		if c.ledger.dirty {
			if err := c.persistLedger(); err != nil {
				c.ledger.recoveryActive = prevRecActive
				c.ledger.recoveryStartLogical = prevRecStartLogical
				c.ledger.recoveryStartUnix = prevRecStartUnix
				c.ledger.dirty = prevDirty
				return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: fmt.Sprintf("persist ledger failed: %v", err)}
			}
		}
	}

	if !policyConfigsEqual(oldCfg, nextCfg) {
		c.logInfo("config updated: %s", formatPolicyConfigSummary(nextCfg, nextThrottled))
		c.emitAuditEvent(nowWall, "config_change", "", "", "", oldCfg, nextCfg, nil)
	}
	if throttledToggled {
		c.logInfo("throttled_mode changed %v->%v", oldThrottled, nextThrottled)
		c.emitAuditEvent(nowWall, "throttled_mode_change", "", "", "", oldThrottled, nextThrottled, nil)
	}
	if startRecovery {
		c.prevRecoveryWeek = 1
		c.logInfo("recovery started week=1 factor=%.2f", recoveryWeek1Factor)
		c.emitAuditEvent(nowWall, "recovery_start", "", "", "", nil, nil, map[string]any{"week": 1, "factor": recoveryWeek1Factor})
	} else if clearRecovery && wasRecoveryActive {
		c.prevRecoveryWeek = 0
		if skipRecovery {
			c.logInfo("recovery skipped by user")
			c.emitAuditEvent(nowWall, "recovery_skipped", "", "", "", nil, nil, nil)
		} else {
			c.logInfo("recovery cleared (throttled mode re-enabled)")
			c.emitAuditEvent(nowWall, "recovery_end", "", "", "throttled_mode enabled", nil, nil, map[string]any{"factor": 1.0})
		}
	}

	c.pendingStateChg = true
	if c.data.Phase == PhaseActive {
		c.tick(ctx)
	}
	return nil
}

func (c *PolicyController) enableLocked(ctx context.Context, nextCfg PolicyConfig, nextThrottled, acceptAlt, skipRecovery bool) error {
	nowWall := c.clock.Now()
	nowMono := c.clock.Mono()

	// Step 1: Read current Transmission session (strict 6 fields).
	sess, err := c.rpc.GetPolicySession(ctx)
	if err != nil {
		return &policyError{Status: http.StatusBadGateway, Code: "rpc_error", Message: fmt.Sprintf("read Transmission session failed: %v", err)}
	}

	// Step 2: Enforce D6 alt-speed conflict check (when starting from off).
	if c.data.Phase == PhaseOff && (sess.AltSpeedEnabled || sess.AltSpeedTimeEnabled) && !acceptAlt {
		return &policyError{Status: http.StatusConflict, Code: "alt_speed_conflict", Message: "Transmission alternative speed limit or schedule is enabled; confirm override to continue"}
	}

	// Step 3: Read session-stats so baseline is ready before first write.
	stats, err := c.rpc.GetSessionStats(ctx)
	if err != nil {
		return &policyError{Status: http.StatusBadGateway, Code: "rpc_error", Message: fmt.Sprintf("read Transmission session-stats failed: %v", err)}
	}

	// Step 4: Persist intent FIRST (phase=enabling + original snapshot). Never overwrite existing snapshot!
	// If disabling throttled mode during enable, persist recovery start in upload-ledger.json FIRST
	// so a ledger write failure or crash between steps never loses the recovery period.
	prevPhase := c.data.Phase
	oldCfg := ClonePolicyConfig(c.data.Config)
	prevThrottled := c.data.ThrottledMode
	wasRecoveryActive := c.ledger.recoveryActive
	next := c.cloneStoreData()
	next.Config = nextCfg
	next.ThrottledMode = nextThrottled
	next.Phase = PhaseEnabling
	if next.Snapshot == nil {
		next.Snapshot = &OriginalSessionSnapshot{
			RPCURL:              c.rpc.URL(),
			SpeedLimitUp:        sess.SpeedLimitUp,
			SpeedLimitUpEnabled: sess.SpeedLimitUpEnabled,
			PeerLimitGlobal:     sess.PeerLimitGlobal,
			CapturedAt:          nowWall.UTC().Format(time.RFC3339),
		}
	}

	startRecovery := prevThrottled && !nextThrottled && !skipRecovery
	if startRecovery {
		savedSnap := c.ledger.Snapshot()
		savedSynced := c.ledger.inMemorySynced
		savedMono := c.ledger.lastMono
		savedCarry := c.ledger.monoCarry
		savedDirty := c.ledger.dirty

		c.ledger.RecordSample(stats, nowWall, nowMono)
		c.ledger.StartRecovery(c.ledger.LogicalNow(nowWall), nowWall)
		if err := c.persistLedger(); err != nil {
			if restored, rerr := ledgerFromSnapshot(savedSnap); rerr == nil {
				restored.inMemorySynced = savedSynced
				restored.lastMono = savedMono
				restored.monoCarry = savedCarry
				restored.dirty = savedDirty
				c.ledger = restored
			}
			return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: fmt.Sprintf("persist ledger recovery failed: %v", err)}
		}
		if err := c.persistPolicy(next); err != nil {
			return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: fmt.Sprintf("persist enabling snapshot failed: %v", err)}
		}
		c.data = next
	} else {
		if err := c.persistPolicy(next); err != nil {
			return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: fmt.Sprintf("persist enabling snapshot failed: %v", err)}
		}
		c.data = next

		// Record sample (if first time ever, starts from zero) and persist ledger.
		c.ledger.RecordSample(stats, nowWall, nowMono)
		if nextThrottled || skipRecovery {
			c.ledger.ClearRecovery()
		}
		_ = c.persistLedger()
	}

	if prevPhase != PhaseEnabling {
		c.logInfo("phase %s->enabling (%s)", prevPhase, formatPolicyConfigSummary(nextCfg, nextThrottled))
		c.emitAuditEvent(nowWall, "phase_change", string(prevPhase), string(PhaseEnabling), "", nil, nil, nil)
	}
	if !policyConfigsEqual(oldCfg, nextCfg) {
		c.emitAuditEvent(nowWall, "config_change", "", "", "", oldCfg, nextCfg, nil)
	}
	if prevThrottled != nextThrottled {
		c.logInfo("throttled_mode changed %v->%v", prevThrottled, nextThrottled)
		c.emitAuditEvent(nowWall, "throttled_mode_change", "", "", "", prevThrottled, nextThrottled, nil)
	}
	if startRecovery {
		c.prevRecoveryWeek = 1
		c.logInfo("recovery started week=1 factor=%.2f", recoveryWeek1Factor)
		c.emitAuditEvent(nowWall, "recovery_start", "", "", "", nil, nil, map[string]any{"week": 1, "factor": recoveryWeek1Factor})
	} else if (nextThrottled || skipRecovery) && wasRecoveryActive {
		c.prevRecoveryWeek = 0
		if skipRecovery {
			c.logInfo("recovery skipped by user")
			c.emitAuditEvent(nowWall, "recovery_skipped", "", "", "", nil, nil, nil)
		} else {
			c.logInfo("recovery cleared (throttled mode enabled)")
			c.emitAuditEvent(nowWall, "recovery_end", "", "", "throttled_mode enabled", nil, nil, map[string]any{"factor": 1.0})
		}
	}

	// Step 5: Compute target, write to daemon, readback confirm, then persist phase=active.
	eval := c.evaluateRulesLocked(nowWall)
	if eval.TriggerCooldown {
		c.ledger.StartCooldown(c.ledger.LogicalNow(nowWall), c.data.Config.Sustained.CooldownMinutes)
		_ = c.persistLedger()
		c.prevInCooldown = true
		c.logInfo("sustained cooldown started (%d min)", c.data.Config.Sustained.CooldownMinutes)
		c.emitAuditEvent(nowWall, "cooldown_start", "", "", "", nil, nil, map[string]any{"cooldown_minutes": c.data.Config.Sustained.CooldownMinutes})
	}
	peers := eval.TargetPeerLimit
	c.daemonSpeedUncertain = true
	if err := c.rpc.SetSessionPolicy(ctx, PolicySessionWrite{
		SpeedLimitUp:    eval.TargetSpeedKBps,
		PeerLimitGlobal: &peers,
	}); err != nil {
		c.lastError = fmt.Sprintf("enable write failed: %v", err)
		c.logInfo("enable write failed: %s", sanitizeWithRPCURL(sanitizeError(err), c.rpcURL()))
		c.emitAuditEvent(nowWall, "write_failed", "", "", "enable write failed: "+sanitizeError(err), nil, nil, map[string]any{"target_kbps": eval.TargetSpeedKBps})
		return &policyError{Status: http.StatusBadGateway, Code: "rpc_error", Message: c.lastError}
	}

	rb, err := c.rpc.GetPolicySession(ctx)
	if err != nil {
		c.lastError = fmt.Sprintf("enable readback failed: %v", err)
		c.logInfo("enable readback failed: %s", sanitizeWithRPCURL(sanitizeError(err), c.rpcURL()))
		c.emitAuditEvent(nowWall, "readback_failed", "", "", "enable readback failed: "+sanitizeError(err), nil, nil, map[string]any{"target_kbps": eval.TargetSpeedKBps})
		return &policyError{Status: http.StatusBadGateway, Code: "rpc_error", Message: c.lastError}
	}
	if rb.SpeedLimitUp != eval.TargetSpeedKBps || !rb.SpeedLimitUpEnabled || rb.PeerLimitGlobal != peers {
		c.lastSession = rb
		c.hasLastSession = true
		c.lastObservedAt = nowWall
		c.lastError = fmt.Sprintf("enable readback mismatch: got speed=%d enabled=%v peers=%d, want speed=%d enabled=true peers=%d",
			rb.SpeedLimitUp, rb.SpeedLimitUpEnabled, rb.PeerLimitGlobal, eval.TargetSpeedKBps, peers)
		c.logInfo("%s", c.lastError)
		c.emitAuditEvent(nowWall, "readback_failed", "", "", c.lastError, nil, nil, map[string]any{
			"target_kbps":      eval.TargetSpeedKBps,
			"readback_kbps":    rb.SpeedLimitUp,
			"readback_enabled": rb.SpeedLimitUpEnabled,
		})
		return &policyError{Status: http.StatusBadGateway, Code: "rpc_error", Message: c.lastError}
	}

	// Step 6: Persist phase=active only AFTER readback confirmation succeeds.
	activeData := c.cloneStoreData()
	activeData.Phase = PhaseActive
	if err := c.persistPolicy(activeData); err != nil {
		c.lastError = fmt.Sprintf("persist active phase failed: %v", err)
		return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: c.lastError}
	}
	c.data = activeData

	c.unreachable = false
	c.lastError = ""
	c.lastSession = rb
	c.hasLastSession = true
	c.lastObservedAt = nowWall
	c.overridden = rb.AltSpeedEnabled
	c.prevOverridden = rb.AltSpeedEnabled
	c.prevUnreachable = false
	c.altTimeWarning = rb.AltSpeedTimeEnabled && !rb.AltSpeedEnabled
	c.hasLastWritten = true
	c.daemonSpeedUncertain = false
	c.lastWrittenSpeed = eval.TargetSpeedKBps
	c.lastWrittenPeers = peers
	c.lastWrittenAt = nowWall
	c.lastWriteMono = nowMono
	c.hasHigherSince = false
	c.overspeedAccum = 0
	c.ineffective = false
	c.pendingStateChg = false
	c.hasHourlyLog = true
	c.lastHourlyLogMono = nowMono
	c.maybeCountUnrestrictedLocked(ctx, nowMono)

	c.logInfo("limit updated old_kbps=%d new_kbps=%d layer=%s peers=%d", sess.SpeedLimitUp, eval.TargetSpeedKBps, eval.LimitingLayer, peers)
	c.logInfo("phase enabling->active (target_kbps=%d layer=%s overridden=%v)", eval.TargetSpeedKBps, eval.LimitingLayer, rb.AltSpeedEnabled)
	c.emitAuditEvent(nowWall, "phase_change", string(PhaseEnabling), string(PhaseActive), "", nil, nil, map[string]any{
		"target_kbps": eval.TargetSpeedKBps,
		"layer":       eval.LimitingLayer,
		"peers":       peers,
	})
	if rb.AltSpeedEnabled {
		c.logInfo("alt-speed override active (alt_speed_up=%d unlimited=%v)", rb.AltSpeedUp, rb.AltSpeedUp == 0)
		c.emitAuditEvent(nowWall, "override_start", "", "", "", nil, nil, map[string]any{
			"alt_speed_up": rb.AltSpeedUp,
			"unlimited":    rb.AltSpeedUp == 0,
		})
	}
	c.auditAcc.resetAll()
	c.auditAcc.setAnchor(nowWall, nowMono, rb, eval, c.data.Config, c.data.ThrottledMode, false)
	c.auditAcc.setStatsBaseline(stats, nowWall, nowMono)
	return nil
}

func (c *PolicyController) disableLocked(ctx context.Context, nextCfg PolicyConfig, nextThrottled, skipRecovery bool) error {
	if c.data.Snapshot == nil || c.data.Snapshot.Validate() != nil {
		c.markSnapshotInvalid("cannot restore: missing or invalid snapshot")
		return &policyError{Status: http.StatusConflict, Code: "snapshot_invalid", Message: "original snapshot is missing or invalid"}
	}

	nowWall := c.clock.Now()
	nowLogical := c.ledger.LogicalNow(nowWall)
	prevThrottled := c.data.ThrottledMode
	startRecovery := prevThrottled && !nextThrottled && !skipRecovery
	clearRecovery := (!prevThrottled && nextThrottled) || skipRecovery

	if startRecovery {
		prevRecActive := c.ledger.recoveryActive
		prevRecStartLogical := c.ledger.recoveryStartLogical
		prevRecStartUnix := c.ledger.recoveryStartUnix
		prevDirty := c.ledger.dirty

		c.ledger.StartRecovery(nowLogical, nowWall)
		if err := c.persistLedger(); err != nil {
			c.ledger.recoveryActive = prevRecActive
			c.ledger.recoveryStartLogical = prevRecStartLogical
			c.ledger.recoveryStartUnix = prevRecStartUnix
			c.ledger.dirty = prevDirty
			return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: fmt.Sprintf("persist ledger recovery failed: %v", err)}
		}
	}

	// Step 1: Persist intent FIRST (phase=restoring, keeping snapshot intact).
	prevPhase := c.data.Phase
	oldCfg := ClonePolicyConfig(c.data.Config)
	restoring := c.cloneStoreData()
	restoring.Phase = PhaseRestoring
	restoring.Config = nextCfg
	restoring.ThrottledMode = nextThrottled
	if err := c.persistPolicy(restoring); err != nil {
		return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: fmt.Sprintf("persist restoring phase failed: %v", err)}
	}
	c.data = restoring
	if clearRecovery {
		c.ledger.ClearRecovery()
	}
	if c.ledger.dirty {
		_ = c.persistLedger()
	}

	if rec := c.auditAcc.flushPartial(nowWall); rec != nil {
		c.emitAuditRecord(rec)
	}
	c.auditAcc.resetAll()
	if prevPhase != PhaseRestoring {
		c.logInfo("phase %s->restoring", prevPhase)
		c.emitAuditEvent(nowWall, "phase_change", string(prevPhase), string(PhaseRestoring), "", nil, nil, nil)
	}
	if !policyConfigsEqual(oldCfg, nextCfg) {
		c.emitAuditEvent(nowWall, "config_change", "", "", "", oldCfg, nextCfg, nil)
	}

	// Step 2: Execute restore + readback confirm + persist off.
	if err := c.attemptRestoreLocked(ctx); err != nil {
		return err
	}
	return nil
}

func (c *PolicyController) attemptRestoreLocked(ctx context.Context) error {
	if c.data.Snapshot == nil || c.data.Snapshot.Validate() != nil {
		c.markSnapshotInvalid("cannot restore: missing or invalid snapshot")
		c.emitAuditEvent(c.clock.Now(), "snapshot_invalid", "", "", "cannot restore: missing or invalid snapshot", nil, nil, nil)
		return &policyError{Status: http.StatusConflict, Code: "snapshot_invalid", Message: "original snapshot is missing or invalid"}
	}
	snap := *c.data.Snapshot
	nowWall := c.clock.Now()
	nowMono := c.clock.Mono()

	if err := c.rpc.RestoreSessionOriginal(ctx, snap); err != nil {
		c.unreachable = !errors.Is(err, errInvalidSessionResponse)
		c.lastError = fmt.Sprintf("restore write failed: %v", err)
		c.logDedupError("restore", nowMono, "restore write failed: "+sanitizeError(err))
		c.emitAuditEvent(nowWall, "write_failed", "", "", "restore write failed: "+sanitizeError(err), nil, nil, nil)
		return &policyError{Status: http.StatusBadGateway, Code: "rpc_error", Message: c.lastError}
	}

	rb, err := c.rpc.GetPolicySession(ctx)
	if err != nil {
		c.unreachable = !errors.Is(err, errInvalidSessionResponse)
		c.lastError = fmt.Sprintf("restore readback failed: %v", err)
		c.logDedupError("restore", nowMono, "restore readback failed: "+sanitizeError(err))
		c.emitAuditEvent(nowWall, "readback_failed", "", "", "restore readback failed: "+sanitizeError(err), nil, nil, nil)
		return &policyError{Status: http.StatusBadGateway, Code: "rpc_error", Message: c.lastError}
	}
	c.unreachable = false
	c.lastSession = rb
	c.hasLastSession = true
	c.lastObservedAt = nowWall

	if rb.SpeedLimitUp != snap.SpeedLimitUp || rb.SpeedLimitUpEnabled != snap.SpeedLimitUpEnabled || rb.PeerLimitGlobal != snap.PeerLimitGlobal {
		c.lastError = fmt.Sprintf("restore readback mismatch: got speed=%d enabled=%v peers=%d, want speed=%d enabled=%v peers=%d",
			rb.SpeedLimitUp, rb.SpeedLimitUpEnabled, rb.PeerLimitGlobal,
			snap.SpeedLimitUp, snap.SpeedLimitUpEnabled, snap.PeerLimitGlobal)
		c.logDedupError("restore", nowMono, c.lastError)
		c.emitAuditEvent(nowWall, "readback_failed", "", "", c.lastError, nil, nil, nil)
		return &policyError{Status: http.StatusBadGateway, Code: "rpc_error", Message: c.lastError}
	}

	// Only after readback confirms exact original values do we clear snapshot and transition to off.
	offData := c.cloneStoreData()
	offData.Phase = PhaseOff
	offData.Snapshot = nil
	if err := c.persistPolicy(offData); err != nil {
		c.lastError = fmt.Sprintf("persist off phase failed: %v", err)
		return &policyError{Status: http.StatusInternalServerError, Code: "persistence_error", Message: c.lastError}
	}
	c.logDedupResolve("restore", nowMono, "restore")
	c.data = offData
	c.lastError = ""
	c.resetRuntimeCountersLocked()
	c.logInfo("phase restoring->off (restored speed=%d enabled=%v peers=%d)", snap.SpeedLimitUp, snap.SpeedLimitUpEnabled, snap.PeerLimitGlobal)
	c.emitAuditEvent(nowWall, "phase_change", string(PhaseRestoring), string(PhaseOff), "", nil, nil, map[string]any{
		"speed_limit_up":         snap.SpeedLimitUp,
		"speed_limit_up_enabled": snap.SpeedLimitUpEnabled,
		"peer_limit_global":      snap.PeerLimitGlobal,
	})
	return nil
}

func (c *PolicyController) tick(ctx context.Context) {
	defer c.publishView()
	if c.snapshotInvalid || c.targetMismatch {
		return
	}
	switch c.data.Phase {
	case PhaseRestoring:
		_ = c.attemptRestoreLocked(ctx)
	case PhaseEnabling:
		c.tickEnablingLocked(ctx)
	case PhaseActive:
		c.tickActiveLocked(ctx)
	}
}

func (c *PolicyController) tickEnablingLocked(ctx context.Context) {
	if c.data.Snapshot == nil || c.data.Snapshot.Validate() != nil {
		c.markSnapshotInvalid("enabling phase missing valid snapshot")
		c.emitAuditEvent(c.clock.Now(), "snapshot_invalid", "", "", "enabling phase missing valid snapshot", nil, nil, nil)
		return
	}
	nowWall := c.clock.Now()
	nowMono := c.clock.Mono()

	stats, err := c.rpc.GetSessionStats(ctx)
	if err != nil {
		c.unreachable = !errors.Is(err, errInvalidSessionResponse)
		c.lastError = fmt.Sprintf("session-stats failed: %v", err)
		if c.unreachable {
			if !c.prevUnreachable {
				c.prevUnreachable = true
				c.emitAuditEvent(nowWall, "unreachable_start", "", "", "session-stats unreachable: "+sanitizeError(err), nil, nil, nil)
			}
			c.logDedupError("unreachable", nowMono, "session-stats unreachable: "+sanitizeError(err))
		} else {
			c.logDedupError("session_stats", nowMono, sanitizeError(err))
		}
		return
	}
	c.ledger.RecordSample(stats, nowWall, nowMono)

	sess, err := c.rpc.GetPolicySession(ctx)
	if err != nil {
		c.unreachable = !errors.Is(err, errInvalidSessionResponse)
		c.lastError = fmt.Sprintf("session-get failed: %v", err)
		if c.unreachable {
			if !c.prevUnreachable {
				c.prevUnreachable = true
				c.emitAuditEvent(nowWall, "unreachable_start", "", "", "session-get unreachable: "+sanitizeError(err), nil, nil, nil)
			}
			c.logDedupError("unreachable", nowMono, "session-get unreachable: "+sanitizeError(err))
		} else {
			c.logDedupError("session_get", nowMono, sanitizeError(err))
		}
		return
	}
	c.unreachable = false
	if c.prevUnreachable {
		c.prevUnreachable = false
		c.emitAuditEvent(nowWall, "unreachable_end", "", "", "", nil, nil, nil)
	}
	c.logDedupResolve("unreachable", nowMono, "daemon connection")
	c.logDedupResolve("session_stats", nowMono, "session-stats")
	c.logDedupResolve("session_get", nowMono, "session-get")
	c.lastSession = sess
	c.hasLastSession = true
	c.lastObservedAt = nowWall

	eval := c.evaluateRulesLocked(nowWall)
	peers := eval.TargetPeerLimit
	c.daemonSpeedUncertain = true
	if err := c.rpc.SetSessionPolicy(ctx, PolicySessionWrite{
		SpeedLimitUp:    eval.TargetSpeedKBps,
		PeerLimitGlobal: &peers,
	}); err != nil {
		c.unreachable = !errors.Is(err, errInvalidSessionResponse)
		c.lastError = fmt.Sprintf("enabling write failed: %v", err)
		c.logDedupError("write_failed", nowMono, "enabling write failed: "+sanitizeError(err))
		c.emitAuditEvent(nowWall, "write_failed", "", "", "enabling write failed: "+sanitizeError(err), nil, nil, map[string]any{"target_kbps": eval.TargetSpeedKBps})
		return
	}
	rb, err := c.rpc.GetPolicySession(ctx)
	if err != nil {
		c.unreachable = !errors.Is(err, errInvalidSessionResponse)
		c.lastError = fmt.Sprintf("enabling readback failed: %v", err)
		c.logDedupError("readback_failed", nowMono, "enabling readback failed: "+sanitizeError(err))
		c.emitAuditEvent(nowWall, "readback_failed", "", "", "enabling readback failed: "+sanitizeError(err), nil, nil, map[string]any{"target_kbps": eval.TargetSpeedKBps})
		return
	}
	c.lastSession = rb
	c.hasLastSession = true
	c.lastObservedAt = nowWall
	if rb.SpeedLimitUp != eval.TargetSpeedKBps || !rb.SpeedLimitUpEnabled || rb.PeerLimitGlobal != peers {
		c.lastError = "enabling readback mismatch"
		c.logDedupError("readback_failed", nowMono, c.lastError)
		c.emitAuditEvent(nowWall, "readback_failed", "", "", c.lastError, nil, nil, map[string]any{
			"target_kbps":      eval.TargetSpeedKBps,
			"readback_kbps":    rb.SpeedLimitUp,
			"readback_enabled": rb.SpeedLimitUpEnabled,
		})
		return
	}
	activeData := c.cloneStoreData()
	activeData.Phase = PhaseActive
	if err := c.persistPolicy(activeData); err != nil {
		c.lastError = fmt.Sprintf("persist active phase failed: %v", err)
		return
	}
	c.data = activeData
	c.lastError = ""
	c.overridden = rb.AltSpeedEnabled
	c.prevOverridden = rb.AltSpeedEnabled
	c.altTimeWarning = rb.AltSpeedTimeEnabled && !rb.AltSpeedEnabled
	c.hasLastWritten = true
	c.daemonSpeedUncertain = false
	c.lastWrittenSpeed = eval.TargetSpeedKBps
	c.lastWrittenPeers = peers
	c.lastWrittenAt = nowWall
	c.lastWriteMono = nowMono
	c.hasHigherSince = false
	c.pendingStateChg = false
	c.hasHourlyLog = true
	c.lastHourlyLogMono = nowMono
	c.logDedupResolve("write_failed", nowMono, "session-set")
	c.logDedupResolve("readback_failed", nowMono, "readback")
	c.logInfo("limit updated old_kbps=%d new_kbps=%d layer=%s peers=%d", sess.SpeedLimitUp, eval.TargetSpeedKBps, eval.LimitingLayer, peers)
	c.logInfo("phase enabling->active (target_kbps=%d layer=%s overridden=%v)", eval.TargetSpeedKBps, eval.LimitingLayer, rb.AltSpeedEnabled)
	c.emitAuditEvent(nowWall, "phase_change", string(PhaseEnabling), string(PhaseActive), "", nil, nil, map[string]any{
		"target_kbps": eval.TargetSpeedKBps,
		"layer":       eval.LimitingLayer,
		"peers":       peers,
	})
	if rb.AltSpeedEnabled {
		c.logInfo("alt-speed override active (alt_speed_up=%d unlimited=%v)", rb.AltSpeedUp, rb.AltSpeedUp == 0)
		c.emitAuditEvent(nowWall, "override_start", "", "", "", nil, nil, map[string]any{
			"alt_speed_up": rb.AltSpeedUp,
			"unlimited":    rb.AltSpeedUp == 0,
		})
	}
	c.auditAcc.resetAll()
	c.auditAcc.setAnchor(nowWall, nowMono, rb, eval, c.data.Config, c.data.ThrottledMode, false)
	c.auditAcc.setStatsBaseline(stats, nowWall, nowMono)
	_ = c.persistLedger()
}

func (c *PolicyController) tickActiveLocked(ctx context.Context) {
	nowWall := c.clock.Now()
	nowMono := c.clock.Mono()
	wasUnreachable := c.unreachable

	// Step 1: session-stats -> update usage ledger.
	stats, err := c.rpc.GetSessionStats(ctx)
	if err != nil {
		if errors.Is(err, errInvalidSessionResponse) {
			c.lastError = err.Error()
			c.logDedupError("session_stats", nowMono, sanitizeError(err))
		} else {
			c.unreachable = true
			c.lastError = fmt.Sprintf("session-stats unreachable: %v", err)
			if !c.prevUnreachable {
				c.prevUnreachable = true
				c.emitAuditEvent(nowWall, "unreachable_start", "", "", "session-stats unreachable: "+sanitizeError(err), nil, nil, nil)
			}
			c.logDedupError("unreachable", nowMono, "session-stats unreachable: "+sanitizeError(err))
		}
		if rec := c.auditAcc.recordUnreachableSegment(nowWall, nowMono, c.data.Config, c.data.ThrottledMode); rec != nil {
			c.emitAuditRecord(rec)
		}
		c.overspeedAccum = 0
		c.ineffective = false
		return
	}
	c.logDedupResolve("session_stats", nowMono, "session-stats")
	sampleRes := c.ledger.RecordSample(stats, nowWall, nowMono)
	if sampleRes.DtSeconds > 0 {
		c.lastActualKBps = bpsToFlooredKBps(float64(sampleRes.DeltaBytes) / float64(sampleRes.DtSeconds))
	} else {
		c.lastActualKBps = 0
	}
	if sampleRes.SessionChanged {
		c.logInfo("daemon restart detected (session_count=%d delta_bytes=%d)", stats.CumulativeSessionCount, sampleRes.DeltaBytes)
	}

	// Step 2: session-get (strict 6 fields). Missing/mistyped field -> do NOT write and report error.
	sess, err := c.rpc.GetPolicySession(ctx)
	if err != nil {
		if errors.Is(err, errInvalidSessionResponse) {
			c.unreachable = false
			c.lastError = err.Error()
			c.logDedupError("session_get", nowMono, sanitizeError(err))
		} else {
			c.unreachable = true
			c.lastError = fmt.Sprintf("session-get unreachable: %v", err)
			if !c.prevUnreachable {
				c.prevUnreachable = true
				c.emitAuditEvent(nowWall, "unreachable_start", "", "", "session-get unreachable: "+sanitizeError(err), nil, nil, nil)
			}
			c.logDedupError("unreachable", nowMono, "session-get unreachable: "+sanitizeError(err))
		}
		if rec := c.auditAcc.recordUnreachableSegment(nowWall, nowMono, c.data.Config, c.data.ThrottledMode); rec != nil {
			c.emitAuditRecord(rec)
		}
		c.overspeedAccum = 0
		c.ineffective = false
		c.maybePersistLedgerLocked(nowMono, sampleRes.Significant)
		return
	}
	c.unreachable = false
	if c.prevUnreachable {
		c.prevUnreachable = false
		c.emitAuditEvent(nowWall, "unreachable_end", "", "", "", nil, nil, nil)
	}
	c.logDedupResolve("unreachable", nowMono, "daemon connection")
	c.logDedupResolve("session_get", nowMono, "session-get")
	c.lastSession = sess
	c.hasLastSession = true
	c.lastObservedAt = nowWall

	// Compute independent audit stats delta directly from raw SessionStats.
	auditObs := c.auditAcc.observeStats(stats, nowWall, nowMono)
	if auditObs.sessionChanged {
		c.emitAuditEvent(nowWall, "daemon_restart", "", "", "", nil, nil, map[string]any{
			"session_count": stats.CumulativeSessionCount,
			"delta_bytes":   auditObs.deltaBytes,
		})
	}

	// Step 3: Evaluate rules.
	eval := c.evaluateRulesLocked(nowWall)
	targetSpeed := eval.TargetSpeedKBps
	targetPeers := eval.TargetPeerLimit
	significant := sampleRes.Significant

	if eval.TriggerCooldown {
		c.ledger.StartCooldown(c.ledger.LogicalNow(nowWall), c.data.Config.Sustained.CooldownMinutes)
		significant = true
	}

	// Track state transitions (cooldown entry/exit, recovery week change).
	nowLogical := c.ledger.LogicalNow(nowWall)
	inCooldown := c.ledger.InCooldown(nowLogical)
	_, recWeek, recFactor, recFinished := c.ledger.CurrentRecovery(nowLogical)
	prevInCooldown := c.prevInCooldown
	prevRecWeek := c.prevRecoveryWeek
	stateSwitched := c.pendingStateChg || inCooldown != prevInCooldown || recWeek != prevRecWeek || recFinished
	c.prevInCooldown = inCooldown
	c.prevRecoveryWeek = recWeek
	if inCooldown && !prevInCooldown {
		c.logInfo("sustained cooldown started (%d min)", c.data.Config.Sustained.CooldownMinutes)
		c.emitAuditEvent(nowWall, "cooldown_start", "", "", "", nil, nil, map[string]any{"cooldown_minutes": c.data.Config.Sustained.CooldownMinutes})
	} else if !inCooldown && prevInCooldown {
		c.logInfo("sustained cooldown ended")
		c.emitAuditEvent(nowWall, "cooldown_end", "", "", "", nil, nil, nil)
	}
	if recFinished {
		significant = true
		c.logInfo("recovery completed (factor=1.00)")
		c.emitAuditEvent(nowWall, "recovery_end", "", "", "completed", nil, nil, map[string]any{"factor": 1.0})
	} else if recWeek > 0 && prevRecWeek > 0 && recWeek != prevRecWeek {
		c.logInfo("recovery week changed %d->%d (factor=%.2f)", prevRecWeek, recWeek, recFactor)
		c.emitAuditEvent(nowWall, "recovery_week_change", "", "", "", prevRecWeek, recWeek, map[string]any{"week": recWeek, "factor": recFactor})
	}

	// Step 4: Detect external modification of managed fields.
	externalModified := false
	if c.hasLastWritten {
		if sess.SpeedLimitUp != c.lastWrittenSpeed || !sess.SpeedLimitUpEnabled || sess.PeerLimitGlobal != c.lastWrittenPeers {
			externalModified = true
			detail := fmt.Sprintf("daemon managed fields changed externally (speed=%d enabled=%v peers=%d, expected=%d/true/%d)",
				sess.SpeedLimitUp, sess.SpeedLimitUpEnabled, sess.PeerLimitGlobal,
				c.lastWrittenSpeed, c.lastWrittenPeers)
			c.ledger.addEvent(nowWall, "external_modification", detail)
			c.logInfo("%s", detail)
			c.emitAuditEvent(nowWall, "external_modification", "", "", detail, nil, nil, map[string]any{
				"observed_speed_kbps": sess.SpeedLimitUp,
				"observed_enabled":    sess.SpeedLimitUpEnabled,
				"observed_peers":      sess.PeerLimitGlobal,
				"expected_speed_kbps": c.lastWrittenSpeed,
				"expected_peers":      c.lastWrittenPeers,
			})
			significant = true
		}
	}

	// Record audit sample segment using start-of-segment daemon readback (before any write).
	preWriteSess := sess
	if !c.auditAcc.anchor.valid {
		if auditObs.fromRestart && auditObs.deltaBytes > 0 {
			if rec := c.auditAcc.recordDowntimeAfterRestart(auditObs.prevWallUnix, nowWall, auditObs.deltaBytes, eval, c.data.Config, c.data.ThrottledMode); rec != nil {
				c.emitAuditRecord(rec)
			}
		}
	} else {
		c.auditAcc.recordSampleSegment(nowWall, nowMono, auditObs, preWriteSess, c.unrestrictedCnt)
	}

	// Step 5: Decide whether to write (D1 throttling rules based on last successful write).
	needWrite := false
	if !c.hasLastWritten || c.daemonSpeedUncertain || wasUnreachable || externalModified || targetPeers != c.lastWrittenPeers || stateSwitched {
		if !c.hasLastWritten || externalModified || sess.SpeedLimitUp != targetSpeed || !sess.SpeedLimitUpEnabled || sess.PeerLimitGlobal != targetPeers {
			needWrite = true
		}
		if targetSpeed <= c.lastWrittenSpeed {
			c.hasHigherSince = false
		}
	} else if targetSpeed < c.lastWrittenSpeed {
		// Speed decrease: immediate write.
		needWrite = true
		c.hasHigherSince = false
	} else if targetSpeed > c.lastWrittenSpeed {
		// Speed increase:
		// >= 10% and >= 60s since last write -> write.
		// < 10%: sustained higher for >= 10 minutes -> write.
		if !c.hasHigherSince {
			c.hasHigherSince = true
			c.higherSinceMono = nowMono
		}
		atLeast10Pct := 10*(targetSpeed-c.lastWrittenSpeed) >= c.lastWrittenSpeed
		if atLeast10Pct && (nowMono-c.lastWriteMono) >= defaultMinIncreaseInterval {
			needWrite = true
		} else if (nowMono - c.higherSinceMono) >= defaultSmallIncreaseHold {
			needWrite = true
		}
	} else {
		c.hasHigherSince = false
	}

	// Step 6: Write and readback confirm.
	if needWrite {
		oldSpeed := sess.SpeedLimitUp
		if c.hasLastWritten {
			oldSpeed = c.lastWrittenSpeed
		}
		peers := targetPeers
		c.daemonSpeedUncertain = true
		if err := c.rpc.SetSessionPolicy(ctx, PolicySessionWrite{
			SpeedLimitUp:    targetSpeed,
			PeerLimitGlobal: &peers,
		}); err != nil {
			if !errors.Is(err, errInvalidSessionResponse) {
				c.unreachable = true
				if !c.prevUnreachable {
					c.prevUnreachable = true
					c.emitAuditEvent(nowWall, "unreachable_start", "", "", "session-set unreachable: "+sanitizeError(err), nil, nil, nil)
				}
			}
			c.lastError = fmt.Sprintf("session-set failed: %v", err)
			c.auditAcc.noteWrite(nowWall, true)
			if rec := c.auditAcc.maybeFlush(); rec != nil {
				c.emitAuditRecord(rec)
			}
			c.auditAcc.setAnchor(nowWall, nowMono, sess, eval, c.data.Config, c.data.ThrottledMode, c.unreachable)
			c.logDedupError("write_failed", nowMono, "session-set failed: "+sanitizeError(err))
			c.emitAuditEvent(nowWall, "write_failed", "", "", "session-set failed: "+sanitizeError(err), nil, nil, map[string]any{"target_kbps": targetSpeed})
			c.maybePersistLedgerLocked(nowMono, significant)
			return
		}
		rb, err := c.rpc.GetPolicySession(ctx)
		if err != nil {
			if !errors.Is(err, errInvalidSessionResponse) {
				c.unreachable = true
				if !c.prevUnreachable {
					c.prevUnreachable = true
					c.emitAuditEvent(nowWall, "unreachable_start", "", "", "readback unreachable: "+sanitizeError(err), nil, nil, nil)
				}
			}
			c.lastError = fmt.Sprintf("readback failed: %v", err)
			c.auditAcc.noteWrite(nowWall, true)
			if rec := c.auditAcc.maybeFlush(); rec != nil {
				c.emitAuditRecord(rec)
			}
			c.auditAcc.setAnchor(nowWall, nowMono, sess, eval, c.data.Config, c.data.ThrottledMode, c.unreachable)
			c.logDedupError("readback_failed", nowMono, "readback failed: "+sanitizeError(err))
			c.emitAuditEvent(nowWall, "readback_failed", "", "", "readback failed: "+sanitizeError(err), nil, nil, map[string]any{"target_kbps": targetSpeed})
			c.maybePersistLedgerLocked(nowMono, significant)
			return
		}
		c.lastSession = rb
		c.hasLastSession = true
		c.lastObservedAt = nowWall
		if rb.SpeedLimitUp != targetSpeed || !rb.SpeedLimitUpEnabled || rb.PeerLimitGlobal != peers {
			c.lastError = fmt.Sprintf("readback mismatch: got speed=%d enabled=%v peers=%d, want %d/true/%d",
				rb.SpeedLimitUp, rb.SpeedLimitUpEnabled, rb.PeerLimitGlobal, targetSpeed, peers)
			c.auditAcc.noteWrite(nowWall, true)
			if rec := c.auditAcc.maybeFlush(); rec != nil {
				c.emitAuditRecord(rec)
			}
			// Anchor uses actual daemon readback rb so subsequent audit segments reflect reality.
			c.auditAcc.setAnchor(nowWall, nowMono, rb, eval, c.data.Config, c.data.ThrottledMode, false)
			c.logDedupError("readback_failed", nowMono, c.lastError)
			c.emitAuditEvent(nowWall, "readback_failed", "", "", c.lastError, nil, nil, map[string]any{
				"target_kbps":      targetSpeed,
				"readback_kbps":    rb.SpeedLimitUp,
				"readback_enabled": rb.SpeedLimitUpEnabled,
			})
			c.maybePersistLedgerLocked(nowMono, significant)
			return
		}
		sess = rb
		c.hasLastWritten = true
		c.daemonSpeedUncertain = false
		c.lastWrittenSpeed = targetSpeed
		c.lastWrittenPeers = peers
		c.lastWrittenAt = nowWall
		c.lastWriteMono = nowMono
		c.hasHigherSince = false
		c.pendingStateChg = false
		c.lastError = ""
		c.auditAcc.noteWrite(nowWall, false)
		c.logDedupResolve("write_failed", nowMono, "session-set")
		c.logDedupResolve("readback_failed", nowMono, "readback")
		c.logInfo("limit updated old_kbps=%d new_kbps=%d layer=%s peers=%d", oldSpeed, targetSpeed, eval.LimitingLayer, peers)
	} else {
		c.daemonSpeedUncertain = false
		c.pendingStateChg = false
		c.lastError = ""
		c.logDedupResolve("write_failed", nowMono, "session-set")
		c.logDedupResolve("readback_failed", nowMono, "readback")
	}

	// Step 7: Effective override status & ineffective detection (D7).
	c.overridden = sess.AltSpeedEnabled
	c.altTimeWarning = sess.AltSpeedTimeEnabled && !sess.AltSpeedEnabled
	if c.overridden != c.prevOverridden {
		c.prevOverridden = c.overridden
		if c.overridden {
			c.logInfo("alt-speed override active (alt_speed_up=%d unlimited=%v)", sess.AltSpeedUp, sess.AltSpeedUp == 0)
			c.emitAuditEvent(nowWall, "override_start", "", "", "", nil, nil, map[string]any{
				"alt_speed_up": sess.AltSpeedUp,
				"unlimited":    sess.AltSpeedUp == 0,
			})
		} else {
			c.logInfo("alt-speed override cleared")
			c.emitAuditEvent(nowWall, "override_end", "", "", "", nil, nil, nil)
		}
	}

	if c.overridden || c.unreachable || !sampleRes.Continuous || sampleRes.DtSeconds <= 0 {
		c.overspeedAccum = 0
		c.ineffective = false
	} else {
		// Compare measured speed against current effective policy limit.
		effLimitKBps := sess.SpeedLimitUp
		if !sess.SpeedLimitUpEnabled || effLimitKBps <= 0 {
			c.overspeedAccum = 0
			c.ineffective = false
		} else {
			actualBps := float64(sampleRes.DeltaBytes) / float64(sampleRes.DtSeconds)
			limitBps := float64(effLimitKBps) * 1000.0
			if actualBps > ineffectiveSpeedRatio*limitBps {
				c.overspeedAccum += time.Duration(sampleRes.DtSeconds) * time.Second
				c.ineffective = c.overspeedAccum >= defaultIneffectiveWindow
			} else {
				c.overspeedAccum = 0
				c.ineffective = false
			}
		}
	}

	// Step 8: Every 10 minutes count honorsSessionLimits=false torrents.
	c.maybeCountUnrestrictedLocked(ctx, nowMono)
	c.auditAcc.noteUnrestricted(c.unrestrictedCnt)

	// Flush 5-minute audit interval if complete, then anchor next segment to daemon readback.
	if rec := c.auditAcc.maybeFlush(); rec != nil {
		c.emitAuditRecord(rec)
	}
	c.auditAcc.setAnchor(nowWall, nowMono, sess, eval, c.data.Config, c.data.ThrottledMode, false)

	// Emit hourly normal-log summary (D11).
	if !c.hasHourlyLog {
		c.hasHourlyLog = true
		c.lastHourlyLogMono = nowMono
	} else if nowMono-c.lastHourlyLogMono >= defaultHourlySummaryInt {
		c.lastHourlyLogMono = nowMono
		var est1h, est24h, est30d float64
		if eval.HourlyWindow != nil {
			est1h = float64(eval.HourlyWindow.EstimatedBytes) / 1e9
		} else {
			est1h = float64(estimatedBytesInt64(c.ledger.WindowRawBytes(nowLogical, hourWindowSeconds))) / 1e9
		}
		if eval.DailyWindow != nil {
			est24h = float64(eval.DailyWindow.EstimatedBytes) / 1e9
		} else {
			est24h = float64(estimatedBytesInt64(c.ledger.WindowRawBytes(nowLogical, dayWindowSeconds))) / 1e9
		}
		if eval.MonthlyWindow != nil {
			est30d = float64(eval.MonthlyWindow.EstimatedBytes) / 1e9
		} else {
			est30d = float64(estimatedBytesInt64(c.ledger.WindowRawBytes(nowLogical, monthWindowSeconds))) / 1e9
		}
		effKBps := sess.SpeedLimitUp
		if sess.AltSpeedEnabled {
			effKBps = sess.AltSpeedUp
		} else if !sess.SpeedLimitUpEnabled {
			effKBps = 0
		}
		c.logInfo("hourly summary 1h=%.2fGB 24h=%.2fGB 30d=%.2fGB target_kbps=%d effective_kbps=%d layer=%s overridden=%v",
			est1h, est24h, est30d, eval.TargetSpeedKBps, effKBps, eval.LimitingLayer, c.overridden)
	}

	// Step 9: Persist ledger every 5 minutes or on significant state change.
	c.maybePersistLedgerLocked(nowMono, significant)
}

func (c *PolicyController) evaluateRulesLocked(nowWall time.Time) RuleEvalOutput {
	nowLogical := c.ledger.LogicalNow(nowWall)
	inRec, _, recFactor, _ := c.ledger.CurrentRecovery(nowLogical)
	mdFactor, mdHalved, mdChanged := c.ledger.EvaluateMultiDay(c.data.Config, nowWall, inRec)
	if mdChanged {
		// Ensure multi-day decision persists immediately on calendar day boundary.
		_ = c.persistLedger()
	}
	todayKey := nowWall.Format("2006-01-02")
	if mdHalved && (!c.prevMultiDayHalved || c.prevMultiDayDate != todayKey) {
		c.prevMultiDayHalved = true
		c.prevMultiDayDate = todayKey
		c.logInfo("multi-day halving active date=%s factor=%.2f", todayKey, mdFactor)
		c.emitAuditEvent(nowWall, "multi_day_halved", "", "", "", nil, nil, map[string]any{
			"date":   todayKey,
			"factor": mdFactor,
		})
	} else if !mdHalved && c.prevMultiDayHalved {
		c.prevMultiDayHalved = false
		c.prevMultiDayDate = todayKey
	}
	resetFactor, _ := c.ledger.LedgerResetFactor(nowLogical)

	var periodRaw int64
	if _, startWall, _, ok := FindPeriodSlot(c.data.Config, nowWall); ok {
		periodRaw = c.ledger.PeriodRawBytes(nowLogical, nowWall, startWall)
	}
	hourlyRaw := c.ledger.WindowRawBytes(nowLogical, hourWindowSeconds)
	dailyRaw := c.ledger.WindowRawBytes(nowLogical, dayWindowSeconds)
	monthlyRaw := c.ledger.WindowRawBytes(nowLogical, monthWindowSeconds)

	burstSlots, dailyHighSlots := c.ledger.SustainedHighSpeedCounts(
		nowLogical,
		c.data.Config.Sustained.HighSpeedKBps,
		c.data.Config.Sustained.WindowMinutes/5,
	)

	var origPeers int
	hasOrigPeers := false
	if c.data.Snapshot != nil {
		origPeers = c.data.Snapshot.PeerLimitGlobal
		hasOrigPeers = true
	}

	eval := EvaluateRules(RuleEvalInput{
		Config:               c.data.Config,
		ThrottledMode:        c.data.ThrottledMode,
		NowWall:              nowWall,
		NowLogical:           nowLogical,
		PeriodRawBytes:       periodRaw,
		HourlyRawBytes:       hourlyRaw,
		DailyRawBytes:        dailyRaw,
		MonthlyRawBytes:      monthlyRaw,
		SustainedHighSlots:   burstSlots,
		DailyHighSlots:       dailyHighSlots,
		InCooldown:           c.ledger.InCooldown(nowLogical),
		MultiDayFactor:       mdFactor,
		LedgerResetFactor:    resetFactor,
		RecoveryFactor:       recFactor,
		OriginalPeerLimit:    origPeers,
		HasOriginalPeerLimit: hasOrigPeers,
	})
	c.lastEval = eval
	c.hasLastEval = true
	c.lastTargetSpeed = eval.TargetSpeedKBps
	c.lastTargetPeers = eval.TargetPeerLimit
	c.lastLimiting = eval.LimitingLayer
	c.lastAtFloor = eval.AtFloor
	return eval
}

func (c *PolicyController) maybeCountUnrestrictedLocked(ctx context.Context, nowMono time.Duration) {
	if c.hasHonorCheck && (nowMono-c.lastHonorMono) < c.honorCheckInterval {
		return
	}
	n, err := c.rpc.CountUnrestrictedTorrents(ctx)
	if err != nil {
		return
	}
	c.unrestrictedCnt = n
	c.hasHonorCheck = true
	c.lastHonorMono = nowMono
}

func (c *PolicyController) maybePersistLedgerLocked(nowMono time.Duration, force bool) {
	if !c.ledger.dirty && !force {
		return
	}
	if force || !c.hasLedgerSaved || (nowMono-c.lastLedgerSaveM) >= c.ledgerSaveInterval {
		if err := c.persistLedger(); err != nil {
			c.logDedupError("ledger_persist", nowMono, "persist ledger failed: "+sanitizeError(err))
		} else {
			c.logDedupResolve("ledger_persist", nowMono, "ledger persist")
		}
	}
}

func (c *PolicyController) resetRuntimeCountersLocked() {
	c.unreachable = false
	c.overridden = false
	c.ineffective = false
	c.altTimeWarning = false
	c.hasLastWritten = false
	c.daemonSpeedUncertain = false
	c.lastWrittenSpeed = 0
	c.lastWrittenPeers = 0
	c.lastWrittenAt = time.Time{}
	c.hasHigherSince = false
	c.lastTargetSpeed = 0
	c.lastTargetPeers = 0
	c.lastLimiting = ""
	c.lastAtFloor = false
	c.lastEval = RuleEvalOutput{}
	c.hasLastEval = false
	c.lastActualKBps = 0
	c.unrestrictedCnt = 0
	c.hasHonorCheck = false
	c.overspeedAccum = 0
	c.prevInCooldown = false
	c.prevRecoveryWeek = 0
	c.prevOverridden = false
	c.prevUnreachable = false
	c.pendingStateChg = false
	c.hasHourlyLog = false
	c.errDeduper.ClearAll()
	c.auditAcc.resetAll()
}

func (c *PolicyController) cloneStoreData() PolicyStoreData {
	cp := c.data
	cp.Config = ClonePolicyConfig(c.data.Config)
	if c.data.Snapshot != nil {
		s := *c.data.Snapshot
		cp.Snapshot = &s
	}
	return cp
}

func (c *PolicyController) buildResponseLocked() PolicyResponse {
	nowWall := c.clock.Now()
	nowLogical := c.ledger.LogicalNow(nowWall)

	inRec, recWeek, recFactor, _ := c.ledger.CurrentRecovery(nowLogical)
	_, resetActive := c.ledger.LedgerResetFactor(nowLogical)

	// Determine status strictly by D7 priority:
	// snapshot_invalid / target_mismatch > unreachable > overridden > ineffective > ledger_reset > normal.
	status := string(c.data.Phase)
	if c.data.Phase == PhaseActive {
		status = "ok"
	}
	switch {
	case c.snapshotInvalid:
		status = "snapshot_invalid"
	case c.targetMismatch:
		status = "target_mismatch"
	case c.unreachable && c.data.Phase != PhaseOff:
		status = "unreachable"
	case c.overridden && (c.data.Phase == PhaseActive || c.data.Phase == PhaseEnabling):
		status = "overridden"
	case c.ineffective && c.data.Phase == PhaseActive:
		status = "ineffective"
	case resetActive:
		status = "ledger_reset"
	}

	warnings := make([]string, 0, 5)
	if resetActive {
		warnings = append(warnings, "ledger_reset")
	}
	if c.altTimeWarning && c.data.Phase == PhaseActive {
		warnings = append(warnings, "alt_speed_time_enabled")
	}
	if c.unrestrictedCnt > 0 && c.data.Phase == PhaseActive {
		warnings = append(warnings, "unrestricted_torrents")
	}
	if c.auditWriteFailed {
		warnings = append(warnings, "audit_write_failed")
	}

	// Effective speed/source from latest observed session.
	effSpeed := 0
	effUnlimited := false
	effSource := ""
	if c.hasLastSession {
		if c.lastSession.AltSpeedEnabled {
			effSource = "alt_speed"
			effSpeed = c.lastSession.AltSpeedUp
			effUnlimited = c.lastSession.AltSpeedUp == 0
		} else if c.lastSession.SpeedLimitUpEnabled && c.lastSession.SpeedLimitUp > 0 {
			if c.data.Phase == PhaseActive || c.data.Phase == PhaseEnabling {
				effSource = "policy"
			} else {
				effSource = "normal"
			}
			effSpeed = c.lastSession.SpeedLimitUp
			effUnlimited = false
		} else {
			effSource = "normal"
			effSpeed = 0
			effUnlimited = true
		}
	}

	eval := c.lastEval
	if !c.hasLastEval {
		// Compute a read-only preview of window stats without mutating ledger.
		mdFactor := 1.0
		if c.data.Config.Daily.Enabled && c.data.Config.MultiDay.Enabled && !inRec && c.ledger.multiDayHalved && c.ledger.multiDayEvalDate == nowWall.Format("2006-01-02") {
			mdFactor = c.ledger.multiDayFactor
		}
		rf := 1.0
		if resetActive {
			rf = ledgerResetFactor
		}
		var periodRaw int64
		if _, startWall, _, ok := FindPeriodSlot(c.data.Config, nowWall); ok {
			periodRaw = c.ledger.PeriodRawBytes(nowLogical, nowWall, startWall)
		}
		eval = EvaluateRules(RuleEvalInput{
			Config:            c.data.Config,
			ThrottledMode:     c.data.ThrottledMode,
			NowWall:           nowWall,
			NowLogical:        nowLogical,
			PeriodRawBytes:    periodRaw,
			HourlyRawBytes:    c.ledger.WindowRawBytes(nowLogical, hourWindowSeconds),
			DailyRawBytes:     c.ledger.WindowRawBytes(nowLogical, dayWindowSeconds),
			MonthlyRawBytes:   c.ledger.WindowRawBytes(nowLogical, monthWindowSeconds),
			InCooldown:        c.ledger.InCooldown(nowLogical),
			MultiDayFactor:    mdFactor,
			LedgerResetFactor: rf,
			RecoveryFactor:    recFactor,
		})
	}

	targetSpeed := c.lastTargetSpeed
	targetPeers := c.lastTargetPeers
	limitingLayer := c.lastLimiting
	atFloor := c.lastAtFloor
	if c.data.Phase == PhaseOff {
		targetSpeed = 0
		targetPeers = 0
		limitingLayer = ""
		atFloor = false
	}

	rt := PolicyRuntimeView{
		TargetSpeedKBps:      targetSpeed,
		TargetPeerLimit:      targetPeers,
		LimitingLayer:        limitingLayer,
		AtFloor:              atFloor,
		EffectiveSpeedKBps:   effSpeed,
		EffectiveUnlimited:   effUnlimited,
		EffectiveSource:      effSource,
		LastWrittenSpeedKBps: c.lastWrittenSpeed,
		LastWrittenPeerLimit: c.lastWrittenPeers,
		ActualSpeedKBps:      c.lastActualKBps,
		UnrestrictedTorrents: c.unrestrictedCnt,
		MultiDayHalved:       c.ledger.multiDayHalved && c.ledger.multiDayEvalDate == nowWall.Format("2006-01-02") && c.data.Config.Daily.Enabled && c.data.Config.MultiDay.Enabled && !inRec,
		DayBudgetFactor:      eval.DayBudgetFactor,
		MonthBudgetFactor:    eval.MonthBudgetFactor,
		LedgerReset:          resetActive,
		LastError:            c.lastError,
	}
	if !c.lastObservedAt.IsZero() {
		rt.ObservedAt = c.lastObservedAt.UTC().Format(time.RFC3339)
	}
	if !c.lastWrittenAt.IsZero() {
		rt.LastWrittenAt = c.lastWrittenAt.UTC().Format(time.RFC3339)
	}
	if c.ledger.InCooldown(nowLogical) {
		rem := time.Duration(c.ledger.cooldownUntilLogical-nowLogical) * time.Second
		rt.CooldownUntil = nowWall.Add(rem).UTC().Format(time.RFC3339)
	}
	if resetActive {
		rem := time.Duration(c.ledger.ledgerResetUntilLogical-nowLogical) * time.Second
		rt.LedgerResetUntil = nowWall.Add(rem).UTC().Format(time.RFC3339)
	}

	recView := PolicyRecoveryView{
		Active: inRec,
		Week:   recWeek,
		Factor: recFactor,
	}
	if inRec && c.ledger.recoveryStartUnix > 0 {
		started := time.Unix(c.ledger.recoveryStartUnix, 0).UTC()
		recView.StartedAt = started.Format(time.RFC3339)
		rem := time.Duration(2*recoveryWeekSeconds-(nowLogical-c.ledger.recoveryStartLogical)) * time.Second
		if rem < 0 {
			rem = 0
		}
		recView.EndsAt = nowWall.Add(rem).UTC().Format(time.RFC3339)
	}

	var origSnap *OriginalSessionSnapshot
	if c.data.Snapshot != nil {
		cp := *c.data.Snapshot
		origSnap = &cp
	}

	return PolicyResponse{
		Enabled:          c.data.Phase == PhaseActive || c.data.Phase == PhaseEnabling,
		Phase:            c.data.Phase,
		Status:           status,
		ThrottledMode:    c.data.ThrottledMode,
		Config:           ClonePolicyConfig(c.data.Config),
		Runtime:          rt,
		Windows:          PolicyWindowsView{Period: eval.PeriodWindow, Hourly: eval.HourlyWindow, Daily: eval.DailyWindow, Monthly: eval.MonthlyWindow},
		Recovery:         recView,
		OriginalSnapshot: origSnap,
		Warnings:         warnings,
	}
}

func (c *PolicyController) publishView() {
	nowWall := c.clock.Now()
	c.syncHistoryCacheLocked(nowWall)
	resp := c.buildResponseLocked()
	c.view.Store(&policySnapshotBundle{
		response: resp,
	})
}
