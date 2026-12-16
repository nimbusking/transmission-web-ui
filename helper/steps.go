package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// reviewError signals that a failure occurred at a point where Transmission or
// the target directory may be partially changed and manual review is required.
type reviewError struct{ err error }

func (e reviewError) Error() string { return e.err.Error() }
func (e reviewError) Unwrap() error { return e.err }

func needsReview(err error) error { return reviewError{err: err} }

func isReviewErr(err error) bool {
	var re reviewError
	return errors.As(err, &re)
}

// --- RPC latency sampling (retained for job records per D2)

type LatencyStats struct {
	Samples  int     `json:"samples"`
	Errors   int     `json:"errors"`
	MaxMs    float64 `json:"max_ms"`
	P95Ms    float64 `json:"p95_ms"`
	MedianMs float64 `json:"median_ms"`
	Over2s   int     `json:"over_2s"`
}

type latencySampler struct {
	cancel context.CancelFunc
	done   chan struct{}
	mu     sync.Mutex
	ms     []float64
	errors int
}

func startLatencySampler(parent context.Context, base *RPC, interval time.Duration) *latencySampler {
	if interval <= 0 {
		interval = time.Second
	}
	rpc := newRPC(base.url, base.user, base.pass)
	rpc.hc.Timeout = 0
	ctx, cancel := context.WithCancel(parent)
	s := &latencySampler{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(s.done)
		for {
			start := time.Now()
			reqCtx, reqCancel := context.WithTimeout(ctx, 2*time.Hour)
			err := rpc.Call(reqCtx, "session-get", map[string]any{"fields": []string{"version"}}, nil)
			reqCancel()
			elapsed := float64(time.Since(start).Microseconds()) / 1000
			if ctx.Err() != nil {
				return
			}
			s.mu.Lock()
			s.ms = append(s.ms, elapsed)
			if err != nil {
				s.errors++
			}
			s.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-time.After(interval):
			}
		}
	}()
	return s
}

func (s *latencySampler) snapshot() LatencyStats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := LatencyStats{Samples: len(s.ms), Errors: s.errors}
	if len(s.ms) == 0 {
		return st
	}
	sorted := append([]float64(nil), s.ms...)
	sort.Slice(sorted, func(a, b int) bool { return sorted[a] < sorted[b] })
	st.MaxMs = sorted[len(sorted)-1]
	st.MedianMs = sorted[len(sorted)/2]
	idx := (len(sorted) * 95) / 100
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	st.P95Ms = sorted[idx]
	for _, v := range sorted {
		if v > 2000 {
			st.Over2s++
		}
	}
	return st
}

func (s *latencySampler) stop() LatencyStats {
	s.cancel()
	<-s.done
	return s.snapshot()
}

func mergeLatency(prev *LatencyStats, cur LatencyStats) *LatencyStats {
	if prev == nil {
		return &cur
	}
	out := cur
	out.Samples += prev.Samples
	out.Errors += prev.Errors
	out.Over2s += prev.Over2s
	if prev.MaxMs > out.MaxMs {
		out.MaxMs = prev.MaxMs
	}
	if prev.P95Ms > out.P95Ms {
		out.P95Ms = prev.P95Ms
	}
	return &out
}

// --- Serial worker loop

func (s *JobStore) start(ctx context.Context) {
	s.wg.Add(1)
	go s.run(ctx)
}

func (s *JobStore) wait() { s.wg.Wait() }

func (s *JobStore) run(ctx context.Context) {
	defer s.wg.Done()
	for {
		id, ok := s.popNext(ctx)
		if !ok {
			return
		}
		s.mu.Lock()
		j := s.jobs[id]
		if j == nil || terminal(j.Phase) {
			s.mu.Unlock()
			continue
		}
		jobCtx, jobCancel := context.WithCancel(ctx)
		doneCh := make(chan struct{})
		s.activeID = j.ID
		s.activeCancel = jobCancel
		s.activeDone = doneCh
		s.mu.Unlock()

		s.process(ctx, jobCtx, j)

		s.mu.Lock()
		s.activeID = ""
		s.activeCancel = nil
		s.activeDone = nil
		s.mu.Unlock()
		jobCancel()
		close(doneCh)
	}
}

func (s *JobStore) popNext(ctx context.Context) (string, bool) {
	for {
		s.mu.Lock()
		if len(s.queue) > 0 {
			id := s.queue[0]
			s.queue = s.queue[1:]
			s.mu.Unlock()
			return id, true
		}
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			return "", false
		case <-s.wake:
		}
	}
}

func (s *JobStore) process(shutdownCtx, jobCtx context.Context, j *Job) {
	sampler := startLatencySampler(shutdownCtx, s.rpc, s.latencyInterval)
	finish := func(fn func(*Job)) {
		stats := sampler.stop()
		s.mu.Lock()
		fn(j)
		j.Latency = mergeLatency(j.Latency, stats)
		j.SpeedBps, j.ETASeconds = 0, 0
		_ = s.saveLocked(j)
		if terminal(j.Phase) {
			s.pruneHistoryLocked()
		}
		s.mu.Unlock()
	}

	steps := map[string]func(context.Context, *Job) (string, error){
		phaseQueued: func(ctx context.Context, j *Job) (string, error) {
			if s.onQueuedStep != nil {
				s.onQueuedStep(ctx, j)
			}
			return phasePreflight, nil
		},
		phasePreflight:  s.stepPreflight,
		phaseCopying:    s.stepCopyFiles,
		phasePublishing: s.stepPublish,
		phaseSwitching:  s.stepSwitchLocation,
		phaseVerifying:  s.stepVerifyAtTarget,
		phaseStarting:   s.stepRestoreRunState,
		phaseCleaning:   s.stepCleanSource,
	}

	for {
		s.mu.Lock()
		curPhase := j.Phase
		wasCancelled := j.cancelRequested
		targetDir := j.TargetDir
		tops := append([]string(nil), j.Tops...)
		s.mu.Unlock()

		if terminal(curPhase) {
			finish(func(*Job) {})
			return
		}
		if wasCancelled && cancellable(curPhase) {
			s.removeStaging(targetDir, tops)
			finish(func(j *Job) {
				j.Phase = phaseCancelled
				s.event(j, "cancelled; staging removed")
			})
			return
		}

		step := steps[curPhase]
		if step == nil {
			finish(func(j *Job) {
				j.Phase = phaseReview
				j.Error = fmt.Sprintf("unknown phase %q", curPhase)
				s.event(j, j.Error)
			})
			return
		}

		// Cancellable phases use jobCtx; post-copy phases only listen to daemon shutdownCtx.
		stepCtx := shutdownCtx
		if cancellable(curPhase) {
			stepCtx = jobCtx
		}
		next, err := step(stepCtx, j)

		if shutdownCtx.Err() != nil {
			// Graceful shutdown: preserve current phase for restart reconciliation.
			finish(func(j *Job) { s.event(j, "interrupted by shutdown") })
			return
		}

		s.mu.Lock()
		wasCancelled = j.cancelRequested
		targetDir = j.TargetDir
		tops = append([]string(nil), j.Tops...)
		s.mu.Unlock()

		if wasCancelled && cancellable(curPhase) {
			s.removeStaging(targetDir, tops)
			finish(func(j *Job) {
				j.Phase = phaseCancelled
				s.event(j, "cancelled during "+curPhase+"; staging removed")
			})
			return
		}

		if err != nil {
			failPhase := phaseFailed
			if isReviewErr(err) {
				failPhase = phaseReview
			}
			// Before switching, clean any staging files on failure.
			if failPhase == phaseFailed && (curPhase == phasePreflight || curPhase == phaseCopying || curPhase == phasePublishing) {
				s.removeStaging(targetDir, tops)
			}
			finish(func(j *Job) {
				s.event(j, "error: "+err.Error())
				j.Phase = failPhase
				j.Error = err.Error()
			})
			return
		}

		// Commit phase transition atomically under lock; verify j.Phase == curPhase
		// and re-check cancel right before leaving a cancellable phase so Cancel()
		// cannot race with phase transitions or entering publishing.
		var abortedByCancel bool
		var alreadyTerminal bool
		var commitTerminal bool

		s.mu.Lock()
		switch {
		case j.Phase != curPhase:
			alreadyTerminal = terminal(j.Phase)
		case j.cancelRequested && cancellable(j.Phase):
			abortedByCancel = true
			targetDir = j.TargetDir
			tops = append([]string(nil), j.Tops...)
		case terminal(next):
			commitTerminal = true
		default:
			s.event(j, j.Phase+" -> "+next)
			j.Phase = next
			_ = s.saveLocked(j)
		}
		s.mu.Unlock()

		if abortedByCancel {
			s.removeStaging(targetDir, tops)
			finish(func(j *Job) {
				if j.Phase == curPhase {
					j.Phase = phaseCancelled
					s.event(j, "cancelled before "+next+"; staging removed")
				}
			})
			return
		}
		if alreadyTerminal {
			finish(func(*Job) {})
			return
		}
		if commitTerminal {
			finish(func(j *Job) {
				if j.Phase == curPhase {
					s.event(j, j.Phase+" -> "+next)
					j.Phase = next
				}
			})
			return
		}
	}
}

// --- Step implementations (D7)

// stepPreflight re-runs read-only preflight before doing any writes.
// Already-accepted jobs are allowed to run even if enabled was subsequently turned off.
func (s *JobStore) stepPreflight(ctx context.Context, j *Job) (string, error) {
	snap := s.snapshot(j)
	pf, err := s.preflightBatch(ctx, []string{snap.Hash}, snap.TargetDir, snap.ID, true)
	if err != nil {
		return "", err
	}
	if len(pf.Items) != 1 {
		return "", errors.New("preflight returned unexpected item count")
	}
	item := pf.Items[0]
	if item.Route != routeHelper {
		if item.Reason != "" {
			return "", fmt.Errorf("preflight rejected (%s)", item.Reason)
		}
		return "", fmt.Errorf("preflight routed to %s instead of helper", item.Route)
	}
	if snap.SourceDir != "" && snap.SourceDir != item.sourceDir {
		return "", fmt.Errorf("torrent source directory changed from %q to %q before copy", snap.SourceDir, item.sourceDir)
	}

	s.update(j, func(j *Job) {
		j.Name = item.Name
		j.SourceDir = item.sourceDir
		j.TargetDir = item.targetDir
		j.Files = item.files
		j.Tops = item.tops
		j.TotalBytes = item.Bytes
		j.Readback = readbackMethod
	})
	return phaseCopying, nil
}

func stagingPath(targetDir, rel string) string {
	top, rest := splitTop(rel)
	if rest == "" {
		return filepath.Join(targetDir, top+stagingSuffix)
	}
	return filepath.Join(targetDir, top+stagingSuffix, rest)
}

func (s *JobStore) stepCopyFiles(ctx context.Context, j *Job) (string, error) {
	snap := s.snapshot(j)
	if _, err := s.roots.Resolve(snap.TargetDir); err != nil {
		return "", fmt.Errorf("target unavailable: %w", err)
	}
	if err := os.MkdirAll(snap.TargetDir, 0o775); err != nil {
		return "", fmt.Errorf("create target dir: %w", err)
	}

	s.update(j, func(j *Job) {
		now := s.nowFunc()
		j.CopyStarted = &now
		j.Readback = readbackMethod
	})

	buf := make([]byte, copyBufferSize)
	rl := newRateLimiter(func() int { return s.settings.Get().LimitMBps })
	lastSave := s.nowFunc()

	for i, f := range snap.Files {
		if f.Done {
			continue
		}
		src := filepath.Join(snap.SourceDir, f.Rel)
		dst := stagingPath(snap.TargetDir, f.Rel)
		sum, mtimeErr, err := copyAndHash(ctx, src, dst, buf, rl, func(n int) {
			s.mu.Lock()
			j.CopiedBytes += int64(n)
			if s.nowFunc().Sub(lastSave) >= progressSaveEvery {
				lastSave = s.nowFunc()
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
					msg := "warning: cannot preserve mtime on target (" + mtimeErr.Error() + "); continuing"
					s.event(j, msg)
					j.Warnings = append(j.Warnings, msg)
				}
				j.MtimeNotKept++
			})
		}
		readBack, err := hashFile(ctx, dst, buf)
		if err != nil {
			return "", fmt.Errorf("readback %s: %w", f.Rel, err)
		}
		if readBack != sum {
			return "", fmt.Errorf("readback checksum mismatch for %s", f.Rel)
		}
		s.update(j, func(j *Job) {
			j.Files[i].Done = true
			j.Files[i].SHA256 = sum
		})
	}

	s.update(j, func(j *Job) {
		now := s.nowFunc()
		j.CopyFinished = &now
		j.SpeedBps, j.ETASeconds = 0, 0
	})
	return phasePublishing, nil
}

func (s *JobStore) stepPublish(_ context.Context, j *Job) (string, error) {
	snap := s.snapshot(j)
	if _, err := s.roots.Resolve(snap.TargetDir); err != nil {
		return "", fmt.Errorf("target unavailable before publish: %w", err)
	}
	// Check ALL top-level targets exist-free before renaming ANY of them.
	for _, top := range snap.Tops {
		staging := filepath.Join(snap.TargetDir, top+stagingSuffix)
		final := filepath.Join(snap.TargetDir, top)
		if exists(final) {
			if !exists(staging) {
				continue // already published before a restart
			}
			return "", fmt.Errorf("target %q already exists before publish; refusing to overwrite", top)
		}
		if !exists(staging) {
			return "", fmt.Errorf("staging entry %q is missing before publish", top+stagingSuffix)
		}
	}

	publishedAny := false
	for _, top := range snap.Tops {
		staging := filepath.Join(snap.TargetDir, top+stagingSuffix)
		final := filepath.Join(snap.TargetDir, top)
		if exists(final) && !exists(staging) {
			publishedAny = true
			continue
		}
		if exists(final) {
			err := fmt.Errorf("target %q appeared during publish; refusing to overwrite", top)
			if publishedAny {
				return "", needsReview(err)
			}
			return "", err
		}
		if err := os.Rename(staging, final); err != nil {
			if publishedAny {
				return "", needsReview(fmt.Errorf("partial publish failed on %q: %w; inspect target directory", top, err))
			}
			return "", fmt.Errorf("publish %q: %w", top, err)
		}
		publishedAny = true
		s.update(j, func(j *Job) { s.event(j, "published "+top) })
	}
	return phaseSwitching, nil
}

func fileListsEqual(rpcFiles []rpcFile, jobFiles []FileItem) bool {
	if len(rpcFiles) != len(jobFiles) {
		return false
	}
	type pair struct {
		rel  string
		size int64
	}
	a := make([]pair, 0, len(rpcFiles))
	for _, f := range rpcFiles {
		rel, err := safeRel(f.Name)
		if err != nil {
			return false
		}
		a = append(a, pair{rel: rel, size: f.Length})
	}
	b := make([]pair, 0, len(jobFiles))
	for _, f := range jobFiles {
		b = append(b, pair{rel: filepath.Clean(f.Rel), size: f.Size})
	}
	sort.Slice(a, func(i, j int) bool { return a[i].rel < a[j].rel })
	sort.Slice(b, func(i, j int) bool { return b[i].rel < b[j].rel })
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *JobStore) waitStatus(ctx context.Context, hash string, timeout time.Duration, ok func(*rpcTorrent) bool) (*rpcTorrent, error) {
	deadline := time.Now().Add(timeout)
	for {
		t, err := s.rpc.Torrent(ctx, hash, false)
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
		case <-time.After(s.pollInterval):
		}
	}
}

func (s *JobStore) stepSwitchLocation(ctx context.Context, j *Job) (string, error) {
	snap := s.snapshot(j)
	t, err := s.rpc.Torrent(ctx, snap.Hash, true)
	if err != nil {
		return "", needsReview(fmt.Errorf("read torrent before switch: %w; inspect Transmission and target directory", err))
	}

	actualDir := filepath.Clean(t.DownloadDir)
	alreadySwitched := actualDir == snap.TargetDir && snap.SwitchSeen

	if !alreadySwitched {
		if actualDir != snap.SourceDir {
			return "", needsReview(fmt.Errorf(
				"torrent downloadDir changed from %q to %q before switch; not switching — manually check target files %q and torrent location",
				snap.SourceDir, actualDir, snap.TargetDir,
			))
		}
		if !fileListsEqual(t.Files, snap.Files) {
			return "", needsReview(fmt.Errorf(
				"torrent file list changed before switch; not switching — manually compare source %q and target %q",
				snap.SourceDir, snap.TargetDir,
			))
		}
		if !snap.SwitchSeen {
			s.update(j, func(j *Job) {
				j.SwitchSeen = true
				j.WasRunning = t.Status != statusStopped
			})
		}
		if t.Status != statusStopped {
			if err := s.rpc.Call(ctx, "torrent-stop", map[string]any{"ids": []string{snap.Hash}}, nil); err != nil {
				return "", needsReview(fmt.Errorf("torrent-stop failed: %w; check torrent state in Transmission", err))
			}
			if _, err := s.waitStatus(ctx, snap.Hash, 60*time.Second, func(t *rpcTorrent) bool { return t.Status == statusStopped }); err != nil {
				return "", needsReview(fmt.Errorf("wait for torrent stop failed: %w; check torrent state in Transmission", err))
			}
		}
		if snap.StoppedAt == nil {
			s.update(j, func(j *Job) {
				now := s.nowFunc()
				j.StoppedAt = &now
			})
		}
		args := map[string]any{"ids": []string{snap.Hash}, "location": snap.TargetDir, "move": false}
		if err := s.rpc.Call(ctx, "torrent-set-location", args, nil); err != nil {
			return "", needsReview(fmt.Errorf("torrent-set-location failed: %w; check torrent downloadDir in Transmission", err))
		}
		after, err := s.rpc.Torrent(ctx, snap.Hash, false)
		if err != nil {
			return "", needsReview(fmt.Errorf("read-back after set-location failed: %w; verify downloadDir in Transmission", err))
		}
		if filepath.Clean(after.DownloadDir) != snap.TargetDir {
			return "", needsReview(fmt.Errorf("read-back downloadDir is %q, expected %q; check Transmission", after.DownloadDir, snap.TargetDir))
		}
	} else {
		s.update(j, func(j *Job) { s.event(j, "torrent already points at target; continuing") })
	}

	if snap.Verify {
		return phaseVerifying, nil
	}
	return phaseStarting, nil
}

func (s *JobStore) stepVerifyAtTarget(ctx context.Context, j *Job) (string, error) {
	snap := s.snapshot(j)
	cur, err := s.rpc.Torrent(ctx, snap.Hash, false)
	if err != nil {
		return "", needsReview(fmt.Errorf("read torrent before verify: %w; verify torrent state manually", err))
	}
	if filepath.Clean(cur.DownloadDir) != snap.TargetDir {
		return "", needsReview(fmt.Errorf("torrent downloadDir is %q instead of target %q during verify; manual review required", cur.DownloadDir, snap.TargetDir))
	}
	if cur.Status != statusCheckWait && cur.Status != statusChecking {
		if err := s.rpc.Call(ctx, "torrent-verify", map[string]any{"ids": []string{snap.Hash}}, nil); err != nil {
			return "", needsReview(fmt.Errorf("torrent-verify failed: %w; check torrent in Transmission", err))
		}
	}
	t, err := s.waitStatus(ctx, snap.Hash, 0, func(t *rpcTorrent) bool {
		return t.Status != statusCheckWait && t.Status != statusChecking
	})
	if err != nil {
		return "", needsReview(fmt.Errorf("wait for verify failed: %w; check torrent in Transmission", err))
	}
	if t.LeftUntilDone == 0 && !hasLocalError(t) && t.PercentDone >= 1 {
		if isTrackerError(t) {
			s.update(j, func(j *Job) {
				s.event(j, fmt.Sprintf("ignoring tracker error after verify (code=%d): %s", t.Error, t.ErrorString))
			})
		}
		return phaseStarting, nil
	}

	// Verification incomplete: roll back to untouched source, re-verify there,
	// leave torrent stopped, and mark job failed (D7).
	s.update(j, func(j *Job) {
		s.event(j, fmt.Sprintf("verify at target incomplete (%.2f%%); rolling back to source", t.PercentDone*100))
	})
	args := map[string]any{"ids": []string{snap.Hash}, "location": snap.SourceDir, "move": false}
	if err := s.rpc.Call(ctx, "torrent-set-location", args, nil); err != nil {
		return "", needsReview(fmt.Errorf("verify failed and rollback set-location failed: %w; manually restore torrent to %q", err, snap.SourceDir))
	}
	if err := s.rpc.Call(ctx, "torrent-verify", map[string]any{"ids": []string{snap.Hash}}, nil); err != nil {
		return "", needsReview(fmt.Errorf("rolled back to source but re-verify call failed: %w; manually verify torrent", err))
	}
	residual := make([]string, 0, len(snap.Tops))
	for _, top := range snap.Tops {
		residual = append(residual, filepath.Join(snap.TargetDir, top))
	}
	s.update(j, func(j *Job) {
		j.ResidualFiles = residual
		s.event(j, "目标目录副本已保留，确认无用后可手动删除")
	})
	if hasLocalError(t) {
		return "", fmt.Errorf("verify at target reported local error (%s); rolled back to source, torrent left stopped", t.ErrorString)
	}
	return "", fmt.Errorf("verify at target reached %.2f%%; rolled back to source, torrent left stopped", t.PercentDone*100)
}

func (s *JobStore) stepRestoreRunState(ctx context.Context, j *Job) (string, error) {
	snap := s.snapshot(j)
	cur, err := s.rpc.Torrent(ctx, snap.Hash, false)
	if err != nil {
		return "", needsReview(fmt.Errorf("read torrent before start: %w; check torrent in Transmission", err))
	}
	if filepath.Clean(cur.DownloadDir) != snap.TargetDir {
		return "", needsReview(fmt.Errorf("torrent downloadDir is %q instead of target %q before start; manual review required", cur.DownloadDir, snap.TargetDir))
	}
	if snap.WasRunning && cur.Status == statusStopped {
		if err := s.rpc.Call(ctx, "torrent-start", map[string]any{"ids": []string{snap.Hash}}, nil); err != nil {
			return "", needsReview(fmt.Errorf("torrent-start failed: %w; start torrent manually in Transmission", err))
		}
		if _, err := s.waitStatus(ctx, snap.Hash, 30*time.Second, func(t *rpcTorrent) bool { return t.Status != statusStopped }); err != nil {
			return "", needsReview(fmt.Errorf("wait for torrent start failed: %w; check torrent in Transmission", err))
		}
	}
	if s.postStartCheckDelay > 0 {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(s.postStartCheckDelay):
		}
	}
	t, err := s.rpc.Torrent(ctx, snap.Hash, false)
	if err != nil {
		return "", needsReview(fmt.Errorf("read torrent after start: %w; check torrent in Transmission", err))
	}
	if hasLocalError(t) {
		return "", needsReview(fmt.Errorf("torrent reports local error after switch: %s; check target data and Transmission", t.ErrorString))
	}
	if isTrackerError(t) {
		s.update(j, func(j *Job) {
			s.event(j, fmt.Sprintf("ignoring tracker error after start (code=%d): %s", t.Error, t.ErrorString))
		})
	}
	s.update(j, func(j *Job) {
		if j.StoppedAt != nil {
			j.DowntimeMs = s.nowFunc().Sub(*j.StoppedAt).Milliseconds()
		}
	})
	if snap.DeleteSource {
		return phaseCleaning, nil
	}
	return phaseDone, nil
}

func (s *JobStore) stepCleanSource(ctx context.Context, j *Job) (string, error) {
	snap := s.snapshot(j)
	t, err := s.rpc.Torrent(ctx, snap.Hash, false)
	if err != nil {
		return "", needsReview(fmt.Errorf("read torrent before cleaning source: %w; source files kept", err))
	}
	if filepath.Clean(t.DownloadDir) != snap.TargetDir {
		return "", needsReview(fmt.Errorf("torrent downloadDir is %q (not target %q); refusing to delete source", t.DownloadDir, snap.TargetDir))
	}
	if hasLocalError(t) {
		return "", needsReview(fmt.Errorf("torrent reports local error (%s); refusing to delete source", t.ErrorString))
	}
	if isTrackerError(t) {
		s.update(j, func(j *Job) {
			s.event(j, fmt.Sprintf("ignoring tracker error before cleaning source (code=%d): %s", t.Error, t.ErrorString))
		})
	}
	if _, err := s.roots.Resolve(snap.SourceDir); err != nil {
		if errors.Is(err, errOutsideRoots) {
			return "", needsReview(fmt.Errorf("source directory %q is outside allowed roots; refusing to delete", snap.SourceDir))
		}
		// Root became unavailable after successful switch: finish with warnings listing all source files.
		residual := make([]string, 0, len(snap.Files))
		for _, f := range snap.Files {
			residual = append(residual, filepath.Join(snap.SourceDir, f.Rel))
		}
		s.update(j, func(j *Job) {
			msg := "warning: source root unavailable during cleanup; source files left behind"
			j.Warnings = append(j.Warnings, msg)
			j.ResidualFiles = residual
			s.event(j, msg)
		})
		return phaseDoneWithWarnings, nil
	}

	var residual []string
	for _, f := range snap.Files {
		full := filepath.Join(snap.SourceDir, f.Rel)
		if _, err := s.roots.Resolve(full); err != nil {
			residual = append(residual, full)
			continue
		}
		if err := s.removeFileFunc(full); err != nil && !errors.Is(err, os.ErrNotExist) {
			residual = append(residual, full)
			s.update(j, func(j *Job) {
				msg := fmt.Sprintf("warning: failed to remove source file %s: %v", full, err)
				j.Warnings = append(j.Warnings, msg)
				s.event(j, msg)
			})
		}
	}

	// Remove directories that became empty, deepest first (never removing SourceDir itself
	// and harmlessly keeping non-empty directories such as those containing @eaDir).
	dirs := map[string]bool{}
	for _, f := range snap.Files {
		for d := filepath.Dir(f.Rel); d != "." && d != string(filepath.Separator); d = filepath.Dir(d) {
			dirs[d] = true
		}
	}
	ordered := make([]string, 0, len(dirs))
	for d := range dirs {
		ordered = append(ordered, d)
	}
	sort.Slice(ordered, func(a, b int) bool { return len(ordered[a]) > len(ordered[b]) })
	for _, d := range ordered {
		full := filepath.Join(snap.SourceDir, d)
		if _, err := s.roots.Resolve(full); err == nil {
			_ = os.Remove(full) // fails harmlessly with ENOTEMPTY if non-empty
		}
	}

	if len(residual) > 0 {
		s.update(j, func(j *Job) {
			j.ResidualFiles = residual
			s.event(j, fmt.Sprintf("cleanup finished with %d residual file(s)", len(residual)))
		})
		return phaseDoneWithWarnings, nil
	}

	s.update(j, func(j *Job) { s.event(j, "source files removed") })
	return phaseDone, nil
}
