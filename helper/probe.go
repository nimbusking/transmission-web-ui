package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"syscall"
	"time"
)

// --- RPC latency sampling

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

// startLatencySampler calls session-get once a second, sequentially, so a
// blocked daemon shows up as one very long sample.
func startLatencySampler(parent context.Context, base *RPC) *latencySampler {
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
			case <-time.After(time.Second):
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
	st.P95Ms = sorted[(len(sorted)*95)/100]
	if idx := (len(sorted) * 95) / 100; idx >= len(sorted) {
		st.P95Ms = st.MaxMs
	}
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

// mergeLatency combines stats across process restarts conservatively.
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

// latencyProbes runs standalone samplers, e.g. as a baseline while a native
// move:true is in progress.
type latencyProbes struct {
	mu     sync.Mutex
	probes map[string]*latencyProbe
}

type latencyProbe struct {
	ID        string       `json:"id"`
	Seconds   int          `json:"seconds"`
	StartedAt time.Time    `json:"started_at"`
	Finished  bool         `json:"finished"`
	Stats     LatencyStats `json:"stats"`
	sampler   *latencySampler
}

func (p *latencyProbes) start(rpc *RPC, seconds int) *latencyProbe {
	id := make([]byte, 6)
	_, _ = rand.Read(id)
	probe := &latencyProbe{ID: hex.EncodeToString(id), Seconds: seconds, StartedAt: time.Now()}
	probe.sampler = startLatencySampler(context.Background(), rpc)
	p.mu.Lock()
	p.probes[probe.ID] = probe
	p.mu.Unlock()
	go func() {
		time.Sleep(time.Duration(seconds) * time.Second)
		stats := probe.sampler.stop()
		p.mu.Lock()
		probe.Stats, probe.Finished = stats, true
		p.mu.Unlock()
	}()
	return probe
}

func (p *latencyProbes) get(id string) *latencyProbe {
	p.mu.Lock()
	defer p.mu.Unlock()
	probe := p.probes[id]
	if probe == nil {
		return nil
	}
	c := *probe
	if !c.Finished {
		c.Stats = probe.sampler.snapshot()
	}
	c.sampler = nil
	return &c
}

// --- filesystem capability probe (P3)

type fsProbe struct {
	Root         string `json:"root"`
	FSType       string `json:"fs_type"`
	Mkdir        string `json:"mkdir"`
	Write        string `json:"write"`
	ReadBack     string `json:"read_back"`
	ExclRejected string `json:"o_excl_rejects_existing"`
	RenameOver   string `json:"rename_over_existing"`
	RenameDir    string `json:"rename_dir"`
	Utimes       string `json:"utimes"`
	OwnerUID     int    `json:"owner_uid"`
	OwnerGID     int    `json:"owner_gid"`
	Mode         string `json:"mode"`
	Cleanup      string `json:"cleanup"`
}

type fsProbeReport struct {
	UID           int       `json:"uid"`
	GID           int       `json:"gid"`
	Roots         []fsProbe `json:"roots"`
	CopyFileRange []string  `json:"copy_file_range"`
}

var fsMagic = map[int64]string{
	0xEF53: "ext2/3/4", 0x9123683E: "btrfs", 0x65735546: "fuseblk (e.g. ntfs-3g)",
	0x7366746E: "ntfs3", 0x5346544E: "ntfs (legacy)", 0x2011BAB0: "exfat", 0x4D44: "vfat",
	0x01021994: "tmpfs", 0x58465342: "xfs", 0x794C7630: "overlayfs",
}

func result(err error) string {
	if err != nil {
		return "error: " + err.Error()
	}
	return "ok"
}

func probeFS(roots *Roots) fsProbeReport {
	rep := fsProbeReport{UID: os.Getuid(), GID: os.Getgid()}
	stamp := fmt.Sprintf(".trhelper-probe-%d", time.Now().UnixNano())
	payload := make([]byte, 1<<20)
	_, _ = rand.Read(payload)
	var probeFiles []string

	for _, root := range roots.list {
		p := fsProbe{Root: root}
		var sfs syscall.Statfs_t
		if err := syscall.Statfs(root, &sfs); err == nil {
			p.FSType = fmt.Sprintf("0x%X", uint64(sfs.Type))
			if name, ok := fsMagic[int64(sfs.Type)]; ok {
				p.FSType += " " + name
			}
		}
		dir := filepath.Join(root, stamp)
		err := os.Mkdir(dir, 0o775)
		p.Mkdir = result(err)
		if err != nil {
			rep.Roots = append(rep.Roots, p)
			continue
		}
		a := filepath.Join(dir, "a.bin")
		err = os.WriteFile(a, payload, 0o644)
		p.Write = result(err)
		if err == nil {
			probeFiles = append(probeFiles, a)
			got, rerr := os.ReadFile(a)
			if rerr == nil && string(got) != string(payload) {
				rerr = errors.New("content differs")
			}
			p.ReadBack = result(rerr)

			f, xerr := os.OpenFile(a, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
			switch {
			case xerr == nil:
				f.Close()
				p.ExclRejected = "NO: O_EXCL opened an existing file"
			case errors.Is(xerr, os.ErrExist):
				p.ExclRejected = "yes"
			default:
				p.ExclRejected = "error: " + xerr.Error()
			}

			b := filepath.Join(dir, "b.bin")
			if werr := os.WriteFile(b, []byte("b"), 0o644); werr != nil {
				p.RenameOver = "setup error: " + werr.Error()
			} else if rerr := os.Rename(b, a); rerr != nil {
				p.RenameOver = "refused: " + rerr.Error()
				// restore a.bin content for the copy test
			} else {
				p.RenameOver = "overwrote silently"
				_ = os.WriteFile(a, payload, 0o644)
			}

			want := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
			if terr := os.Chtimes(a, want, want); terr != nil {
				p.Utimes = "error: " + terr.Error()
			} else if st, serr := os.Stat(a); serr != nil {
				p.Utimes = "error: " + serr.Error()
			} else if !st.ModTime().Equal(want) {
				p.Utimes = "NOT preserved: got " + st.ModTime().UTC().String()
			} else {
				p.Utimes = "ok"
			}
			if st, serr := os.Stat(a); serr == nil {
				if sys, ok := st.Sys().(*syscall.Stat_t); ok {
					p.OwnerUID, p.OwnerGID = int(sys.Uid), int(sys.Gid)
				}
				p.Mode = st.Mode().String()
			}
		}
		sub := filepath.Join(dir, "d1")
		if err := os.MkdirAll(filepath.Join(sub, "x"), 0o775); err != nil {
			p.RenameDir = "setup error: " + err.Error()
		} else {
			p.RenameDir = result(os.Rename(sub, filepath.Join(dir, "d2")))
		}
		rep.Roots = append(rep.Roots, p)
	}

	// copy_file_range between every ordered pair of probe files' roots.
	for i, src := range probeFiles {
		for k, dstSeed := range probeFiles {
			label := fmt.Sprintf("%s -> %s", filepath.Dir(filepath.Dir(src)), filepath.Dir(filepath.Dir(dstSeed)))
			dst := filepath.Join(filepath.Dir(dstSeed), fmt.Sprintf("cfr-%d-%d.bin", i, k))
			rep.CopyFileRange = append(rep.CopyFileRange, label+": "+tryCopyFileRange(src, dst, len(payload)))
		}
	}

	for _, p := range rep.Roots {
		if p.Mkdir == "ok" {
			err := os.RemoveAll(filepath.Join(p.Root, stamp))
			for i := range rep.Roots {
				if rep.Roots[i].Root == p.Root {
					rep.Roots[i].Cleanup = result(err)
				}
			}
		}
	}
	return rep
}

func tryCopyFileRange(src, dst string, n int) string {
	in, err := os.Open(src)
	if err != nil {
		return "open src: " + err.Error()
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "open dst: " + err.Error()
	}
	defer out.Close()
	copied, err := copyFileRange(in, out, n)
	if err != nil {
		return "error: " + err.Error()
	}
	return fmt.Sprintf("ok (%d bytes)", copied)
}
