package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
)

const stagingSuffix = ".trhelper-partial"

// Job phases. A job moves forward through these in order; on restart the
// store reconciles each phase before resuming (see reconcile).
const (
	phaseQueued     = "queued"
	phasePreflight  = "preflight"
	phaseCopying    = "copying"
	phasePublishing = "publishing"
	phaseSwitching  = "switching"
	phaseVerifying  = "verifying"
	phaseStarting   = "starting"
	phaseCleaning   = "cleaning"
	phaseDone       = "done"
	phaseFailed     = "failed"
	phaseReview     = "needs_review"
)

func terminal(phase string) bool {
	return phase == phaseDone || phase == phaseFailed || phase == phaseReview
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
	ID           string     `json:"id"`
	Hash         string     `json:"hash"`
	Name         string     `json:"name"`
	SourceDir    string     `json:"source_dir"`
	TargetDir    string     `json:"target_dir"`
	Verify       bool       `json:"verify"`
	DeleteSource bool       `json:"delete_source"`
	LimitMBps    int        `json:"limit_mbps,omitempty"`
	Phase        string     `json:"phase"`
	Error        string     `json:"error,omitempty"`
	SameFS       *bool      `json:"same_filesystem,omitempty"`
	Tops         []string   `json:"tops,omitempty"`
	Files        []FileItem `json:"files,omitempty"`
	TotalBytes   int64      `json:"total_bytes"`
	CopiedBytes  int64      `json:"copied_bytes"`
	CopyStarted  *time.Time `json:"copy_started,omitempty"`
	CopyFinished *time.Time `json:"copy_finished,omitempty"`
	// MtimeNotKept counts files whose modification time could not be
	// preserved (e.g. ntfs-3g refuses utimes for non-owners). Transmission
	// then re-checks those pieces lazily after its next restart.
	MtimeNotKept int           `json:"mtime_not_kept,omitempty"`
	SwitchSeen   bool          `json:"switch_seen"`
	WasRunning   bool          `json:"was_running"`
	StoppedAt    *time.Time    `json:"stopped_at,omitempty"`
	DowntimeMs   int64         `json:"downtime_ms,omitempty"`
	Latency      *LatencyStats `json:"rpc_latency,omitempty"`
	Events       []Event       `json:"events"`
	CreatedAt    time.Time     `json:"created_at"`
	UpdatedAt    time.Time     `json:"updated_at"`
}

type JobStore struct {
	dir   string
	rpc   *RPC
	roots *Roots
	mu    sync.Mutex
	jobs  map[string]*Job
	queue chan string
	wg    sync.WaitGroup
}

func newJobStore(dir string, rpc *RPC, roots *Roots) (*JobStore, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	s := &JobStore{dir: dir, rpc: rpc, roots: roots, jobs: map[string]*Job{}, queue: make(chan string, 256)}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var pending []*Job
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		j := &Job{}
		if err := json.Unmarshal(raw, j); err != nil {
			return nil, fmt.Errorf("job file %s: %w", e.Name(), err)
		}
		s.jobs[j.ID] = j
		if !terminal(j.Phase) {
			pending = append(pending, j)
		}
	}
	sort.Slice(pending, func(a, b int) bool { return pending[a].CreatedAt.Before(pending[b].CreatedAt) })
	for _, j := range pending {
		s.reconcile(j)
		if !terminal(j.Phase) {
			s.queue <- j.ID
		}
	}
	return s, nil
}

// reconcile brings a job interrupted by a restart back to a safe phase.
// Must be called before the worker starts.
func (s *JobStore) reconcile(j *Job) {
	switch j.Phase {
	case phasePreflight, phaseCopying:
		// Nothing outside the staging area has been touched: discard it and
		// copy again from scratch.
		s.removeStaging(j)
		for i := range j.Files {
			j.Files[i].Done, j.Files[i].SHA256 = false, ""
		}
		j.CopiedBytes, j.CopyStarted, j.CopyFinished = 0, nil, nil
		s.event(j, "restart during "+j.Phase+": staging discarded, copy restarts")
		j.Phase = phaseQueued
	case phasePublishing:
		for _, top := range j.Tops {
			if exists(filepath.Join(j.TargetDir, top+stagingSuffix)) || !exists(filepath.Join(j.TargetDir, top)) {
				j.Phase, j.Error = phaseReview, "restart during publishing left an incomplete publish; inspect target directory"
				s.event(j, j.Error)
				break
			}
		}
		if j.Phase == phasePublishing {
			s.event(j, "restart during publishing: all entries already published")
			j.Phase = phaseSwitching
		}
	default:
		// queued, switching, verifying, starting and cleaning are idempotent
		// and re-read Transmission state before acting.
		s.event(j, "restart: resuming at "+j.Phase)
	}
	s.saveLocked(j)
}

func (s *JobStore) wait() { s.wg.Wait() }

func (s *JobStore) run(ctx context.Context) {
	s.wg.Add(1)
	defer s.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-s.queue:
			s.mu.Lock()
			j := s.jobs[id]
			s.mu.Unlock()
			if j != nil {
				s.process(ctx, j)
			}
		}
	}
}

type createRequest struct {
	Hash         string `json:"hash"`
	Target       string `json:"target"`
	Verify       bool   `json:"verify"`
	DeleteSource bool   `json:"delete_source"`
	LimitMBps    int    `json:"limit_mbps"`
}

func (s *JobStore) Create(req createRequest) (*Job, error) {
	hash := strings.ToLower(strings.TrimSpace(req.Hash))
	if b, err := hex.DecodeString(hash); err != nil || len(b) != 20 {
		return nil, errors.New("hash must be a 40-character info hash")
	}
	if req.LimitMBps < 0 || req.LimitMBps > 10000 {
		return nil, errors.New("limit_mbps must be 0 (unlimited) to 10000")
	}
	target, err := s.roots.Resolve(req.Target)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, other := range s.jobs {
		if other.Hash == hash && !terminal(other.Phase) {
			return nil, fmt.Errorf("job %s is already handling this torrent", other.ID)
		}
	}
	id := make([]byte, 8)
	_, _ = rand.Read(id)
	now := time.Now()
	j := &Job{
		ID: hex.EncodeToString(id), Hash: hash, TargetDir: target,
		Verify: req.Verify, DeleteSource: req.DeleteSource, LimitMBps: req.LimitMBps,
		Phase: phaseQueued, CreatedAt: now, UpdatedAt: now, Events: []Event{},
	}
	s.event(j, "accepted")
	s.jobs[j.ID] = j
	if err := s.saveLocked(j); err != nil {
		delete(s.jobs, j.ID)
		return nil, err
	}
	select {
	case s.queue <- j.ID:
	default:
		return nil, errors.New("job queue is full")
	}
	return cloneJob(j), nil
}

func (s *JobStore) Get(id string) *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[id]; j != nil {
		return cloneJob(j)
	}
	return nil
}

func (s *JobStore) List() []*Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*Job, 0, len(s.jobs))
	for _, j := range s.jobs {
		c := cloneJob(j)
		c.Files = nil
		out = append(out, c)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].CreatedAt.After(out[b].CreatedAt) })
	return out
}

func cloneJob(j *Job) *Job {
	raw, _ := json.Marshal(j)
	c := &Job{}
	_ = json.Unmarshal(raw, c)
	return c
}

// update mutates a job under the lock and persists it.
func (s *JobStore) update(j *Job, fn func(*Job)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(j)
	if err := s.saveLocked(j); err != nil {
		log.Printf("job %s: save failed: %v", j.ID, err)
	}
}

func (s *JobStore) event(j *Job, msg string) {
	j.Events = append(j.Events, Event{At: time.Now(), Msg: msg})
	if len(j.Events) > 200 {
		j.Events = j.Events[len(j.Events)-200:]
	}
	log.Printf("job %s [%s] %s", j.ID, j.Phase, msg)
}

func (s *JobStore) saveLocked(j *Job) error {
	j.UpdatedAt = time.Now()
	raw, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(s.dir, j.ID+".json")
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// --- processing

func (s *JobStore) process(ctx context.Context, j *Job) {
	sampler := startLatencySampler(ctx, s.rpc)
	// finish records the latency stats in the same update that ends this
	// run, so a client that sees a terminal phase also sees the stats.
	finish := func(fn func(*Job)) {
		stats := sampler.stop()
		s.update(j, func(j *Job) {
			fn(j)
			j.Latency = mergeLatency(j.Latency, stats)
		})
	}

	steps := map[string]func(context.Context, *Job) (string, error){
		phaseQueued:     func(context.Context, *Job) (string, error) { return phasePreflight, nil },
		phasePreflight:  s.preflight,
		phaseCopying:    s.copyFiles,
		phasePublishing: s.publish,
		phaseSwitching:  s.switchLocation,
		phaseVerifying:  s.verifyAtTarget,
		phaseStarting:   s.restoreRunState,
		phaseCleaning:   s.cleanSource,
	}
	for !terminal(j.Phase) {
		step := steps[j.Phase]
		if step == nil {
			finish(func(j *Job) { j.Phase, j.Error = phaseReview, "unknown phase" })
			return
		}
		next, err := step(ctx, j)
		if ctx.Err() != nil {
			// Shutdown: keep the phase, reconcile on next start.
			finish(func(j *Job) { s.event(j, "interrupted by shutdown") })
			return
		}
		if err != nil {
			failPhase := phaseFailed
			if j.Phase == phaseSwitching || j.Phase == phaseStarting || j.Phase == phasePublishing {
				// Transmission or the target may be half-changed.
				failPhase = phaseReview
			}
			finish(func(j *Job) {
				s.event(j, "error: "+err.Error())
				j.Phase, j.Error = failPhase, err.Error()
			})
			return
		}
		advance := func(j *Job) {
			s.event(j, j.Phase+" -> "+next)
			j.Phase = next
		}
		if terminal(next) {
			finish(advance)
			return
		}
		s.update(j, advance)
	}
	finish(func(*Job) {})
}

func (s *JobStore) preflight(ctx context.Context, j *Job) (string, error) {
	t, err := s.rpc.Torrent(ctx, j.Hash, true)
	if err != nil {
		return "", err
	}
	if t.LeftUntilDone != 0 || t.PercentDone < 1 {
		return "", errors.New("torrent is not fully downloaded")
	}
	if t.Error != 0 {
		return "", fmt.Errorf("torrent has an error: %s", t.ErrorString)
	}
	if t.Status == statusCheckWait || t.Status == statusChecking {
		return "", errors.New("torrent is being verified")
	}
	source, err := s.roots.Resolve(t.DownloadDir)
	if err != nil {
		return "", fmt.Errorf("source: %w", err)
	}
	if source == j.TargetDir {
		return "", errors.New("target equals current directory")
	}
	files := make([]FileItem, 0, len(t.Files))
	topSet := map[string]bool{}
	var total int64
	for _, f := range t.Files {
		rel, err := safeRel(f.Name)
		if err != nil {
			return "", err
		}
		st, err := os.Stat(filepath.Join(source, rel))
		if err != nil {
			return "", fmt.Errorf("source file %s: %w", rel, err)
		}
		if !st.Mode().IsRegular() || st.Size() != f.Length {
			return "", fmt.Errorf("source file %s is not a complete regular file (partial file selection is not supported)", rel)
		}
		top, _ := splitTop(rel)
		topSet[top] = true
		files = append(files, FileItem{Rel: rel, Size: f.Length})
		total += f.Length
	}
	if len(files) == 0 {
		return "", errors.New("torrent has no files")
	}
	tops := make([]string, 0, len(topSet))
	for top := range topSet {
		tops = append(tops, top)
		if exists(filepath.Join(j.TargetDir, top)) {
			return "", fmt.Errorf("target already contains %q", top)
		}
		if exists(filepath.Join(j.TargetDir, top+stagingSuffix)) {
			return "", fmt.Errorf("stale staging %q exists in target", top+stagingSuffix)
		}
	}
	sort.Strings(tops)
	if err := os.MkdirAll(j.TargetDir, 0o775); err != nil {
		return "", err
	}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(j.TargetDir, &fs); err != nil {
		return "", err
	}
	if avail := int64(fs.Bavail) * int64(fs.Bsize); avail < total+64<<20 {
		return "", fmt.Errorf("target has %d bytes free, needs %d", avail, total+64<<20)
	}
	same := sameDevice(source, j.TargetDir)
	s.update(j, func(j *Job) {
		j.Name, j.SourceDir, j.Files, j.Tops, j.TotalBytes, j.SameFS = t.Name, source, files, tops, total, same
		if same != nil && *same {
			s.event(j, "note: source and target are on the same filesystem; native move would be an instant rename")
		}
	})
	return phaseCopying, nil
}

func (s *JobStore) staging(j *Job, rel string) string {
	top, rest := splitTop(rel)
	if rest == "" {
		return filepath.Join(j.TargetDir, top+stagingSuffix)
	}
	return filepath.Join(j.TargetDir, top+stagingSuffix, rest)
}

func (s *JobStore) removeStaging(j *Job) {
	for _, top := range j.Tops {
		p := filepath.Join(j.TargetDir, top+stagingSuffix)
		if _, err := s.roots.Resolve(p); err == nil {
			_ = os.RemoveAll(p)
		}
	}
}

func (s *JobStore) copyFiles(ctx context.Context, j *Job) (string, error) {
	s.update(j, func(j *Job) {
		now := time.Now()
		j.CopyStarted = &now
	})
	buf := make([]byte, 4<<20)
	runStart, runBytes := time.Now(), int64(0)
	throttle := func(n int) {
		if j.LimitMBps <= 0 {
			return
		}
		runBytes += int64(n)
		want := time.Duration(float64(runBytes) / float64(int64(j.LimitMBps)<<20) * float64(time.Second))
		if d := want - time.Since(runStart); d > 0 {
			select {
			case <-ctx.Done():
			case <-time.After(d):
			}
		}
	}
	lastSave := time.Now()
	for i := range j.Files {
		if j.Files[i].Done {
			continue
		}
		f := j.Files[i]
		src := filepath.Join(j.SourceDir, f.Rel)
		dst := s.staging(j, f.Rel)
		sum, mtimeErr, err := copyAndHash(ctx, src, dst, buf, func(n int) {
			throttle(n)
			s.mu.Lock()
			j.CopiedBytes += int64(n)
			if time.Since(lastSave) > 2*time.Second {
				lastSave = time.Now()
				_ = s.saveLocked(j)
			}
			s.mu.Unlock()
		})
		if err != nil {
			return "", fmt.Errorf("copy %s: %w", f.Rel, err)
		}
		if mtimeErr != nil {
			s.update(j, func(j *Job) {
				if j.MtimeNotKept == 0 {
					s.event(j, "warning: cannot preserve mtime on target ("+mtimeErr.Error()+"); continuing")
				}
				j.MtimeNotKept++
			})
		}
		readBack, err := hashFile(ctx, dst, buf)
		if err != nil {
			return "", fmt.Errorf("re-read %s: %w", f.Rel, err)
		}
		if readBack != sum {
			return "", fmt.Errorf("checksum mismatch for %s", f.Rel)
		}
		s.update(j, func(j *Job) {
			j.Files[i].Done, j.Files[i].SHA256 = true, sum
		})
	}
	s.update(j, func(j *Job) {
		now := time.Now()
		j.CopyFinished = &now
	})
	return phasePublishing, nil
}

// copyAndHash copies src to a new file dst and returns its SHA-256. The
// second result reports a failure to preserve the modification time, which
// is not fatal.
func copyAndHash(ctx context.Context, src, dst string, buf []byte, progress func(int)) (string, error, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", nil, err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o775); err != nil {
		return "", nil, err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", nil, err
	}
	h := sha256.New()
	var copyErr error
	for {
		if err := ctx.Err(); err != nil {
			copyErr = err
			break
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				copyErr = werr
				break
			}
			h.Write(buf[:n])
			progress(n)
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			copyErr = rerr
			break
		}
	}
	if copyErr == nil {
		copyErr = out.Sync()
	}
	if cerr := out.Close(); copyErr == nil {
		copyErr = cerr
	}
	if copyErr != nil {
		return "", nil, copyErr
	}
	_ = os.Chmod(dst, st.Mode().Perm())
	mtimeErr := os.Chtimes(dst, st.ModTime(), st.ModTime())
	return hex.EncodeToString(h.Sum(nil)), mtimeErr, nil
}

func hashFile(ctx context.Context, path string, buf []byte) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, rerr := f.Read(buf)
		h.Write(buf[:n])
		if rerr == io.EOF {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		if rerr != nil {
			return "", rerr
		}
	}
}

func (s *JobStore) publish(_ context.Context, j *Job) (string, error) {
	for _, top := range j.Tops {
		staging := filepath.Join(j.TargetDir, top+stagingSuffix)
		final := filepath.Join(j.TargetDir, top)
		if exists(final) {
			if !exists(staging) {
				continue // published before a restart
			}
			return "", fmt.Errorf("target %q appeared during the job; not overwriting", top)
		}
		if err := os.Rename(staging, final); err != nil {
			return "", err
		}
		s.update(j, func(j *Job) { s.event(j, "published "+top) })
	}
	return phaseSwitching, nil
}

func (s *JobStore) waitStatus(ctx context.Context, j *Job, timeout time.Duration, ok func(*rpcTorrent) bool) (*rpcTorrent, error) {
	deadline := time.Now().Add(timeout)
	for {
		t, err := s.rpc.Torrent(ctx, j.Hash, false)
		if err != nil {
			return nil, err
		}
		if ok(t) {
			return t, nil
		}
		if timeout > 0 && time.Now().After(deadline) {
			return t, fmt.Errorf("timed out waiting for torrent state (status=%d)", t.Status)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

func (s *JobStore) switchLocation(ctx context.Context, j *Job) (string, error) {
	t, err := s.rpc.Torrent(ctx, j.Hash, false)
	if err != nil {
		return "", err
	}
	if !j.SwitchSeen {
		s.update(j, func(j *Job) {
			j.SwitchSeen, j.WasRunning = true, t.Status != statusStopped
		})
	}
	if filepath.Clean(t.DownloadDir) != j.TargetDir {
		if t.Status != statusStopped {
			if err := s.rpc.Call(ctx, "torrent-stop", map[string]any{"ids": []string{j.Hash}}, nil); err != nil {
				return "", err
			}
			if _, err := s.waitStatus(ctx, j, 60*time.Second, func(t *rpcTorrent) bool { return t.Status == statusStopped }); err != nil {
				return "", err
			}
		}
		if j.StoppedAt == nil {
			s.update(j, func(j *Job) {
				now := time.Now()
				j.StoppedAt = &now
			})
		}
		args := map[string]any{"ids": []string{j.Hash}, "location": j.TargetDir, "move": false}
		if err := s.rpc.Call(ctx, "torrent-set-location", args, nil); err != nil {
			return "", err
		}
		after, err := s.rpc.Torrent(ctx, j.Hash, false)
		if err != nil {
			return "", err
		}
		if filepath.Clean(after.DownloadDir) != j.TargetDir {
			return "", fmt.Errorf("read-back downloadDir is %q", after.DownloadDir)
		}
	}
	if j.Verify {
		return phaseVerifying, nil
	}
	return phaseStarting, nil
}

func (s *JobStore) verifyAtTarget(ctx context.Context, j *Job) (string, error) {
	if err := s.rpc.Call(ctx, "torrent-verify", map[string]any{"ids": []string{j.Hash}}, nil); err != nil {
		return "", err
	}
	t, err := s.waitStatus(ctx, j, 0, func(t *rpcTorrent) bool {
		return t.Status != statusCheckWait && t.Status != statusChecking
	})
	if err != nil {
		return "", err
	}
	if t.LeftUntilDone == 0 && t.Error == 0 && t.PercentDone >= 1 {
		return phaseStarting, nil
	}
	// Roll back to the untouched source and re-verify there.
	s.update(j, func(j *Job) { s.event(j, "verify at target incomplete; rolling back to source") })
	args := map[string]any{"ids": []string{j.Hash}, "location": j.SourceDir, "move": false}
	if err := s.rpc.Call(ctx, "torrent-set-location", args, nil); err != nil {
		return "", fmt.Errorf("verify failed and rollback failed: %w", err)
	}
	_ = s.rpc.Call(ctx, "torrent-verify", map[string]any{"ids": []string{j.Hash}}, nil)
	return "", fmt.Errorf("verify at target reached %.2f%%; rolled back to source, torrent left stopped", t.PercentDone*100)
}

func (s *JobStore) restoreRunState(ctx context.Context, j *Job) (string, error) {
	if j.WasRunning {
		if err := s.rpc.Call(ctx, "torrent-start", map[string]any{"ids": []string{j.Hash}}, nil); err != nil {
			return "", err
		}
		if _, err := s.waitStatus(ctx, j, 30*time.Second, func(t *rpcTorrent) bool { return t.Status != statusStopped }); err != nil {
			return "", err
		}
	}
	time.Sleep(2 * time.Second)
	t, err := s.rpc.Torrent(ctx, j.Hash, false)
	if err != nil {
		return "", err
	}
	if t.Error != 0 {
		return "", fmt.Errorf("torrent reports error after switch: %s", t.ErrorString)
	}
	s.update(j, func(j *Job) {
		if j.StoppedAt != nil {
			j.DowntimeMs = time.Since(*j.StoppedAt).Milliseconds()
		}
	})
	if j.DeleteSource {
		return phaseCleaning, nil
	}
	return phaseDone, nil
}

func (s *JobStore) cleanSource(ctx context.Context, j *Job) (string, error) {
	t, err := s.rpc.Torrent(ctx, j.Hash, false)
	if err != nil {
		return "", err
	}
	if filepath.Clean(t.DownloadDir) != j.TargetDir {
		return "", errors.New("torrent no longer points at target; refusing to delete source")
	}
	if _, err := s.roots.Resolve(j.SourceDir); err != nil {
		return "", err
	}
	for _, f := range j.Files {
		if err := os.Remove(filepath.Join(j.SourceDir, f.Rel)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	// Remove directories that became empty, deepest first.
	dirs := map[string]bool{}
	for _, f := range j.Files {
		for d := filepath.Dir(f.Rel); d != "."; d = filepath.Dir(d) {
			dirs[d] = true
		}
	}
	ordered := make([]string, 0, len(dirs))
	for d := range dirs {
		ordered = append(ordered, d)
	}
	sort.Slice(ordered, func(a, b int) bool { return len(ordered[a]) > len(ordered[b]) })
	for _, d := range ordered {
		_ = os.Remove(filepath.Join(j.SourceDir, d)) // fails harmlessly if not empty
	}
	s.update(j, func(j *Job) { s.event(j, "source files removed") })
	return phaseDone, nil
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func sameDevice(a, b string) *bool {
	var sa, sb syscall.Stat_t
	if syscall.Stat(a, &sa) != nil || syscall.Stat(b, &sb) != nil {
		return nil
	}
	same := sa.Dev == sb.Dev
	return &same
}
