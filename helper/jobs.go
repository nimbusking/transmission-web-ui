package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	stagingSuffix = ".twui-partial"

	maxBatchSize          = 200
	minSpaceMargin        = int64(256 << 20) // 256 MiB
	defaultRetainAge      = 30 * 24 * time.Hour
	defaultRetainMax      = 200
	defaultBatchPageLimit = 20
	maxBatchPageLimit     = 100
	progressSaveEvery     = 2 * time.Second
)

// Job phases (D7).
const (
	phaseQueued           = "queued"
	phasePreflight        = "preflight"
	phaseCopying          = "copying"
	phasePublishing       = "publishing"
	phaseSwitching        = "switching"
	phaseVerifying        = "verifying"
	phaseStarting         = "starting"
	phaseCleaning         = "cleaning"
	phaseDone             = "done"
	phaseDoneWithWarnings = "done_with_warnings"
	phaseFailed           = "failed"
	phaseCancelled        = "cancelled"
	phaseReview           = "needs_review"
)

// Preflight routes (D5).
const (
	routeHelper       = "helper"
	routeNativeSameFS = "native_same_fs"
	routeUnsupported  = "unsupported"
)

// Preflight reason codes (D5).
const (
	reasonDisabled           = "disabled"
	reasonIncomplete         = "incomplete"
	reasonPartialSelection   = "partial_selection"
	reasonError              = "error"
	reasonChecking           = "checking"
	reasonSourceOutsideRoots = "source_outside_roots"
	reasonTargetOutsideRoots = "target_outside_roots"
	reasonRootUnavailable    = "root_unavailable"
	reasonTargetExists       = "target_exists"
	reasonNoSpace            = "no_space"
	reasonMissingFiles       = "missing_files"
	reasonAlreadyThere       = "already_there"
	reasonBusy               = "busy"
)

var (
	errJobNotFound    = errors.New("no such job")
	errCannotCancel   = errors.New("job cannot be cancelled in its current phase")
	errCannotAck      = errors.New("job does not require acknowledgement")
	errBatchTooLarge  = fmt.Errorf("batch exceeds maximum of %d items", maxBatchSize)
	errInvalidRequest = errors.New("invalid request")
)

// submitError carries a specific error code and HTTP status for batch submission rejections.
type submitError struct {
	Status  int
	Code    string
	Message string
}

func (e *submitError) Error() string { return e.Message }

func terminal(phase string) bool {
	switch phase {
	case phaseDone, phaseDoneWithWarnings, phaseFailed, phaseCancelled, phaseReview:
		return true
	default:
		return false
	}
}

func cancellable(phase string) bool {
	return phase == phaseQueued || phase == phasePreflight || phase == phaseCopying
}

func isAbnormalPhase(phase string) bool {
	return phase == phaseFailed || phase == phaseReview || phase == phaseDoneWithWarnings
}

func needsAttention(j *Job) bool {
	return isAbnormalPhase(j.Phase) && j.AcknowledgedAt == nil
}

func jobFinishTime(j *Job) time.Time {
	if !j.UpdatedAt.IsZero() {
		return j.UpdatedAt
	}
	return j.CreatedAt
}

func normalizeHash(h string) string {
	return strings.ToLower(strings.TrimSpace(h))
}

func validateHash(h string) (string, error) {
	nh := normalizeHash(h)
	b, err := hex.DecodeString(nh)
	if err != nil || len(b) != 20 {
		return "", fmt.Errorf("%w: hash %q must be a 40-character hex info hash", errInvalidRequest, h)
	}
	return nh, nil
}

func requiredSpace(total int64) int64 {
	margin := total / 100
	if margin < minSpaceMargin {
		margin = minSpaceMargin
	}
	return total + margin
}

type FileItem struct {
	Rel    string `json:"rel"`
	Size   int64  `json:"size"`
	Done   bool   `json:"done"`
	SHA256 string `json:"sha256,omitempty"`
}

type Event struct {
	At  time.Time `json:"at"`
	Msg string    `json:"msg"`
}

type Job struct {
	ID             string        `json:"id"`
	BatchID        string        `json:"batch_id,omitempty"`
	RequestID      string        `json:"request_id,omitempty"`
	Hash           string        `json:"hash"`
	Name           string        `json:"name"`
	SourceDir      string        `json:"source_dir"`
	TargetDir      string        `json:"target_dir"`
	Verify         bool          `json:"verify"`
	DeleteSource   bool          `json:"delete_source"`
	Phase          string        `json:"phase"`
	Error          string        `json:"error,omitempty"`
	Warnings       []string      `json:"warnings,omitempty"`
	ResidualFiles  []string      `json:"residual_files,omitempty"`
	Readback       string        `json:"readback,omitempty"`
	Tops           []string      `json:"tops,omitempty"`
	Files          []FileItem    `json:"files,omitempty"`
	TotalBytes     int64         `json:"total_bytes"`
	CopiedBytes    int64         `json:"copied_bytes"`
	SpeedBps       int64         `json:"speed_bps,omitempty"`
	ETASeconds     int64         `json:"eta_seconds,omitempty"`
	CopyStarted    *time.Time    `json:"copy_started,omitempty"`
	CopyFinished   *time.Time    `json:"copy_finished,omitempty"`
	MtimeNotKept   int           `json:"mtime_not_kept,omitempty"`
	SwitchSeen     bool          `json:"switch_seen"`
	WasRunning     bool          `json:"was_running"`
	StoppedAt      *time.Time    `json:"stopped_at,omitempty"`
	DowntimeMs     int64         `json:"downtime_ms,omitempty"`
	Latency        *LatencyStats `json:"rpc_latency,omitempty"`
	Events         []Event       `json:"events"`
	CreatedAt      time.Time     `json:"created_at"`
	UpdatedAt      time.Time     `json:"updated_at"`
	AcknowledgedAt *time.Time    `json:"acknowledged_at,omitempty"`

	cancelRequested bool
}

// JobSummary is the compact view returned by GET /relocations (omits per-file details).
type JobSummary struct {
	ID             string     `json:"id"`
	BatchID        string     `json:"batch_id,omitempty"`
	Hash           string     `json:"hash"`
	Name           string     `json:"name"`
	SourceDir      string     `json:"source_dir"`
	TargetDir      string     `json:"target_dir"`
	Verify         bool       `json:"verify"`
	DeleteSource   bool       `json:"delete_source"`
	Phase          string     `json:"phase"`
	Error          string     `json:"error,omitempty"`
	Warnings       []string   `json:"warnings,omitempty"`
	ResidualFiles  []string   `json:"residual_files,omitempty"`
	Readback       string     `json:"readback,omitempty"`
	TotalBytes     int64      `json:"total_bytes"`
	CopiedBytes    int64      `json:"copied_bytes"`
	SpeedBps       int64      `json:"speed_bps,omitempty"`
	ETASeconds     int64      `json:"eta_seconds,omitempty"`
	MtimeNotKept   int        `json:"mtime_not_kept,omitempty"`
	CopyStarted    *time.Time `json:"copy_started,omitempty"`
	CopyFinished   *time.Time `json:"copy_finished,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	AcknowledgedAt *time.Time `json:"acknowledged_at,omitempty"`
}

func copyTimePtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}

func toJobSummary(j *Job) JobSummary {
	s := JobSummary{
		ID:             j.ID,
		BatchID:        j.BatchID,
		Hash:           j.Hash,
		Name:           j.Name,
		SourceDir:      j.SourceDir,
		TargetDir:      j.TargetDir,
		Verify:         j.Verify,
		DeleteSource:   j.DeleteSource,
		Phase:          j.Phase,
		Error:          j.Error,
		Readback:       j.Readback,
		TotalBytes:     j.TotalBytes,
		CopiedBytes:    j.CopiedBytes,
		SpeedBps:       j.SpeedBps,
		ETASeconds:     j.ETASeconds,
		MtimeNotKept:   j.MtimeNotKept,
		CopyStarted:    copyTimePtr(j.CopyStarted),
		CopyFinished:   copyTimePtr(j.CopyFinished),
		CreatedAt:      j.CreatedAt,
		UpdatedAt:      j.UpdatedAt,
		AcknowledgedAt: copyTimePtr(j.AcknowledgedAt),
	}
	if len(j.Warnings) > 0 {
		s.Warnings = append([]string(nil), j.Warnings...)
	}
	if len(j.ResidualFiles) > 0 {
		s.ResidualFiles = append([]string(nil), j.ResidualFiles...)
	}
	return s
}

type BatchCounts struct {
	Done             int `json:"done"`
	DoneWithWarnings int `json:"done_with_warnings"`
	Failed           int `json:"failed"`
	Cancelled        int `json:"cancelled"`
	NeedsReview      int `json:"needs_review"`
}

type BatchSummary struct {
	BatchID    string       `json:"batch_id"`
	TargetDir  string       `json:"target_dir"`
	CreatedAt  time.Time    `json:"created_at"`
	FinishedAt time.Time    `json:"finished_at"`
	TotalBytes int64        `json:"total_bytes"`
	Counts     BatchCounts  `json:"counts"`
	Jobs       []JobSummary `json:"jobs"`
}

type BatchListResponse struct {
	Batches    []BatchSummary `json:"batches"`
	NextBefore string         `json:"next_before"`
}

func encodeBatchCursor(finishedAt time.Time, batchID string) string {
	raw := fmt.Sprintf("%d:%s", finishedAt.UTC().UnixNano(), batchID)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeBatchCursor(cursor string) (int64, string, error) {
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return 0, "", fmt.Errorf("%w: invalid before cursor", errInvalidRequest)
	}
	s := string(b)
	idx := strings.IndexByte(s, ':')
	if idx <= 0 || idx == len(s)-1 {
		return 0, "", fmt.Errorf("%w: invalid before cursor", errInvalidRequest)
	}
	ns, err := strconv.ParseInt(s[:idx], 10, 64)
	if err != nil {
		return 0, "", fmt.Errorf("%w: invalid before cursor", errInvalidRequest)
	}
	return ns, s[idx+1:], nil
}

type PreflightItem struct {
	Hash   string `json:"hash"`
	Name   string `json:"name"`
	Route  string `json:"route"`
	Reason string `json:"reason,omitempty"`
	Bytes  int64  `json:"bytes"`

	// Internal fields populated for helper-eligible items (not serialized).
	sourceDir string
	targetDir string
	files     []FileItem
	tops      []string
}

type PreflightSummary struct {
	Total        int   `json:"total"`
	Helper       int   `json:"helper"`
	NativeSameFS int   `json:"native_same_fs"`
	Unsupported  int   `json:"unsupported"`
	HelperBytes  int64 `json:"helper_bytes"`
}

type PreflightResult struct {
	Target          string           `json:"target"`
	TargetFreeBytes *int64           `json:"target_free_bytes,omitempty"`
	TotalBytes      int64            `json:"total_bytes"`
	HelperBytes     int64            `json:"helper_bytes"`
	Summary         PreflightSummary `json:"summary"`
	Items           []PreflightItem  `json:"items"`
}

type BatchRequest struct {
	Hashes       []string `json:"hashes"`
	Target       string   `json:"target"`
	Verify       bool     `json:"verify"`
	DeleteSource *bool    `json:"delete_source,omitempty"`
	RequestID    string   `json:"request_id,omitempty"`
}

type BatchRejected struct {
	Hash   string `json:"hash"`
	Route  string `json:"route"`
	Reason string `json:"reason,omitempty"`
}

type BatchResponse struct {
	BatchID   string          `json:"batch_id"`
	RequestID string          `json:"request_id,omitempty"`
	Jobs      []JobSummary    `json:"jobs"`
	Rejected  []BatchRejected `json:"rejected,omitempty"`
}

type batchRecord struct {
	BatchID   string          `json:"batch_id"`
	RequestID string          `json:"request_id"`
	JobIDs    []string        `json:"job_ids"`
	Rejected  []BatchRejected `json:"rejected,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
}

type JobStore struct {
	dir      string
	rpc      *RPC
	roots    *Roots
	settings *SettingsStore

	// Configurable timings, hooks, and retention for deterministic tests.
	retentionMaxAge     time.Duration
	retentionMaxCount   int
	pollInterval        time.Duration
	postStartCheckDelay time.Duration
	latencyInterval     time.Duration
	nowFunc             func() time.Time
	removeFileFunc      func(string) error
	onQueuedStep        func(context.Context, *Job)

	submitMu sync.Mutex // serializes SubmitBatch for request_id idempotency

	mu           sync.Mutex
	jobs         map[string]*Job
	batches      map[string]*batchRecord // keyed by request_id
	queue        []string
	wake         chan struct{}
	activeID     string
	activeCancel context.CancelFunc
	activeDone   chan struct{}
	wg           sync.WaitGroup
}

func newJobStore(dir string, rpc *RPC, roots *Roots, settings *SettingsStore) (*JobStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &JobStore{
		dir:                 dir,
		rpc:                 rpc,
		roots:               roots,
		settings:            settings,
		retentionMaxAge:     defaultRetainAge,
		retentionMaxCount:   defaultRetainMax,
		pollInterval:        time.Second,
		postStartCheckDelay: 2 * time.Second,
		latencyInterval:     time.Second,
		nowFunc:             time.Now,
		removeFileFunc:      os.Remove,
		jobs:                map[string]*Job{},
		batches:             map[string]*batchRecord{},
		wake:                make(chan struct{}, 1),
	}

	if err := s.loadAll(); err != nil {
		return nil, err
	}

	var pending []*Job
	for _, j := range s.jobs {
		if !terminal(j.Phase) {
			pending = append(pending, j)
		}
	}
	sort.Slice(pending, func(a, b int) bool {
		if !pending[a].CreatedAt.Equal(pending[b].CreatedAt) {
			return pending[a].CreatedAt.Before(pending[b].CreatedAt)
		}
		return pending[a].ID < pending[b].ID
	})
	for _, j := range pending {
		s.reconcile(j)
		if !terminal(j.Phase) {
			s.enqueueLocked(j.ID)
		}
	}

	s.pruneHistoryLocked()
	return s, nil
}

func (s *JobStore) loadAll() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		if name == "batches.json" {
			raw, err := os.ReadFile(filepath.Join(s.dir, name))
			if err != nil {
				return err
			}
			var recs []*batchRecord
			if err := json.Unmarshal(raw, &recs); err != nil {
				return fmt.Errorf("batches.json: %w", err)
			}
			for _, rec := range recs {
				if rec.RequestID != "" {
					s.batches[rec.RequestID] = rec
				}
			}
			continue
		}
		raw, err := os.ReadFile(filepath.Join(s.dir, name))
		if err != nil {
			return err
		}
		j := &Job{}
		if err := json.Unmarshal(raw, j); err != nil {
			return fmt.Errorf("job file %s: %w", name, err)
		}
		if j.Events == nil {
			j.Events = []Event{}
		}
		s.jobs[j.ID] = j
	}
	return nil
}

func (s *JobStore) saveBatchesLocked() error {
	recs := make([]*batchRecord, 0, len(s.batches))
	for _, rec := range s.batches {
		recs = append(recs, rec)
	}
	sort.Slice(recs, func(a, b int) bool { return recs[a].CreatedAt.Before(recs[b].CreatedAt) })
	return writeJSONAtomic(filepath.Join(s.dir, "batches.json"), recs, 0o600)
}

func (s *JobStore) enqueueLocked(id string) {
	s.queue = append(s.queue, id)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// reconcile brings a job interrupted by a restart back to a safe phase (D7).
// Must be called before the worker starts.
func (s *JobStore) reconcile(j *Job) {
	switch j.Phase {
	case phaseQueued:
		s.event(j, "restart: keeping queued")
	case phasePreflight, phaseCopying:
		// Nothing outside the staging area has been touched: discard staging and
		// restart copy from scratch without calling any RPC write methods.
		s.removeStaging(j.TargetDir, j.Tops)
		for i := range j.Files {
			j.Files[i].Done, j.Files[i].SHA256 = false, ""
		}
		j.CopiedBytes, j.CopyStarted, j.CopyFinished = 0, nil, nil
		j.SpeedBps, j.ETASeconds = 0, 0
		s.event(j, "restart during "+j.Phase+": staging discarded, restarting from queued")
		j.Phase = phaseQueued
	case phasePublishing:
		if len(j.Tops) == 0 {
			j.Phase = phaseReview
			j.Error = "restart during publishing with no recorded top entries; inspect target directory"
			s.event(j, j.Error)
		} else {
			allPublished := true
			for _, top := range j.Tops {
				if exists(filepath.Join(j.TargetDir, top+stagingSuffix)) || !exists(filepath.Join(j.TargetDir, top)) {
					allPublished = false
					break
				}
			}
			if !allPublished {
				j.Phase = phaseReview
				j.Error = "restart during publishing left an incomplete publish; inspect target directory"
				s.event(j, j.Error)
			} else {
				s.event(j, "restart during publishing: all entries already published, advancing to switching")
				j.Phase = phaseSwitching
			}
		}
	case phaseSwitching, phaseVerifying, phaseStarting, phaseCleaning:
		// Idempotent stages that re-read Transmission actual state before acting.
		s.event(j, "restart: resuming at "+j.Phase)
	default:
		j.Phase = phaseReview
		j.Error = fmt.Sprintf("restart found unknown phase %q; manual review required", j.Phase)
		s.event(j, j.Error)
	}
	_ = s.saveLocked(j)
}

// pruneEmptyBatchesLocked deletes batch records that no longer have any live jobs.
func (s *JobStore) pruneEmptyBatchesLocked() {
	batchesChanged := false
	for reqID, rec := range s.batches {
		anyAlive := false
		for _, jid := range rec.JobIDs {
			if _, ok := s.jobs[jid]; ok {
				anyAlive = true
				break
			}
		}
		if !anyAlive {
			delete(s.batches, reqID)
			batchesChanged = true
		}
	}
	if batchesChanged {
		_ = s.saveBatchesLocked()
	}
}

// pruneHistoryLocked deletes normal terminal jobs older than retentionMaxAge or beyond
// retentionMaxCount (newest kept). Active jobs and unacknowledged abnormal jobs are exempt.
func (s *JobStore) pruneHistoryLocked() {
	now := s.nowFunc()
	cutoff := now.Add(-s.retentionMaxAge)

	var term []*Job
	for _, j := range s.jobs {
		if terminal(j.Phase) && !needsAttention(j) {
			term = append(term, j)
		}
	}
	if len(term) == 0 {
		s.pruneEmptyBatchesLocked()
		return
	}

	var kept []*Job
	var toDelete []*Job
	for _, j := range term {
		ts := jobFinishTime(j)
		if ts.Before(cutoff) {
			toDelete = append(toDelete, j)
		} else {
			kept = append(kept, j)
		}
	}

	if len(kept) > s.retentionMaxCount {
		sort.Slice(kept, func(a, b int) bool {
			ta, tb := jobFinishTime(kept[a]), jobFinishTime(kept[b])
			if !ta.Equal(tb) {
				return ta.After(tb)
			}
			if !kept[a].CreatedAt.Equal(kept[b].CreatedAt) {
				return kept[a].CreatedAt.After(kept[b].CreatedAt)
			}
			return kept[a].ID > kept[b].ID
		})
		toDelete = append(toDelete, kept[s.retentionMaxCount:]...)
	}

	if len(toDelete) == 0 {
		s.pruneEmptyBatchesLocked()
		return
	}
	for _, j := range toDelete {
		delete(s.jobs, j.ID)
		_ = os.Remove(filepath.Join(s.dir, j.ID+".json"))
	}

	s.pruneEmptyBatchesLocked()
}

// Preflight performs a strictly read-only evaluation of hashes against target (D5).
func (s *JobStore) Preflight(ctx context.Context, hashes []string, target string) (*PreflightResult, error) {
	return s.preflightBatch(ctx, hashes, target, "", false)
}

func (s *JobStore) preflightBatch(ctx context.Context, hashes []string, target string, excludeJobID string, ignoreDisabled bool) (*PreflightResult, error) {
	if len(hashes) == 0 {
		return nil, fmt.Errorf("%w: hashes must not be empty", errInvalidRequest)
	}
	if len(hashes) > maxBatchSize {
		return nil, errBatchTooLarge
	}
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, fmt.Errorf("%w: target must not be empty", errInvalidRequest)
	}

	normalized := make([]string, 0, len(hashes))
	seenHash := map[string]bool{}
	unique := make([]string, 0, len(hashes))
	for _, h := range hashes {
		nh, err := validateHash(h)
		if err != nil {
			return nil, err
		}
		normalized = append(normalized, nh)
		if !seenHash[nh] {
			seenHash[nh] = true
			unique = append(unique, nh)
		}
	}

	settings := s.settings.Get()
	torrents, rpcErr := s.rpc.Torrents(ctx, unique, true)
	if rpcErr != nil {
		return nil, rpcErr
	}

	// Snapshot active hashes under lock.
	activeHashes := map[string]bool{}
	s.mu.Lock()
	for _, j := range s.jobs {
		if j.ID != excludeJobID && !terminal(j.Phase) {
			activeHashes[j.Hash] = true
		}
	}
	s.mu.Unlock()

	// Resolve target once (read-only).
	targetClean, targetReal, _, targetErr := s.roots.resolveDetail(target)
	var targetAncestor string
	var targetFree *int64
	var spaceErr error
	if targetErr == nil {
		targetAncestor = existingAncestor(targetClean)
		avail, err := availSpaceFunc(targetAncestor)
		if err != nil {
			spaceErr = err
		} else {
			targetFree = &avail
		}
	}

	res := &PreflightResult{
		Target:          target,
		TargetFreeBytes: targetFree,
		Items:           make([]PreflightItem, 0, len(normalized)),
	}
	if targetClean != "" {
		res.Target = targetClean
	}

	var plannedHelperBytes int64
	batchTops := map[string]bool{}

	for _, h := range normalized {
		item := PreflightItem{Hash: h}
		t := torrents[h]
		var itemBytes int64
		if t != nil {
			item.Name = t.Name
			for _, f := range t.Files {
				itemBytes += f.Length
			}
			item.Bytes = itemBytes
		}
		res.TotalBytes += itemBytes

		if !ignoreDisabled && !settings.Enabled {
			item.Route = routeUnsupported
			item.Reason = reasonDisabled
			res.addItem(item)
			continue
		}
		if activeHashes[h] {
			item.Route = routeUnsupported
			item.Reason = reasonBusy
			res.addItem(item)
			continue
		}
		if t == nil {
			item.Route = routeUnsupported
			item.Reason = reasonError
			res.addItem(item)
			continue
		}
		if targetErr != nil {
			item.Route = routeUnsupported
			if errors.Is(targetErr, errRootUnavailable) {
				item.Reason = reasonRootUnavailable
			} else {
				item.Reason = reasonTargetOutsideRoots
			}
			res.addItem(item)
			continue
		}

		srcClean, srcReal, _, srcErr := s.roots.resolveDetail(t.DownloadDir)
		if srcErr != nil {
			item.Route = routeUnsupported
			if errors.Is(srcErr, errRootUnavailable) {
				item.Reason = reasonRootUnavailable
			} else {
				item.Reason = reasonSourceOutsideRoots
			}
			res.addItem(item)
			continue
		}

		if srcReal == targetReal || srcClean == targetClean {
			item.Route = routeUnsupported
			item.Reason = reasonAlreadyThere
			res.addItem(item)
			continue
		}

		if same := sameDeviceFunc(srcClean, targetAncestor); same != nil && *same {
			item.Route = routeNativeSameFS
			res.addItem(item)
			continue
		}

		if t.Status == statusCheckWait || t.Status == statusChecking {
			item.Route = routeUnsupported
			item.Reason = reasonChecking
			res.addItem(item)
			continue
		}
		if hasLocalError(t) {
			item.Route = routeUnsupported
			item.Reason = reasonError
			res.addItem(item)
			continue
		}
		if isPartialSelection(t) {
			item.Route = routeUnsupported
			item.Reason = reasonPartialSelection
			res.addItem(item)
			continue
		}
		if t.LeftUntilDone != 0 || t.PercentDone < 1 {
			item.Route = routeUnsupported
			item.Reason = reasonIncomplete
			res.addItem(item)
			continue
		}

		files, tops, fileReason := s.inspectSourceFiles(srcClean, t.Files)
		if fileReason != "" {
			item.Route = routeUnsupported
			item.Reason = fileReason
			res.addItem(item)
			continue
		}

		conflict := false
		for _, top := range tops {
			if batchTops[top] || exists(filepath.Join(targetClean, top)) || exists(filepath.Join(targetClean, top+stagingSuffix)) {
				conflict = true
				break
			}
		}
		if conflict {
			item.Route = routeUnsupported
			item.Reason = reasonTargetExists
			res.addItem(item)
			continue
		}

		if spaceErr != nil || targetFree == nil {
			item.Route = routeUnsupported
			item.Reason = reasonRootUnavailable
			res.addItem(item)
			continue
		}
		if *targetFree < requiredSpace(plannedHelperBytes+itemBytes) {
			item.Route = routeUnsupported
			item.Reason = reasonNoSpace
			res.addItem(item)
			continue
		}

		item.Route = routeHelper
		item.sourceDir = srcClean
		item.targetDir = targetClean
		item.files = files
		item.tops = tops
		plannedHelperBytes += itemBytes
		for _, top := range tops {
			batchTops[top] = true
		}
		res.addItem(item)
	}

	return res, nil
}

func (r *PreflightResult) addItem(item PreflightItem) {
	r.Items = append(r.Items, item)
	r.Summary.Total++
	switch item.Route {
	case routeHelper:
		r.Summary.Helper++
		r.Summary.HelperBytes += item.Bytes
		r.HelperBytes += item.Bytes
	case routeNativeSameFS:
		r.Summary.NativeSameFS++
	default:
		r.Summary.Unsupported++
	}
}

func isPartialSelection(t *rpcTorrent) bool {
	if len(t.Wanted) == 0 {
		return false
	}
	if len(t.Wanted) != len(t.Files) {
		return true
	}
	for _, w := range t.Wanted {
		if !w {
			return true
		}
	}
	return false
}

func (s *JobStore) inspectSourceFiles(sourceDir string, rpcFiles []rpcFile) ([]FileItem, []string, string) {
	if len(rpcFiles) == 0 {
		return nil, nil, reasonMissingFiles
	}
	files := make([]FileItem, 0, len(rpcFiles))
	topSet := map[string]bool{}
	for _, f := range rpcFiles {
		rel, err := safeRel(f.Name)
		if err != nil {
			return nil, nil, reasonSourceOutsideRoots
		}
		full := filepath.Join(sourceDir, rel)
		// Verify parent directory does not escape roots via symlink.
		if _, err := s.roots.Resolve(filepath.Dir(full)); err != nil {
			if errors.Is(err, errRootUnavailable) {
				return nil, nil, reasonRootUnavailable
			}
			return nil, nil, reasonSourceOutsideRoots
		}
		st, err := os.Lstat(full)
		if err != nil {
			if isPermErr(err) {
				return nil, nil, reasonRootUnavailable
			}
			return nil, nil, reasonMissingFiles
		}
		if st.Mode()&os.ModeSymlink != 0 {
			if _, err := s.roots.Resolve(full); errors.Is(err, errOutsideRoots) {
				return nil, nil, reasonSourceOutsideRoots
			}
			return nil, nil, reasonMissingFiles
		}
		if !st.Mode().IsRegular() || st.Size() != f.Length {
			return nil, nil, reasonMissingFiles
		}
		top, _ := splitTop(rel)
		topSet[top] = true
		files = append(files, FileItem{Rel: rel, Size: f.Length})
	}
	tops := make([]string, 0, len(topSet))
	for top := range topSet {
		tops = append(tops, top)
	}
	sort.Strings(tops)
	return files, tops, ""
}

// SubmitBatch creates jobs for preflight-eligible ("helper") items in a batch.
// Repeating a non-empty request_id returns the original batch idempotently.
func (s *JobStore) SubmitBatch(ctx context.Context, req BatchRequest) (*BatchResponse, error) {
	s.submitMu.Lock()
	defer s.submitMu.Unlock()

	reqID := strings.TrimSpace(req.RequestID)
	if reqID != "" {
		s.mu.Lock()
		existing := s.batches[reqID]
		if existing != nil {
			resp := s.buildBatchResponseLocked(existing)
			s.mu.Unlock()
			return resp, nil
		}
		s.mu.Unlock()
	}

	if len(req.Hashes) == 0 {
		return nil, &submitError{Status: 400, Code: "invalid_request", Message: "hashes must not be empty"}
	}
	if len(req.Hashes) > maxBatchSize {
		return nil, &submitError{Status: 400, Code: "batch_too_large", Message: errBatchTooLarge.Error()}
	}
	if strings.TrimSpace(req.Target) == "" {
		return nil, &submitError{Status: 400, Code: "invalid_request", Message: "target must not be empty"}
	}

	// Deduplicate identical hashes within the same batch while preserving order.
	dedup := make([]string, 0, len(req.Hashes))
	seen := map[string]bool{}
	for _, h := range req.Hashes {
		nh, err := validateHash(h)
		if err != nil {
			return nil, &submitError{Status: 400, Code: "invalid_request", Message: err.Error()}
		}
		if !seen[nh] {
			seen[nh] = true
			dedup = append(dedup, nh)
		}
	}

	pf, err := s.Preflight(ctx, dedup, req.Target)
	if err != nil {
		return nil, err
	}

	deleteSource := s.settings.Get().DeleteSourceDefault
	if req.DeleteSource != nil {
		deleteSource = *req.DeleteSource
	}

	var eligible []PreflightItem
	var rejected []BatchRejected
	for _, item := range pf.Items {
		if item.Route == routeHelper {
			eligible = append(eligible, item)
		} else {
			rejected = append(rejected, BatchRejected{
				Hash:   item.Hash,
				Route:  item.Route,
				Reason: item.Reason,
			})
		}
	}

	if len(eligible) == 0 {
		code := "no_eligible_items"
		status := 400
		if len(rejected) > 0 && rejected[0].Reason != "" {
			// If all rejected items share the same reason, surface that reason code directly.
			same := true
			first := rejected[0].Reason
			for _, r := range rejected[1:] {
				if r.Reason != first {
					same = false
					break
				}
			}
			if same {
				code = first
				if first == reasonDisabled || first == reasonBusy {
					status = 409
				}
			}
		} else if len(rejected) > 0 && rejected[0].Route == routeNativeSameFS {
			code = routeNativeSameFS
		}
		return nil, &submitError{
			Status:  status,
			Code:    code,
			Message: fmt.Sprintf("no eligible items for background relocation (%s)", code),
		}
	}

	batchID := randomHex(8)
	now := s.nowFunc()

	s.mu.Lock()
	defer s.mu.Unlock()

	var created []*Job
	var jobIDs []string
	for _, item := range eligible {
		// Re-check active hash deduplication under lock.
		dupActive := false
		for _, other := range s.jobs {
			if other.Hash == item.Hash && !terminal(other.Phase) {
				dupActive = true
				break
			}
		}
		if dupActive {
			rejected = append(rejected, BatchRejected{Hash: item.Hash, Route: routeUnsupported, Reason: reasonBusy})
			continue
		}

		j := &Job{
			ID:           randomHex(8),
			BatchID:      batchID,
			RequestID:    reqID,
			Hash:         item.Hash,
			Name:         item.Name,
			SourceDir:    item.sourceDir,
			TargetDir:    item.targetDir,
			Verify:       req.Verify,
			DeleteSource: deleteSource,
			Phase:        phaseQueued,
			Readback:     readbackMethod,
			Tops:         append([]string(nil), item.tops...),
			Files:        append([]FileItem(nil), item.files...),
			TotalBytes:   item.Bytes,
			Events:       []Event{},
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		s.event(j, "accepted")
		if err := s.saveLocked(j); err != nil {
			// Roll back jobs created in this batch so far.
			for _, prev := range created {
				delete(s.jobs, prev.ID)
				_ = os.Remove(filepath.Join(s.dir, prev.ID+".json"))
			}
			return nil, err
		}
		s.jobs[j.ID] = j
		created = append(created, j)
		jobIDs = append(jobIDs, j.ID)
	}

	if len(created) == 0 {
		return nil, &submitError{Status: 409, Code: reasonBusy, Message: "all items already have active jobs"}
	}

	rec := &batchRecord{
		BatchID:   batchID,
		RequestID: reqID,
		JobIDs:    jobIDs,
		Rejected:  rejected,
		CreatedAt: now,
	}
	if reqID != "" {
		s.batches[reqID] = rec
		if err := s.saveBatchesLocked(); err != nil {
			log.Printf("batch %s: failed to save batches.json: %v", batchID, err)
		}
	}

	for _, id := range jobIDs {
		s.enqueueLocked(id)
	}

	return s.buildBatchResponseLocked(rec), nil
}

func (s *JobStore) buildBatchResponseLocked(rec *batchRecord) *BatchResponse {
	summaries := make([]JobSummary, 0, len(rec.JobIDs))
	for _, id := range rec.JobIDs {
		if j := s.jobs[id]; j != nil {
			summaries = append(summaries, toJobSummary(s.enrichProgressLocked(j)))
		}
	}
	return &BatchResponse{
		BatchID:   rec.BatchID,
		RequestID: rec.RequestID,
		Jobs:      summaries,
		Rejected:  append([]BatchRejected(nil), rec.Rejected...),
	}
}

// Cancel cancels a job if it is in queued, preflight, or copying.
// Returns errJobNotFound (404) or errCannotCancel (409) otherwise.
func (s *JobStore) Cancel(id string) (*Job, error) {
	s.mu.Lock()
	j := s.jobs[id]
	if j == nil {
		s.mu.Unlock()
		return nil, errJobNotFound
	}
	if !cancellable(j.Phase) {
		s.mu.Unlock()
		return nil, errCannotCancel
	}
	j.cancelRequested = true
	if s.activeID == id && s.activeCancel != nil {
		doneCh := s.activeDone
		s.activeCancel()
		s.mu.Unlock()
		if doneCh != nil {
			<-doneCh
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if updated := s.jobs[id]; updated != nil {
			return cloneJob(s.enrichProgressLocked(updated)), nil
		}
		return nil, errJobNotFound
	}

	// Worker is not actively running this job (queued in backlog, or unit test without worker).
	if j.Phase == phaseQueued {
		j.Phase = phaseCancelled
		j.SpeedBps, j.ETASeconds = 0, 0
		s.event(j, "cancelled while queued")
	} else {
		s.removeStaging(j.TargetDir, j.Tops)
		j.Phase = phaseCancelled
		j.SpeedBps, j.ETASeconds = 0, 0
		s.event(j, "cancelled; staging removed")
	}
	_ = s.saveLocked(j)
	s.pruneHistoryLocked()
	out := cloneJob(j)
	s.mu.Unlock()
	return out, nil
}

func (s *JobStore) Get(id string) *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[id]; j != nil {
		return cloneJob(s.enrichProgressLocked(j))
	}
	return nil
}

// List returns job summaries filtered by state ("active" or "attention").
func (s *JobStore) List(state string) ([]JobSummary, error) {
	if state != "active" && state != "attention" {
		return nil, fmt.Errorf("%w: state must be active or attention", errInvalidRequest)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]JobSummary, 0)
	for _, j := range s.jobs {
		switch state {
		case "active":
			if terminal(j.Phase) {
				continue
			}
		case "attention":
			if !needsAttention(j) {
				continue
			}
		}
		out = append(out, toJobSummary(s.enrichProgressLocked(j)))
	}
	if state == "active" {
		sort.Slice(out, func(a, b int) bool {
			if !out[a].CreatedAt.Equal(out[b].CreatedAt) {
				return out[a].CreatedAt.Before(out[b].CreatedAt)
			}
			return out[a].ID < out[b].ID
		})
	} else {
		sort.Slice(out, func(a, b int) bool {
			ta, tb := out[a].UpdatedAt, out[b].UpdatedAt
			if ta.IsZero() {
				ta = out[a].CreatedAt
			}
			if tb.IsZero() {
				tb = out[b].CreatedAt
			}
			if !ta.Equal(tb) {
				return ta.After(tb)
			}
			return out[a].ID > out[b].ID
		})
	}
	return out, nil
}

// ListBatches returns finished batches (all jobs terminal) ordered by finish time descending.
func (s *JobStore) ListBatches(limit int, before string) (*BatchListResponse, error) {
	if limit < 1 || limit > maxBatchPageLimit {
		return nil, fmt.Errorf("%w: limit must be between 1 and %d", errInvalidRequest, maxBatchPageLimit)
	}
	var hasCursor bool
	var cursorNs int64
	var cursorID string
	if before != "" {
		ns, bid, err := decodeBatchCursor(before)
		if err != nil {
			return nil, err
		}
		hasCursor = true
		cursorNs = ns
		cursorID = bid
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	type batchGroup struct {
		batchID   string
		jobs      []*Job
		hasActive bool
	}
	groups := map[string]*batchGroup{}
	for _, j := range s.jobs {
		key := j.BatchID
		if key == "" {
			key = j.ID
		}
		g := groups[key]
		if g == nil {
			g = &batchGroup{batchID: key}
			groups[key] = g
		}
		if !terminal(j.Phase) {
			g.hasActive = true
		}
		g.jobs = append(g.jobs, j)
	}

	finished := make([]BatchSummary, 0, len(groups))
	for _, g := range groups {
		if g.hasActive || len(g.jobs) == 0 {
			continue
		}
		sort.Slice(g.jobs, func(a, b int) bool {
			if !g.jobs[a].CreatedAt.Equal(g.jobs[b].CreatedAt) {
				return g.jobs[a].CreatedAt.Before(g.jobs[b].CreatedAt)
			}
			return g.jobs[a].ID < g.jobs[b].ID
		})
		summary := BatchSummary{
			BatchID:    g.batchID,
			TargetDir:  g.jobs[0].TargetDir,
			CreatedAt:  g.jobs[0].CreatedAt,
			FinishedAt: jobFinishTime(g.jobs[0]),
			Jobs:       make([]JobSummary, 0, len(g.jobs)),
		}
		for _, j := range g.jobs {
			if j.CreatedAt.Before(summary.CreatedAt) {
				summary.CreatedAt = j.CreatedAt
			}
			ft := jobFinishTime(j)
			if ft.After(summary.FinishedAt) {
				summary.FinishedAt = ft
			}
			summary.TotalBytes += j.TotalBytes
			switch j.Phase {
			case phaseDone:
				summary.Counts.Done++
			case phaseDoneWithWarnings:
				summary.Counts.DoneWithWarnings++
			case phaseFailed:
				summary.Counts.Failed++
			case phaseCancelled:
				summary.Counts.Cancelled++
			case phaseReview:
				summary.Counts.NeedsReview++
			}
			summary.Jobs = append(summary.Jobs, toJobSummary(s.enrichProgressLocked(j)))
		}
		finished = append(finished, summary)
	}

	sort.Slice(finished, func(a, b int) bool {
		na := finished[a].FinishedAt.UTC().UnixNano()
		nb := finished[b].FinishedAt.UTC().UnixNano()
		if na != nb {
			return na > nb
		}
		return finished[a].BatchID > finished[b].BatchID
	})

	filtered := finished
	if hasCursor {
		filtered = make([]BatchSummary, 0, len(finished))
		for _, b := range finished {
			ns := b.FinishedAt.UTC().UnixNano()
			if ns < cursorNs || (ns == cursorNs && b.BatchID < cursorID) {
				filtered = append(filtered, b)
			}
		}
	}

	nextBefore := ""
	if len(filtered) > limit {
		filtered = filtered[:limit]
		last := filtered[limit-1]
		nextBefore = encodeBatchCursor(last.FinishedAt, last.BatchID)
	}
	if filtered == nil {
		filtered = []BatchSummary{}
	}
	return &BatchListResponse{
		Batches:    filtered,
		NextBefore: nextBefore,
	}, nil
}

// Ack marks an unacknowledged abnormal terminal job as acknowledged.
func (s *JobStore) Ack(id string) (*JobSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.jobs[id]
	if j == nil {
		return nil, errJobNotFound
	}
	if !needsAttention(j) {
		return nil, errCannotAck
	}
	now := s.nowFunc()
	prevEvents := append([]Event(nil), j.Events...)
	j.AcknowledgedAt = &now
	s.event(j, "acknowledged")
	if err := s.writeJobLocked(j); err != nil {
		j.AcknowledgedAt = nil
		j.Events = prevEvents
		return nil, err
	}
	summary := toJobSummary(s.enrichProgressLocked(j))
	s.pruneHistoryLocked()
	return &summary, nil
}

// ClearFinished removes done, cancelled, and acknowledged abnormal jobs and any empty batches.
func (s *JobStore) ClearFinished() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for id, j := range s.jobs {
		if terminal(j.Phase) && !needsAttention(j) {
			delete(s.jobs, id)
			_ = os.Remove(filepath.Join(s.dir, id+".json"))
			removed++
		}
	}
	s.pruneEmptyBatchesLocked()
	return removed
}

func (s *JobStore) JobCounts() (active, attention int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		if !terminal(j.Phase) {
			active++
		} else if needsAttention(j) {
			attention++
		}
	}
	return active, attention
}

func (s *JobStore) ActiveCount() int {
	active, _ := s.JobCounts()
	return active
}

func (s *JobStore) AttentionCount() int {
	_, attention := s.JobCounts()
	return attention
}

func (s *JobStore) enrichProgressLocked(j *Job) *Job {
	c := *j
	if j.Phase == phaseCopying && j.CopyStarted != nil && j.CopiedBytes > 0 {
		elapsed := s.nowFunc().Sub(*j.CopyStarted).Seconds()
		if elapsed > 0 {
			speed := int64(float64(j.CopiedBytes) / elapsed)
			c.SpeedBps = speed
			if speed > 0 && j.TotalBytes > j.CopiedBytes {
				rem := j.TotalBytes - j.CopiedBytes
				c.ETASeconds = (rem + speed - 1) / speed
			}
		}
	} else {
		c.SpeedBps = 0
		c.ETASeconds = 0
	}
	return &c
}

func cloneJob(j *Job) *Job {
	raw, _ := json.Marshal(j)
	c := &Job{}
	_ = json.Unmarshal(raw, c)
	return c
}

func (s *JobStore) snapshot(j *Job) *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneJob(j)
}

func (s *JobStore) update(j *Job, fn func(*Job)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(j)
	if err := s.saveLocked(j); err != nil {
		log.Printf("job %s: save failed: %v", j.ID, err)
	}
}

func (s *JobStore) event(j *Job, msg string) {
	j.Events = append(j.Events, Event{At: s.nowFunc(), Msg: msg})
	if len(j.Events) > 200 {
		j.Events = j.Events[len(j.Events)-200:]
	}
	log.Printf("job %s [%s] %s", j.ID, j.Phase, msg)
}

func (s *JobStore) writeJobLocked(j *Job) error {
	return writeJSONAtomic(filepath.Join(s.dir, j.ID+".json"), j, 0o600)
}

func (s *JobStore) saveLocked(j *Job) error {
	j.UpdatedAt = s.nowFunc()
	return s.writeJobLocked(j)
}

func (s *JobStore) removeStaging(targetDir string, tops []string) {
	for _, top := range tops {
		p := filepath.Join(targetDir, top+stagingSuffix)
		if _, err := s.roots.Resolve(p); err == nil {
			_ = os.RemoveAll(p)
		}
	}
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
