package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

const testHash = "0123456789abcdef0123456789abcdef01234567"

// fakeTransmission is a minimal stateful stand-in for the daemon RPC.
type fakeTransmission struct {
	mu         sync.Mutex
	dir        string
	status     int
	name       string
	files      []rpcFile
	failVerify bool
	calls      []string
}

func (f *fakeTransmission) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Transmission-Session-Id") != "sid" {
		w.Header().Set("X-Transmission-Session-Id", "sid")
		w.WriteHeader(http.StatusConflict)
		return
	}
	if u, p, _ := r.BasicAuth(); u != "u" || p != "p" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var req struct {
		Method    string         `json:"method"`
		Arguments map[string]any `json:"arguments"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	f.mu.Lock()
	defer f.mu.Unlock()
	if req.Method != "session-get" && req.Method != "torrent-get" {
		raw, _ := json.Marshal(req.Arguments)
		f.calls = append(f.calls, req.Method+" "+string(raw))
	}
	args := map[string]any{}
	switch req.Method {
	case "torrent-stop":
		f.status = statusStopped
	case "torrent-start":
		f.status = 6
	case "torrent-set-location":
		if req.Arguments["move"] != false {
			panic("helper sent move != false")
		}
		f.dir = req.Arguments["location"].(string)
	case "torrent-verify":
		f.status = statusStopped
	case "torrent-get":
		left := int64(0)
		if f.failVerify && len(f.calls) > 0 && strings.HasPrefix(f.calls[len(f.calls)-1], "torrent-verify") {
			left = 1
		}
		pct := 1.0
		if left > 0 {
			pct = 0.5
		}
		args["torrents"] = []any{map[string]any{
			"id": 1, "name": f.name, "hashString": testHash, "downloadDir": f.dir,
			"status": f.status, "error": 0, "errorString": "", "leftUntilDone": left,
			"percentDone": pct, "files": f.files,
		}}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "arguments": args})
}

type fixture struct {
	src, dst string
	tr       *fakeTransmission
	srv      *httptest.Server
	store    *JobStore
	roots    *Roots
	data     string
}

func newFixture(t *testing.T, files map[string]string) *fixture {
	t.Helper()
	base := t.TempDir()
	fx := &fixture{src: filepath.Join(base, "src"), dst: filepath.Join(base, "dst"), data: filepath.Join(base, "var")}
	mtime := time.Date(2021, 5, 6, 7, 8, 9, 0, time.UTC)
	tr := &fakeTransmission{dir: fx.src, status: 6, name: "Movie"}
	for rel, content := range files {
		p := filepath.Join(fx.src, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, mtime, mtime)
		tr.files = append(tr.files, rpcFile{Name: rel, Length: int64(len(content))})
	}
	if err := os.MkdirAll(fx.dst, 0o755); err != nil {
		t.Fatal(err)
	}
	fx.tr = tr
	fx.srv = httptest.NewServer(tr)
	t.Cleanup(fx.srv.Close)
	var err error
	if fx.roots, err = newRoots([]string{fx.src, fx.dst}); err != nil {
		t.Fatal(err)
	}
	fx.open(t)
	return fx
}

func (fx *fixture) open(t *testing.T) {
	t.Helper()
	store, err := newJobStore(filepath.Join(fx.data, "jobs"), newRPC(fx.srv.URL, "u", "p"), fx.roots)
	if err != nil {
		t.Fatal(err)
	}
	fx.store = store
}

func (fx *fixture) runUntilIdle(t *testing.T, id string) *Job {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	go fx.store.run(ctx)
	defer func() { cancel(); fx.store.wait() }()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if j := fx.store.Get(id); j != nil && terminal(j.Phase) {
			return j
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("job did not finish: %+v", fx.store.Get(id))
	return nil
}

func TestJobMultiFileVerifyAndClean(t *testing.T) {
	fx := newFixture(t, map[string]string{"Movie/a.mkv": strings.Repeat("a", 5<<20+7), "Movie/sub/b.srt": "subs"})
	j, err := fx.store.Create(createRequest{Hash: testHash, Target: fx.dst, Verify: true, DeleteSource: true})
	if err != nil {
		t.Fatal(err)
	}
	j = fx.runUntilIdle(t, j.ID)
	if j.Phase != phaseDone {
		t.Fatalf("phase=%s err=%s events=%+v", j.Phase, j.Error, j.Events)
	}
	got, err := os.ReadFile(filepath.Join(fx.dst, "Movie/a.mkv"))
	if err != nil || len(got) != 5<<20+7 {
		t.Fatalf("target content: %v len=%d", err, len(got))
	}
	st, _ := os.Stat(filepath.Join(fx.dst, "Movie/sub/b.srt"))
	if !st.ModTime().Equal(time.Date(2021, 5, 6, 7, 8, 9, 0, time.UTC)) {
		t.Errorf("mtime not preserved: %v", st.ModTime())
	}
	if exists(filepath.Join(fx.src, "Movie")) {
		t.Error("source directory should be removed")
	}
	if exists(filepath.Join(fx.dst, "Movie"+stagingSuffix)) {
		t.Error("staging left behind")
	}
	if fx.tr.dir != fx.dst || fx.tr.status != 6 {
		t.Errorf("torrent dir=%s status=%d", fx.tr.dir, fx.tr.status)
	}
	want := []string{"torrent-stop", "torrent-set-location", "torrent-verify", "torrent-start"}
	if len(fx.tr.calls) != len(want) {
		t.Fatalf("calls=%v", fx.tr.calls)
	}
	for i, m := range want {
		if !strings.HasPrefix(fx.tr.calls[i], m+" ") {
			t.Errorf("call %d = %s, want %s", i, fx.tr.calls[i], m)
		}
	}
	if j.CopiedBytes != j.TotalBytes || j.Latency == nil {
		t.Errorf("copied=%d total=%d latency=%v", j.CopiedBytes, j.TotalBytes, j.Latency)
	}
}

func TestJobRefusesExistingTarget(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	if err := os.WriteFile(filepath.Join(fx.dst, "movie.mkv"), []byte("other"), 0o644); err != nil {
		t.Fatal(err)
	}
	j, _ := fx.store.Create(createRequest{Hash: testHash, Target: fx.dst})
	j = fx.runUntilIdle(t, j.ID)
	if j.Phase != phaseFailed || !strings.Contains(j.Error, "already contains") {
		t.Fatalf("phase=%s err=%s", j.Phase, j.Error)
	}
	if b, _ := os.ReadFile(filepath.Join(fx.dst, "movie.mkv")); string(b) != "other" {
		t.Error("existing target was modified")
	}
	if len(fx.tr.calls) != 0 {
		t.Errorf("no writes expected, got %v", fx.tr.calls)
	}
}

func TestJobRejectsSourceOutsideRoots(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	fx.tr.dir = t.TempDir()
	j, _ := fx.store.Create(createRequest{Hash: testHash, Target: fx.dst})
	j = fx.runUntilIdle(t, j.ID)
	if j.Phase != phaseFailed || !strings.Contains(j.Error, "outside the allowed roots") {
		t.Fatalf("phase=%s err=%s", j.Phase, j.Error)
	}
	if _, err := fx.store.Create(createRequest{Hash: testHash, Target: "/etc"}); err == nil {
		t.Error("target outside roots must be rejected at creation")
	}
}

func TestJobVerifyFailureRollsBack(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	fx.tr.failVerify = true
	j, _ := fx.store.Create(createRequest{Hash: testHash, Target: fx.dst, Verify: true, DeleteSource: true})
	j = fx.runUntilIdle(t, j.ID)
	if j.Phase != phaseFailed || !strings.Contains(j.Error, "rolled back") {
		t.Fatalf("phase=%s err=%s", j.Phase, j.Error)
	}
	if fx.tr.dir != fx.src {
		t.Errorf("torrent should point back at source, got %s", fx.tr.dir)
	}
	if !exists(filepath.Join(fx.src, "movie.mkv")) {
		t.Error("source must be kept")
	}
	if fx.tr.status != statusStopped {
		t.Error("torrent must stay stopped after failed verify")
	}
}

func TestRestartDuringCopyDiscardsStaging(t *testing.T) {
	fx := newFixture(t, map[string]string{"Show/e1.mkv": "one", "Show/e2.mkv": "two"})
	j, _ := fx.store.Create(createRequest{Hash: testHash, Target: fx.dst})
	// Simulate a crash mid-copy: persist the job in phase copying with a
	// half-written staging tree, then reopen the store.
	fx.store.update(fx.store.jobs[j.ID], func(j *Job) {
		j.Phase, j.SourceDir, j.Tops, j.TotalBytes = phaseCopying, fx.src, []string{"Show"}, 6
		j.Files = []FileItem{{Rel: "Show/e1.mkv", Size: 3, Done: true}, {Rel: "Show/e2.mkv", Size: 3}}
		j.CopiedBytes = 4
	})
	stale := filepath.Join(fx.dst, "Show"+stagingSuffix, "e1.mkv")
	_ = os.MkdirAll(filepath.Dir(stale), 0o755)
	_ = os.WriteFile(stale, []byte("on"), 0o644)
	// Drain the queue entry of the first store instance.
	<-fx.store.queue
	fx.open(t)

	if exists(stale) {
		t.Fatal("reconcile must discard staging")
	}
	got := fx.runUntilIdle(t, j.ID)
	if got.Phase != phaseDone {
		t.Fatalf("phase=%s err=%s", got.Phase, got.Error)
	}
	if b, _ := os.ReadFile(filepath.Join(fx.dst, "Show/e1.mkv")); string(b) != "one" {
		t.Errorf("e1 content %q", b)
	}
	if !exists(filepath.Join(fx.src, "Show/e2.mkv")) {
		t.Error("source must be kept without delete_source")
	}
}

func TestAuthUsesTransmission(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	h := newServer(newRPC(fx.srv.URL, "u", "p"), fx.roots, fx.store)
	for _, tc := range []struct {
		user, pass string
		want       int
	}{{"u", "p", 200}, {"u", "wrong", 401}, {"", "", 401}} {
		req := httptest.NewRequest("GET", prefix+"/auth/check", nil)
		if tc.user != "" {
			req.SetBasicAuth(tc.user, tc.pass)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s/%s: got %d want %d", tc.user, tc.pass, rec.Code, tc.want)
		}
	}
	req := httptest.NewRequest("POST", prefix+"/jobs", strings.NewReader("hash=x"))
	req.SetBasicAuth("u", "p")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Errorf("form POST should be rejected, got %d", rec.Code)
	}
}

func TestProbeFS(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	roots, _ := newRoots([]string{a, b})
	rep := probeFS(roots)
	for _, r := range rep.Roots {
		if r.Mkdir != "ok" || r.Write != "ok" || r.ExclRejected != "yes" || r.Utimes != "ok" || r.Cleanup != "ok" {
			t.Errorf("probe %+v", r)
		}
	}
	if len(rep.CopyFileRange) != 4 {
		t.Errorf("copy_file_range results: %v", rep.CopyFileRange)
	}
	entries, _ := os.ReadDir(a)
	if len(entries) != 0 {
		t.Errorf("probe left files: %v", entries)
	}
}

func TestJobRateLimit(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": strings.Repeat("x", 3<<20)})
	if _, err := fx.store.Create(createRequest{Hash: testHash, Target: fx.dst, LimitMBps: -1}); err == nil {
		t.Fatal("negative limit must be rejected")
	}
	start := time.Now()
	j, err := fx.store.Create(createRequest{Hash: testHash, Target: fx.dst, LimitMBps: 2})
	if err != nil {
		t.Fatal(err)
	}
	j = fx.runUntilIdle(t, j.ID)
	if j.Phase != phaseDone {
		t.Fatalf("phase=%s err=%s", j.Phase, j.Error)
	}
	// 3 MiB at 2 MiB/s needs at least ~1.5 s of copying.
	if elapsed := j.CopyFinished.Sub(*j.CopyStarted); elapsed < 1400*time.Millisecond {
		t.Errorf("copy took %v, limit not applied (total %v)", elapsed, time.Since(start))
	}
}
