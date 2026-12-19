package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testHash  = "0123456789abcdef0123456789abcdef01234567"
	testHash2 = "fedcba9876543210fedcba9876543210fedcba98"
	testHash3 = "1111111111111111111111111111111111111111"
)

type fakeTorrent struct {
	ID            int
	Name          string
	Hash          string
	Dir           string
	Status        int
	Error         int
	ErrorString   string
	LeftUntilDone int64
	PercentDone   float64
	Files         []rpcFile
	Wanted        []int
}

// fakeTransmission is a stateful stand-in for Transmission's RPC endpoint.
type fakeTransmission struct {
	mu           sync.Mutex
	user, pass   string
	authStatus   int // if non-zero, override auth failure status (e.g. 403)
	torrents     map[string]*fakeTorrent
	failVerify   bool
	onStart      func(*fakeTorrent)
	calls        []string
	sessionCount int
	allRequests  int
}

func newFakeTransmission(defaultTorrent *fakeTorrent) *fakeTransmission {
	ft := &fakeTransmission{
		user:     "u",
		pass:     "p",
		torrents: map[string]*fakeTorrent{},
	}
	if defaultTorrent != nil {
		ft.torrents[defaultTorrent.Hash] = defaultTorrent
	}
	return ft
}

func (f *fakeTransmission) setCreds(u, p string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.user, f.pass = u, p
}

func (f *fakeTransmission) setAuthStatus(code int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authStatus = code
}

func (f *fakeTransmission) sessionGets() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessionCount
}

func (f *fakeTransmission) writeCalls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeTransmission) getTorrent(hash string) *fakeTorrent {
	f.mu.Lock()
	defer f.mu.Unlock()
	t := f.torrents[hash]
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

func (f *fakeTransmission) mutateTorrent(hash string, fn func(*fakeTorrent)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if t := f.torrents[hash]; t != nil {
		fn(t)
	}
}

func (f *fakeTransmission) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.allRequests++
	wantU, wantP, authOverride := f.user, f.pass, f.authStatus
	f.mu.Unlock()

	if r.Header.Get("X-Transmission-Session-Id") != "sid" {
		w.Header().Set("X-Transmission-Session-Id", "sid")
		w.WriteHeader(http.StatusConflict)
		return
	}
	if authOverride != 0 {
		w.WriteHeader(authOverride)
		return
	}
	if u, p, ok := r.BasicAuth(); !ok || u != wantU || p != wantP {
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

	if req.Method == "session-get" {
		f.sessionCount++
	}
	if req.Method != "session-get" && req.Method != "torrent-get" {
		raw, _ := json.Marshal(req.Arguments)
		f.calls = append(f.calls, req.Method+" "+string(raw))
	}

	targetHashes := func() []string {
		rawIDs, ok := req.Arguments["ids"].([]any)
		if !ok {
			out := make([]string, 0, len(f.torrents))
			for h := range f.torrents {
				out = append(out, h)
			}
			return out
		}
		out := make([]string, 0, len(rawIDs))
		for _, v := range rawIDs {
			if s, ok := v.(string); ok {
				out = append(out, strings.ToLower(s))
			}
		}
		return out
	}

	args := map[string]any{}
	switch req.Method {
	case "torrent-stop":
		for _, h := range targetHashes() {
			if t := f.torrents[h]; t != nil {
				t.Status = statusStopped
			}
		}
	case "torrent-start":
		for _, h := range targetHashes() {
			if t := f.torrents[h]; t != nil {
				t.Status = 6
				if f.onStart != nil {
					f.onStart(t)
				}
			}
		}
	case "torrent-set-location":
		if req.Arguments["move"] != false {
			panic("helper sent move != false")
		}
		loc := req.Arguments["location"].(string)
		for _, h := range targetHashes() {
			if t := f.torrents[h]; t != nil {
				t.Dir = loc
			}
		}
	case "torrent-verify":
		for _, h := range targetHashes() {
			if t := f.torrents[h]; t != nil {
				t.Status = statusStopped
				if f.failVerify {
					t.LeftUntilDone = 1
					t.PercentDone = 0.5
				}
			}
		}
	case "torrent-get":
		list := make([]any, 0)
		for _, h := range targetHashes() {
			t := f.torrents[h]
			if t == nil {
				continue
			}
			wanted := t.Wanted
			if wanted == nil && len(t.Files) > 0 {
				wanted = make([]int, len(t.Files))
				for i := range wanted {
					wanted[i] = 1
				}
			}
			list = append(list, map[string]any{
				"id":            t.ID,
				"name":          t.Name,
				"hashString":    t.Hash,
				"downloadDir":   t.Dir,
				"status":        t.Status,
				"error":         t.Error,
				"errorString":   t.ErrorString,
				"leftUntilDone": t.LeftUntilDone,
				"percentDone":   t.PercentDone,
				"files":         t.Files,
				"wanted":        wanted,
			})
		}
		args["torrents"] = list
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "arguments": args})
}

type fixture struct {
	base     string
	src, dst string
	data     string
	tr       *fakeTransmission
	srv      *httptest.Server
	rpc      *RPC
	auth     *Authenticator
	roots    *Roots
	settings *SettingsStore
	store    *JobStore
	api      http.Handler
}

// withCrossFS injects sameDeviceFunc to simulate cross-filesystem moves for the duration of t.
func withCrossFS(t *testing.T) {
	t.Helper()
	orig := sameDeviceFunc
	sameDeviceFunc = func(a, b string) *bool {
		same := false
		return &same
	}
	t.Cleanup(func() { sameDeviceFunc = orig })
}

func newFixture(t *testing.T, files map[string]string) *fixture {
	t.Helper()
	return newFixtureWithRoots(t, files, nil)
}

func newFixtureWithRoots(t *testing.T, files map[string]string, customRoots []string) *fixture {
	t.Helper()
	withCrossFS(t)

	base := t.TempDir()
	fx := &fixture{
		base: base,
		src:  filepath.Join(base, "src"),
		dst:  filepath.Join(base, "dst"),
		data: filepath.Join(base, "var"),
	}
	if err := os.MkdirAll(fx.src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fx.dst, 0o755); err != nil {
		t.Fatal(err)
	}

	mtime := time.Date(2021, 5, 6, 7, 8, 9, 0, time.UTC)
	ft := &fakeTorrent{
		ID:          1,
		Name:        "Movie",
		Hash:        testHash,
		Dir:         fx.src,
		Status:      6,
		PercentDone: 1.0,
	}
	for rel, content := range files {
		p := filepath.Join(fx.src, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(p, mtime, mtime)
		ft.Files = append(ft.Files, rpcFile{Name: rel, Length: int64(len(content))})
		ft.Wanted = append(ft.Wanted, 1)
	}

	fx.tr = newFakeTransmission(ft)
	fx.srv = httptest.NewServer(fx.tr)
	t.Cleanup(fx.srv.Close)

	rootList := customRoots
	if len(rootList) == 0 {
		rootList = []string{fx.src, fx.dst}
	}
	var err error
	if fx.roots, err = newRoots(rootList); err != nil {
		t.Fatal(err)
	}
	fx.open(t)
	return fx
}

func (fx *fixture) addTorrent(t *testing.T, hash, name, dir string, files map[string]string) *fakeTorrent {
	t.Helper()
	ft := &fakeTorrent{
		ID:          len(fx.tr.torrents) + 1,
		Name:        name,
		Hash:        hash,
		Dir:         dir,
		Status:      6,
		PercentDone: 1.0,
	}
	for rel, content := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		ft.Files = append(ft.Files, rpcFile{Name: rel, Length: int64(len(content))})
		ft.Wanted = append(ft.Wanted, 1)
	}
	fx.tr.mu.Lock()
	fx.tr.torrents[hash] = ft
	fx.tr.mu.Unlock()
	return ft
}

func (fx *fixture) open(t *testing.T) {
	t.Helper()
	settings, err := newSettingsStore(filepath.Join(fx.data, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	rpc := newRPC(fx.srv.URL, "u", "p")
	store, err := newJobStore(filepath.Join(fx.data, "jobs"), rpc, fx.roots, settings)
	if err != nil {
		t.Fatal(err)
	}
	// Speed up polling & post-start check in tests while preserving exact logic.
	store.pollInterval = 10 * time.Millisecond
	store.postStartCheckDelay = 10 * time.Millisecond
	store.latencyInterval = 20 * time.Millisecond

	fx.rpc = rpc
	fx.settings = settings
	fx.store = store
	fx.auth = newAuthenticator(rpc)
	fx.api = newAPIServer(fx.auth, fx.roots, fx.settings, fx.store, newPolicyController(fx.data, rpc))
}

func (fx *fixture) submitSingle(t *testing.T, hash, target string, verify, deleteSource bool) *Job {
	t.Helper()
	ds := deleteSource
	resp, err := fx.store.SubmitBatch(context.Background(), BatchRequest{
		Hashes:       []string{hash},
		Target:       target,
		Verify:       verify,
		DeleteSource: &ds,
	})
	if err != nil {
		t.Fatalf("SubmitBatch failed: %v", err)
	}
	if len(resp.Jobs) != 1 {
		t.Fatalf("expected 1 job, got %+v", resp)
	}
	return fx.store.Get(resp.Jobs[0].ID)
}

func (fx *fixture) runUntilIdle(t *testing.T, id string) *Job {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	fx.store.start(ctx)
	defer func() { cancel(); fx.store.wait() }()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if j := fx.store.Get(id); j != nil && terminal(j.Phase) {
			return j
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("job did not finish: %+v", fx.store.Get(id))
	return nil
}

// --- Requirement: 受限的本机服务边界

func TestRPCMethodWhitelistAndMoveFalse(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	ctx := context.Background()

	// Disallowed method must fail BEFORE hitting HTTP server.
	if err := fx.rpc.Call(ctx, "torrent-remove", map[string]any{"ids": []string{testHash}}, nil); err == nil {
		t.Fatal("disallowed RPC method should fail")
	}
	// torrent-set-location with move:true must fail BEFORE hitting HTTP server.
	if err := fx.rpc.Call(ctx, "torrent-set-location", map[string]any{"ids": []string{testHash}, "location": fx.dst, "move": true}, nil); err == nil {
		t.Fatal("torrent-set-location move:true should fail")
	}
	// torrent-set-location without move must fail BEFORE hitting HTTP server.
	if err := fx.rpc.Call(ctx, "torrent-set-location", map[string]any{"ids": []string{testHash}, "location": fx.dst}, nil); err == nil {
		t.Fatal("torrent-set-location without move:false should fail")
	}
	fx.tr.mu.Lock()
	reqs := fx.tr.allRequests
	fx.tr.mu.Unlock()
	if reqs != 0 {
		t.Fatalf("rejected RPC calls must fail before sending HTTP requests; got %d requests", reqs)
	}
}

func TestPreflightAndSubmitRejectOutsideRoots(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	outside := t.TempDir()
	symlinkEscape := filepath.Join(fx.dst, "escape")
	if err := os.Symlink(outside, symlinkEscape); err != nil {
		t.Fatal(err)
	}

	// Target outside roots & symlink escape.
	for _, tgt := range []string{outside, symlinkEscape, filepath.Join(symlinkEscape, "sub")} {
		pf, err := fx.store.Preflight(context.Background(), []string{testHash}, tgt)
		if err != nil {
			t.Fatal(err)
		}
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonTargetOutsideRoots {
			t.Fatalf("target=%q got %+v, want target_outside_roots", tgt, pf.Items[0])
		}
		if _, err := fx.store.SubmitBatch(context.Background(), BatchRequest{Hashes: []string{testHash}, Target: tgt}); err == nil {
			t.Fatalf("submit with outside target %q must fail", tgt)
		}
	}

	// Source outside roots.
	fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) { ft.Dir = outside })
	pf, err := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
	if err != nil {
		t.Fatal(err)
	}
	if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonSourceOutsideRoots {
		t.Fatalf("source outside roots got %+v", pf.Items[0])
	}
	if len(fx.tr.writeCalls()) != 0 {
		t.Fatalf("expected 0 RPC write calls, got %v", fx.tr.writeCalls())
	}
}

// --- Requirement: 授权根可用性独立于启动

func TestRootMissingAtStartupThenMountedAllowsRelocation(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(base, "src")
	usb := filepath.Join(base, "usb-unmounted")
	if err := os.Mkdir(src, 0o755); err != nil {
		t.Fatal(err)
	}
	fx := newFixtureWithRoots(t, map[string]string{}, []string{src, usb})
	// Put file into src root.
	fx.addTorrent(t, testHash2, "Film", src, map[string]string{"film.mkv": "video"})

	// Before mount: status reports missing, preflight returns root_unavailable.
	rec := doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "p", "")
	if !strings.Contains(rec.Body.String(), `"missing"`) {
		t.Fatalf("expected missing root in status: %s", rec.Body.String())
	}
	pf, err := fx.store.Preflight(context.Background(), []string{testHash2}, filepath.Join(usb, "movies"))
	if err != nil {
		t.Fatal(err)
	}
	if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonRootUnavailable {
		t.Fatalf("expected root_unavailable before mount, got %+v", pf.Items[0])
	}

	// Mount USB root -> status ok, preflight helper, job completes.
	if err := os.Mkdir(usb, 0o755); err != nil {
		t.Fatal(err)
	}
	pf, err = fx.store.Preflight(context.Background(), []string{testHash2}, filepath.Join(usb, "movies"))
	if err != nil {
		t.Fatal(err)
	}
	if pf.Items[0].Route != routeHelper {
		t.Fatalf("expected helper after mount, got %+v", pf.Items[0])
	}
	j := fx.submitSingle(t, testHash2, filepath.Join(usb, "movies"), false, false)
	done := fx.runUntilIdle(t, j.ID)
	if done.Phase != phaseDone {
		t.Fatalf("phase=%s err=%s", done.Phase, done.Error)
	}
}

// --- Requirement: 只读预检与路由判定

func TestPreflightEligibleHelperIsReadOnly(t *testing.T) {
	fx := newFixture(t, map[string]string{"Movie/a.mkv": "1234567890"})
	newTarget := filepath.Join(fx.dst, "nested-not-created-yet")

	pf, err := fx.store.Preflight(context.Background(), []string{testHash}, newTarget)
	if err != nil {
		t.Fatal(err)
	}
	if pf.Summary.Helper != 1 || pf.Items[0].Route != routeHelper || pf.Items[0].Bytes != 10 {
		t.Fatalf("unexpected preflight result: %+v", pf)
	}
	if pf.TargetFreeBytes == nil || *pf.TargetFreeBytes <= 0 {
		t.Fatalf("expected positive target_free_bytes, got %v", pf.TargetFreeBytes)
	}
	// Preflight MUST NOT create target directory or call write RPCs.
	if exists(newTarget) {
		t.Fatal("preflight must be read-only and not create target directory")
	}
	if len(fx.tr.writeCalls()) != 0 {
		t.Fatalf("preflight must not call RPC write methods, got %v", fx.tr.writeCalls())
	}
}

func TestPreflightAllRoutesAndReasons(t *testing.T) {
	t.Run("native_same_fs", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		// Use real stat(2) st_dev on two directories inside the same TempDir.
		sameDeviceFunc = defaultSameDevice
		pf, err := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
		if err != nil {
			t.Fatal(err)
		}
		if pf.Items[0].Route != routeNativeSameFS || pf.Items[0].Reason != "" {
			t.Fatalf("expected native_same_fs, got %+v", pf.Items[0])
		}
	})

	t.Run("incomplete", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) { ft.LeftUntilDone = 1; ft.PercentDone = 0.75 })
		pf, _ := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonIncomplete {
			t.Fatalf("got %+v", pf.Items[0])
		}
	})

	t.Run("partial_selection", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"Show/e1.mkv": "one", "Show/e2.mkv": "two"})
		fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) { ft.Wanted = []int{1, 0} })
		pf, _ := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonPartialSelection {
			t.Fatalf("got %+v", pf.Items[0])
		}
	})

	t.Run("error", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) { ft.Error = 3; ft.ErrorString = "disk error" })
		pf, _ := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonError {
			t.Fatalf("got %+v", pf.Items[0])
		}
	})

	t.Run("checking", func(t *testing.T) {
		for _, st := range []int{statusCheckWait, statusChecking} {
			fx := newFixture(t, map[string]string{"movie.mkv": "data"})
			fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) { ft.Status = st })
			pf, _ := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
			if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonChecking {
				t.Fatalf("status=%d got %+v", st, pf.Items[0])
			}
		}
	})

	t.Run("target_exists", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		_ = os.WriteFile(filepath.Join(fx.dst, "movie.mkv"), []byte("existing"), 0o644)
		pf, _ := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonTargetExists {
			t.Fatalf("got %+v", pf.Items[0])
		}
	})

	t.Run("no_space_256MiB_and_1pct", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		origSpace := availSpaceFunc
		t.Cleanup(func() { availSpaceFunc = origSpace })

		// 4 bytes needs 4 + 256 MiB; provide 256 MiB exactly -> no_space.
		availSpaceFunc = func(string) (int64, error) { return 256 << 20, nil }
		pf, _ := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonNoSpace {
			t.Fatalf("expected no_space under 256MiB margin, got %+v", pf.Items[0])
		}

		// Verify 1% margin formula for large torrents (> 25.6 GiB).
		const big = int64(50) << 30 // 50 GiB -> 1% = 512 MiB > 256 MiB
		if want := big + big/100; requiredSpace(big) != want {
			t.Fatalf("requiredSpace(50GiB)=%d want=%d", requiredSpace(big), want)
		}
	})

	t.Run("missing_files", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		_ = os.Remove(filepath.Join(fx.src, "movie.mkv"))
		pf, _ := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonMissingFiles {
			t.Fatalf("got %+v", pf.Items[0])
		}
	})

	t.Run("already_there", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		pf, _ := fx.store.Preflight(context.Background(), []string{testHash}, fx.src)
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonAlreadyThere {
			t.Fatalf("got %+v", pf.Items[0])
		}
	})

	t.Run("busy", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		_ = fx.submitSingle(t, testHash, fx.dst, false, false)
		pf, _ := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonBusy {
			t.Fatalf("got %+v", pf.Items[0])
		}
	})

	t.Run("root_unavailable_denied", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("running as root")
		}
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		_ = os.Chmod(fx.dst, 0o000)
		t.Cleanup(func() { _ = os.Chmod(fx.dst, 0o755) })
		pf, _ := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonRootUnavailable {
			t.Fatalf("got %+v", pf.Items[0])
		}
	})

	t.Run("disabled", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		off := false
		_, _ = fx.settings.Update(SettingsPatch{Enabled: &off})
		pf, _ := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonDisabled {
			t.Fatalf("got %+v", pf.Items[0])
		}
	})
}

// --- Requirement: 安全的复制与发布

func TestJobCopyVerifyReadbackAndMtimeWarning(t *testing.T) {
	fx := newFixture(t, map[string]string{
		"Movie/a.mkv":     strings.Repeat("a", 5<<20+7),
		"Movie/sub/b.srt": "subs",
	})
	var fadviseCalls atomic.Int32
	origFadvise := dropPageCacheFunc
	dropPageCacheFunc = func(f *os.File) {
		fadviseCalls.Add(1)
		origFadvise(f)
	}
	t.Cleanup(func() { dropPageCacheFunc = origFadvise })

	// Test mtime preservation failure (non-fatal warning + counter).
	origChtimes := chtimesFunc
	chtimesFunc = func(string, time.Time, time.Time) error { return os.ErrPermission }
	t.Cleanup(func() { chtimesFunc = origChtimes })

	j := fx.submitSingle(t, testHash, fx.dst, true, true)
	done := fx.runUntilIdle(t, j.ID)
	if done.Phase != phaseDone {
		t.Fatalf("phase=%s err=%s events=%+v", done.Phase, done.Error, done.Events)
	}
	if done.Readback != "sha256" || fadviseCalls.Load() != 2 {
		t.Fatalf("readback=%q fadviseCalls=%d", done.Readback, fadviseCalls.Load())
	}
	if done.MtimeNotKept != 2 || len(done.Warnings) == 0 {
		t.Fatalf("expected mtime_not_kept=2 with warning, got count=%d warnings=%v", done.MtimeNotKept, done.Warnings)
	}
	got, err := os.ReadFile(filepath.Join(fx.dst, "Movie/a.mkv"))
	if err != nil || len(got) != 5<<20+7 {
		t.Fatalf("target content: %v len=%d", err, len(got))
	}
	if exists(filepath.Join(fx.dst, "Movie"+stagingSuffix)) {
		t.Error("staging left behind")
	}
	if exists(filepath.Join(fx.src, "Movie")) {
		t.Error("source directory should be removed")
	}
}

func TestStepPreflightRecheckRejectsChangedTorrent(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	newTarget := filepath.Join(fx.dst, "should-not-be-created")
	j := fx.submitSingle(t, testHash, newTarget, false, false)

	// Torrent becomes incomplete after submission and before execution preflight.
	fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) { ft.LeftUntilDone = 2; ft.PercentDone = 0.5 })
	done := fx.runUntilIdle(t, j.ID)
	if done.Phase != phaseFailed || !strings.Contains(done.Error, reasonIncomplete) {
		t.Fatalf("expected failed(incomplete), got phase=%s err=%s", done.Phase, done.Error)
	}
	if exists(newTarget) {
		t.Fatal("failed stepPreflight must not create target directory")
	}
	if len(fx.tr.writeCalls()) != 0 {
		t.Fatalf("failed stepPreflight must not call RPC write methods: %v", fx.tr.writeCalls())
	}
}

func TestJobPublishConflictRefusesOverwrite(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "original-source"})
	j := fx.submitSingle(t, testHash, fx.dst, false, false)

	// Place job directly into publishing with valid staging, while a conflicting
	// target file appeared during copy.
	staging := filepath.Join(fx.dst, "movie.mkv"+stagingSuffix)
	final := filepath.Join(fx.dst, "movie.mkv")
	if err := os.WriteFile(staging, []byte("original-source"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(final, []byte("do-not-overwrite"), 0o644); err != nil {
		t.Fatal(err)
	}
	fx.store.mu.Lock()
	fx.store.jobs[j.ID].Phase = phasePublishing
	_ = fx.store.saveLocked(fx.store.jobs[j.ID])
	fx.store.mu.Unlock()

	done := fx.runUntilIdle(t, j.ID)
	if done.Phase != phaseFailed {
		t.Fatalf("expected failed on publish conflict, got phase=%s err=%s", done.Phase, done.Error)
	}
	if b, _ := os.ReadFile(final); string(b) != "do-not-overwrite" {
		t.Fatalf("existing target was modified: %q", string(b))
	}
	if exists(staging) {
		t.Fatal("staging should be cleaned after publish failure")
	}
	if fx.tr.getTorrent(testHash).Dir != fx.src || len(fx.tr.writeCalls()) != 0 {
		t.Fatalf("torrent must remain untouched: dir=%s calls=%v", fx.tr.getTorrent(testHash).Dir, fx.tr.writeCalls())
	}
}

func TestJobCopyWriteErrorCleansStaging(t *testing.T) {
	fx := newFixture(t, map[string]string{"Show/e1.mkv": "one", "Show/e2.mkv": "two"})
	j := fx.submitSingle(t, testHash, fx.dst, false, false)

	// Pre-create a conflicting staging file for e2.mkv inside Show.twui-partial
	// AFTER preflight by advancing straight to copying, triggering O_EXCL failure mid-copy.
	conflictStaging := filepath.Join(fx.dst, "Show"+stagingSuffix, "e2.mkv")
	if err := os.MkdirAll(filepath.Dir(conflictStaging), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conflictStaging, []byte("preexisting"), 0o644); err != nil {
		t.Fatal(err)
	}
	fx.store.mu.Lock()
	fx.store.jobs[j.ID].Phase = phaseCopying
	_ = fx.store.saveLocked(fx.store.jobs[j.ID])
	fx.store.mu.Unlock()

	done := fx.runUntilIdle(t, j.ID)
	if done.Phase != phaseFailed {
		t.Fatalf("expected failed on copy write error, got phase=%s err=%s", done.Phase, done.Error)
	}
	if exists(filepath.Join(fx.dst, "Show"+stagingSuffix)) {
		t.Fatal("staging should be cleaned after copy write error")
	}
	if len(fx.tr.writeCalls()) != 0 {
		t.Fatalf("no RPC write methods should be called on copy error, got %v", fx.tr.writeCalls())
	}
	if !exists(filepath.Join(fx.src, "Show/e1.mkv")) || !exists(filepath.Join(fx.src, "Show/e2.mkv")) {
		t.Fatal("source files must remain intact")
	}
}

// --- Requirement: 切换与恢复运行状态

func TestJobSwitchAndRestoreRunState(t *testing.T) {
	t.Run("running_torrent_restored", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, true, false)
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseDone {
			t.Fatalf("phase=%s err=%s", done.Phase, done.Error)
		}
		tr := fx.tr.getTorrent(testHash)
		if tr.Dir != fx.dst || tr.Status != 6 {
			t.Fatalf("dir=%s status=%d", tr.Dir, tr.Status)
		}
		want := []string{"torrent-stop", "torrent-set-location", "torrent-verify", "torrent-start"}
		calls := fx.tr.writeCalls()
		if len(calls) != len(want) {
			t.Fatalf("calls=%v want=%v", calls, want)
		}
		for i, w := range want {
			if !strings.HasPrefix(calls[i], w+" ") {
				t.Errorf("call[%d]=%s want %s", i, calls[i], w)
			}
		}
	})

	t.Run("stopped_torrent_stays_stopped", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) { ft.Status = statusStopped })
		j := fx.submitSingle(t, testHash, fx.dst, false, false)
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseDone {
			t.Fatalf("phase=%s err=%s", done.Phase, done.Error)
		}
		tr := fx.tr.getTorrent(testHash)
		if tr.Dir != fx.dst || tr.Status != statusStopped {
			t.Fatalf("stopped torrent should stay stopped at target: dir=%s status=%d", tr.Dir, tr.Status)
		}
		for _, c := range fx.tr.writeCalls() {
			if strings.HasPrefix(c, "torrent-start") {
				t.Fatalf("stopped torrent must not be started: %v", fx.tr.writeCalls())
			}
		}
	})
}

func TestJobExternalMutationTriggersNeedsReview(t *testing.T) {
	t.Run("downloadDir_changed", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)
		// Publish manually and move torrent elsewhere before switching.
		_ = os.WriteFile(filepath.Join(fx.dst, "movie.mkv"), []byte("data"), 0o644)
		fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) { ft.Dir = filepath.Join(fx.base, "other") })
		fx.store.mu.Lock()
		fx.store.jobs[j.ID].Phase = phaseSwitching
		_ = fx.store.saveLocked(fx.store.jobs[j.ID])
		fx.store.mu.Unlock()

		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseReview {
			t.Fatalf("expected needs_review, got phase=%s err=%s", done.Phase, done.Error)
		}
		if len(fx.tr.writeCalls()) != 0 {
			t.Fatalf("must not switch when downloadDir changed: %v", fx.tr.writeCalls())
		}
	})

	t.Run("file_list_changed", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)
		_ = os.WriteFile(filepath.Join(fx.dst, "movie.mkv"), []byte("data"), 0o644)
		// Another client renamed a file in the torrent.
		fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) {
			ft.Files = []rpcFile{{Name: "renamed.mkv", Length: 4}}
		})
		fx.store.mu.Lock()
		fx.store.jobs[j.ID].Phase = phaseSwitching
		_ = fx.store.saveLocked(fx.store.jobs[j.ID])
		fx.store.mu.Unlock()

		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseReview {
			t.Fatalf("expected needs_review on file list change, got phase=%s err=%s", done.Phase, done.Error)
		}
		if len(fx.tr.writeCalls()) != 0 {
			t.Fatalf("must not switch when file list changed: %v", fx.tr.writeCalls())
		}
	})
}

func TestJobVerifyFailureRollsBack(t *testing.T) {
	t.Run("single_file", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		fx.tr.failVerify = true
		j := fx.submitSingle(t, testHash, fx.dst, true, true)
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseFailed || !strings.Contains(done.Error, "rolled back") {
			t.Fatalf("phase=%s err=%s", done.Phase, done.Error)
		}
		tr := fx.tr.getTorrent(testHash)
		if tr.Dir != fx.src {
			t.Errorf("torrent should point back at source, got %s", tr.Dir)
		}
		if tr.Status != statusStopped {
			t.Errorf("torrent must stay stopped after failed verify, got status=%d", tr.Status)
		}
		if !exists(filepath.Join(fx.src, "movie.mkv")) {
			t.Error("source must not be deleted on failed verify")
		}
		wantTarget := filepath.Join(fx.dst, "movie.mkv")
		if !exists(wantTarget) {
			t.Error("published target copy must not be auto-deleted on verify rollback")
		}
		if len(done.ResidualFiles) != 1 || done.ResidualFiles[0] != wantTarget {
			t.Fatalf("residual_files=%v want=[%s]", done.ResidualFiles, wantTarget)
		}
		hasEvent := false
		for _, ev := range done.Events {
			if strings.Contains(ev.Msg, "目标目录副本已保留，确认无用后可手动删除") {
				hasEvent = true
				break
			}
		}
		if !hasEvent {
			t.Fatalf("expected rollback retention event, got events=%+v", done.Events)
		}
	})

	t.Run("multi_file_top_entry", func(t *testing.T) {
		fx := newFixture(t, map[string]string{
			"Show/e1.mkv": "one",
			"Show/e2.mkv": "two",
		})
		fx.tr.failVerify = true
		j := fx.submitSingle(t, testHash, fx.dst, true, true)
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseFailed {
			t.Fatalf("phase=%s err=%s", done.Phase, done.Error)
		}
		wantTarget := filepath.Join(fx.dst, "Show")
		if !exists(wantTarget) {
			t.Error("published target directory must not be auto-deleted on verify rollback")
		}
		if len(done.ResidualFiles) != 1 || done.ResidualFiles[0] != wantTarget {
			t.Fatalf("residual_files=%v want=[%s]", done.ResidualFiles, wantTarget)
		}
	})
}

func TestTransmissionErrorSemantics(t *testing.T) {
	hasEventContaining := func(events []Event, substr string) bool {
		for _, ev := range events {
			if strings.Contains(ev.Msg, substr) {
				return true
			}
		}
		return false
	}

	t.Run("preflight_tracker_warning_and_error_route_helper", func(t *testing.T) {
		for _, tc := range []struct {
			code int
			msg  string
		}{
			{trErrTrackerWarning, "Tracker warning: unregistered"},
			{trErrTrackerError, "Tracker gave HTTP response code 502"},
		} {
			fx := newFixture(t, map[string]string{"movie.mkv": "data"})
			fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) {
				ft.Error = tc.code
				ft.ErrorString = tc.msg
			})
			pf, err := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
			if err != nil {
				t.Fatal(err)
			}
			if pf.Items[0].Route != routeHelper || pf.Items[0].Reason != "" {
				t.Fatalf("error=%d expected route=helper, got %+v", tc.code, pf.Items[0])
			}
		}
	})

	t.Run("preflight_local_error_rejected", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) {
			ft.Error = trErrLocal
			ft.ErrorString = "No data found!"
		})
		pf, err := fx.store.Preflight(context.Background(), []string{testHash}, fx.dst)
		if err != nil {
			t.Fatal(err)
		}
		if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonError {
			t.Fatalf("error=3 expected unsupported/error, got %+v", pf.Items[0])
		}
	})

	t.Run("post_start_tracker_error_completes_and_cleans_source", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		const trackerErrMsg = "Tracker gave HTTP response code 502"
		fx.tr.onStart = func(ft *fakeTorrent) {
			ft.Error = trErrTrackerError
			ft.ErrorString = trackerErrMsg
		}
		j := fx.submitSingle(t, testHash, fx.dst, false, true)
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseDone {
			t.Fatalf("expected done with tracker error=2, got phase=%s err=%s", done.Phase, done.Error)
		}
		if exists(filepath.Join(fx.src, "movie.mkv")) {
			t.Fatal("source file should be deleted when torrent only has tracker error=2")
		}
		if !exists(filepath.Join(fx.dst, "movie.mkv")) {
			t.Fatal("target file must exist")
		}
		if !hasEventContaining(done.Events, trackerErrMsg) {
			t.Fatalf("expected tracker errorString %q in events, got %+v", trackerErrMsg, done.Events)
		}
	})

	t.Run("post_start_local_error_needs_review_and_keeps_source", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		const localErrMsg = "No data found! Ensure your drives are connected"
		fx.tr.onStart = func(ft *fakeTorrent) {
			ft.Error = trErrLocal
			ft.ErrorString = localErrMsg
		}
		j := fx.submitSingle(t, testHash, fx.dst, false, true)
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseReview {
			t.Fatalf("expected needs_review on local error=3, got phase=%s err=%s", done.Phase, done.Error)
		}
		if !strings.Contains(done.Error, localErrMsg) {
			t.Fatalf("expected local error message in job error, got %q", done.Error)
		}
		if !exists(filepath.Join(fx.src, "movie.mkv")) {
			t.Fatal("source file must NOT be deleted when torrent reports local error=3")
		}
	})

	t.Run("preexisting_tracker_warning_passes_verify_and_cleans_source", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		const warnMsg = "Tracker warning: scrape failed"
		fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) {
			ft.Error = trErrTrackerWarning
			ft.ErrorString = warnMsg
		})
		j := fx.submitSingle(t, testHash, fx.dst, true, true)
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseDone {
			t.Fatalf("expected done with tracker warning=1, got phase=%s err=%s", done.Phase, done.Error)
		}
		if exists(filepath.Join(fx.src, "movie.mkv")) {
			t.Fatal("source file should be deleted when torrent only has tracker warning=1")
		}
		if !hasEventContaining(done.Events, warnMsg) {
			t.Fatalf("expected tracker warning %q in events, got %+v", warnMsg, done.Events)
		}
	})
}

// --- Requirement: 源文件清理

func TestJobCleanSourcePreservesForeignFilesAndEaDir(t *testing.T) {
	fx := newFixture(t, map[string]string{
		"Movie/a.mkv":     "video",
		"Movie/sub/b.srt": "subs",
	})
	// Add Synology @eaDir inside Movie/ that does not belong to the torrent.
	eaFile := filepath.Join(fx.src, "Movie", "@eaDir", "thumb.jpg")
	if err := os.MkdirAll(filepath.Dir(eaFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(eaFile, []byte("thumb"), 0o644); err != nil {
		t.Fatal(err)
	}

	j := fx.submitSingle(t, testHash, fx.dst, false, true)
	done := fx.runUntilIdle(t, j.ID)
	if done.Phase != phaseDone {
		t.Fatalf("phase=%s err=%s", done.Phase, done.Error)
	}
	if exists(filepath.Join(fx.src, "Movie/a.mkv")) || exists(filepath.Join(fx.src, "Movie/sub")) {
		t.Fatal("torrent files and empty subdirs must be removed")
	}
	if !exists(eaFile) {
		t.Fatal("@eaDir foreign file must be preserved")
	}
}

func TestJobCleanSourceDeleteFailureEndsWithWarnings(t *testing.T) {
	fx := newFixture(t, map[string]string{
		"Movie/a.mkv": "video",
		"Movie/b.srt": "subs",
	})
	failPath := filepath.Join(fx.src, "Movie", "a.mkv")
	fx.store.removeFileFunc = func(p string) error {
		if p == failPath {
			return errors.New("simulated EACCES")
		}
		return os.Remove(p)
	}

	j := fx.submitSingle(t, testHash, fx.dst, false, true)
	done := fx.runUntilIdle(t, j.ID)
	if done.Phase != phaseDoneWithWarnings {
		t.Fatalf("expected done_with_warnings, got phase=%s err=%s", done.Phase, done.Error)
	}
	if len(done.ResidualFiles) != 1 || done.ResidualFiles[0] != failPath {
		t.Fatalf("residual_files=%v want=[%s]", done.ResidualFiles, failPath)
	}
	// Torrent must still be switched to target, and other file was removed.
	if fx.tr.getTorrent(testHash).Dir != fx.dst {
		t.Fatalf("torrent should remain at target")
	}
	if exists(filepath.Join(fx.src, "Movie", "b.srt")) {
		t.Fatal("other source file should still have been removed")
	}
}

// --- Requirement: 持久化作业与重启对账

func TestRestartReconcileQueuedPreflightCopying(t *testing.T) {
	fx := newFixture(t, map[string]string{"Show/e1.mkv": "one", "Show/e2.mkv": "two"})
	fx.addTorrent(t, testHash2, "QueuedMovie", fx.src, map[string]string{"q.mkv": "queued"})

	jCopy := fx.submitSingle(t, testHash, fx.dst, false, false)
	jQueued := fx.submitSingle(t, testHash2, fx.dst, false, false)

	// Simulate crash during preflight for jPre and mid-copy for jCopy with half-written staging.
	fx.addTorrent(t, testHash3, "PreMovie", fx.src, map[string]string{"pre.mkv": "pre"})
	jPre := fx.submitSingle(t, testHash3, fx.dst, false, false)

	fx.store.mu.Lock()
	jc := fx.store.jobs[jCopy.ID]
	jc.Phase = phaseCopying
	jc.Files[0].Done = true
	jc.CopiedBytes = 3
	_ = fx.store.saveLocked(jc)

	jp := fx.store.jobs[jPre.ID]
	jp.Phase = phasePreflight
	_ = fx.store.saveLocked(jp)
	fx.store.mu.Unlock()

	stale := filepath.Join(fx.dst, "Show"+stagingSuffix, "e1.mkv")
	_ = os.MkdirAll(filepath.Dir(stale), 0o755)
	_ = os.WriteFile(stale, []byte("on"), 0o644)
	stalePre := filepath.Join(fx.dst, "pre.mkv"+stagingSuffix)
	_ = os.WriteFile(stalePre, []byte("pr"), 0o644)

	// Reopen store (simulating restart).
	fx.open(t)

	if exists(stale) || exists(stalePre) {
		t.Fatal("reconcile must discard staging from interrupted copying/preflight jobs")
	}
	if len(fx.tr.writeCalls()) != 0 {
		t.Fatalf("reconcile of copying/preflight/queued must not call RPC write methods: %v", fx.tr.writeCalls())
	}
	if got := fx.store.Get(jCopy.ID); got.Phase != phaseQueued || got.CopiedBytes != 0 {
		t.Fatalf("expected jCopy reset to queued with 0 bytes, got phase=%s copied=%d", got.Phase, got.CopiedBytes)
	}
	if got := fx.store.Get(jPre.ID); got.Phase != phaseQueued {
		t.Fatalf("expected jPre reset to queued, got %s", got.Phase)
	}
	if got := fx.store.Get(jQueued.ID); got.Phase != phaseQueued {
		t.Fatalf("expected jQueued to stay queued, got %s", got.Phase)
	}

	// All three jobs should now execute cleanly to done.
	ctx, cancel := context.WithCancel(context.Background())
	fx.store.start(ctx)
	defer func() { cancel(); fx.store.wait() }()

	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		a, b, c := fx.store.Get(jCopy.ID), fx.store.Get(jQueued.ID), fx.store.Get(jPre.ID)
		if terminal(a.Phase) && terminal(b.Phase) && terminal(c.Phase) {
			if a.Phase != phaseDone || b.Phase != phaseDone || c.Phase != phaseDone {
				t.Fatalf("unexpected phases: copy=%s(%s) queued=%s(%s) pre=%s(%s)", a.Phase, a.Error, b.Phase, b.Error, c.Phase, c.Error)
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("reconciled jobs did not finish")
}

func TestRestartReconcilePostCopyPhases(t *testing.T) {
	t.Run("publishing_complete_advances_to_switching", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)
		_ = os.WriteFile(filepath.Join(fx.dst, "movie.mkv"), []byte("data"), 0o644)
		fx.store.mu.Lock()
		fx.store.jobs[j.ID].Phase = phasePublishing
		_ = fx.store.saveLocked(fx.store.jobs[j.ID])
		fx.store.mu.Unlock()

		fx.open(t)
		if got := fx.store.Get(j.ID); got.Phase != phaseSwitching {
			t.Fatalf("expected publishing->switching, got %s", got.Phase)
		}
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseDone {
			t.Fatalf("phase=%s err=%s", done.Phase, done.Error)
		}
	})

	t.Run("publishing_incomplete_goes_needs_review", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)
		// Neither final nor staging complete -> needs_review.
		fx.store.mu.Lock()
		fx.store.jobs[j.ID].Phase = phasePublishing
		_ = fx.store.saveLocked(fx.store.jobs[j.ID])
		fx.store.mu.Unlock()

		fx.open(t)
		if got := fx.store.Get(j.ID); got.Phase != phaseReview {
			t.Fatalf("expected needs_review, got %s", got.Phase)
		}
	})

	t.Run("switching_already_moved_resumes_idempotently", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, false, true)
		_ = os.WriteFile(filepath.Join(fx.dst, "movie.mkv"), []byte("data"), 0o644)
		// Transmission already switched and stopped before crash.
		fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) {
			ft.Dir = fx.dst
			ft.Status = statusStopped
		})
		fx.store.mu.Lock()
		jj := fx.store.jobs[j.ID]
		jj.Phase = phaseSwitching
		jj.SwitchSeen = true
		jj.WasRunning = true
		_ = fx.store.saveLocked(jj)
		fx.store.mu.Unlock()

		fx.open(t)
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseDone {
			t.Fatalf("phase=%s err=%s", done.Phase, done.Error)
		}
		// Should NOT have called torrent-set-location again, only torrent-start.
		for _, c := range fx.tr.writeCalls() {
			if strings.HasPrefix(c, "torrent-set-location") {
				t.Fatalf("should not repeat set-location on idempotent restart: %v", fx.tr.writeCalls())
			}
		}
		if fx.tr.getTorrent(testHash).Status != 6 || exists(filepath.Join(fx.src, "movie.mkv")) {
			t.Fatalf("expected torrent restarted and source cleaned")
		}
	})

	t.Run("verifying_and_starting_resume_idempotently", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, true, false)
		_ = os.WriteFile(filepath.Join(fx.dst, "movie.mkv"), []byte("data"), 0o644)
		fx.tr.mutateTorrent(testHash, func(ft *fakeTorrent) {
			ft.Dir = fx.dst
			ft.Status = statusStopped
		})
		fx.store.mu.Lock()
		jj := fx.store.jobs[j.ID]
		jj.Phase = phaseVerifying
		jj.SwitchSeen = true
		jj.WasRunning = true
		_ = fx.store.saveLocked(jj)
		fx.store.mu.Unlock()

		fx.open(t)
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseDone {
			t.Fatalf("verifying restart phase=%s err=%s", done.Phase, done.Error)
		}
		if fx.tr.getTorrent(testHash).Status != 6 {
			t.Fatalf("expected torrent restarted after verifying resume")
		}
	})

	t.Run("cleaning_mismatch_goes_needs_review", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, false, true)
		// Torrent does NOT point at target -> cleaning must refuse and go needs_review.
		fx.store.mu.Lock()
		fx.store.jobs[j.ID].Phase = phaseCleaning
		_ = fx.store.saveLocked(fx.store.jobs[j.ID])
		fx.store.mu.Unlock()

		fx.open(t)
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseReview {
			t.Fatalf("expected needs_review, got %s", done.Phase)
		}
		if !exists(filepath.Join(fx.src, "movie.mkv")) {
			t.Fatal("source must NOT be deleted when torrent does not point at target")
		}
	})
}

func TestHistoryRetentionByAgeAndCount(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	now := time.Now()
	fx.store.retentionMaxCount = 3
	fx.store.retentionMaxAge = 30 * 24 * time.Hour
	fx.store.nowFunc = func() time.Time { return now }

	// Seed 1 active job, 1 expired terminal job (31 days old), 2 old unacknowledged abnormal jobs,
	// 1 expired acknowledged abnormal job, and 5 recent terminal jobs, plus batch records.
	fx.store.mu.Lock()
	active := &Job{ID: "active-1", BatchID: "b-active", Hash: testHash, Phase: phaseQueued, CreatedAt: now.Add(-40 * 24 * time.Hour), UpdatedAt: now.Add(-40 * 24 * time.Hour), Events: []Event{}}
	fx.store.jobs[active.ID] = active
	_ = writeJSONAtomic(filepath.Join(fx.store.dir, active.ID+".json"), active, 0o600)

	expired := &Job{ID: "expired-1", BatchID: "b-expired", Hash: testHash2, Phase: phaseDone, CreatedAt: now.Add(-31 * 24 * time.Hour), UpdatedAt: now.Add(-31 * 24 * time.Hour), Events: []Event{}}
	fx.store.jobs[expired.ID] = expired
	_ = writeJSONAtomic(filepath.Join(fx.store.dir, expired.ID+".json"), expired, 0o600)

	unackedOldFail := &Job{ID: "unacked-fail", BatchID: "b-unacked", Hash: testHash2, Phase: phaseFailed, Error: "boom", CreatedAt: now.Add(-45 * 24 * time.Hour), UpdatedAt: now.Add(-45 * 24 * time.Hour), Events: []Event{}}
	fx.store.jobs[unackedOldFail.ID] = unackedOldFail
	_ = writeJSONAtomic(filepath.Join(fx.store.dir, unackedOldFail.ID+".json"), unackedOldFail, 0o600)

	unackedOldWarn := &Job{ID: "unacked-warn", BatchID: "b-unacked", Hash: testHash3, Phase: phaseDoneWithWarnings, Warnings: []string{"w"}, CreatedAt: now.Add(-40 * 24 * time.Hour), UpdatedAt: now.Add(-40 * 24 * time.Hour), Events: []Event{}}
	fx.store.jobs[unackedOldWarn.ID] = unackedOldWarn
	_ = writeJSONAtomic(filepath.Join(fx.store.dir, unackedOldWarn.ID+".json"), unackedOldWarn, 0o600)

	ackedAt := now.Add(-1 * time.Hour)
	ackedOldReview := &Job{ID: "acked-review", BatchID: "b-acked", Hash: testHash3, Phase: phaseReview, AcknowledgedAt: &ackedAt, CreatedAt: now.Add(-35 * 24 * time.Hour), UpdatedAt: now.Add(-35 * 24 * time.Hour), Events: []Event{}}
	fx.store.jobs[ackedOldReview.ID] = ackedOldReview
	_ = writeJSONAtomic(filepath.Join(fx.store.dir, ackedOldReview.ID+".json"), ackedOldReview, 0o600)

	for i := 1; i <= 5; i++ {
		ts := now.Add(-time.Duration(6-i) * time.Hour)
		j := &Job{ID: fmt.Sprintf("term-%d", i), BatchID: fmt.Sprintf("b-term-%d", i), Hash: testHash3, Phase: phaseDone, CreatedAt: ts, UpdatedAt: ts, Events: []Event{}}
		fx.store.jobs[j.ID] = j
		_ = writeJSONAtomic(filepath.Join(fx.store.dir, j.ID+".json"), j, 0o600)
	}
	fx.store.batches["req-expired"] = &batchRecord{BatchID: "b-expired", RequestID: "req-expired", JobIDs: []string{"expired-1"}, CreatedAt: now.Add(-31 * 24 * time.Hour)}
	fx.store.batches["req-term-1"] = &batchRecord{BatchID: "b-term-1", RequestID: "req-term-1", JobIDs: []string{"term-1"}, CreatedAt: now.Add(-5 * time.Hour)}
	fx.store.batches["req-unacked"] = &batchRecord{BatchID: "b-unacked", RequestID: "req-unacked", JobIDs: []string{"unacked-fail", "unacked-warn"}, CreatedAt: now.Add(-45 * 24 * time.Hour)}
	_ = fx.store.saveBatchesLocked()

	fx.store.pruneHistoryLocked()
	fx.store.mu.Unlock()

	// Active job and unacknowledged abnormal jobs must survive even though > 30 days old and > max count.
	for _, survive := range []string{"active-1", "unacked-fail", "unacked-warn"} {
		if fx.store.Get(survive) == nil {
			t.Fatalf("job %s must never be pruned", survive)
		}
	}
	// Expired normal job and expired acknowledged abnormal job must be pruned from memory and disk.
	for _, gone := range []string{"expired-1", "acked-review"} {
		if fx.store.Get(gone) != nil || exists(filepath.Join(fx.store.dir, gone+".json")) {
			t.Fatalf("expired job %s must be pruned", gone)
		}
	}
	// Unacknowledged jobs must not consume retentionMaxCount slots: all 3 newest normal terminal jobs stay.
	for _, gone := range []string{"term-1", "term-2"} {
		if fx.store.Get(gone) != nil || exists(filepath.Join(fx.store.dir, gone+".json")) {
			t.Errorf("old terminal job %s should be pruned", gone)
		}
	}
	for _, kept := range []string{"term-3", "term-4", "term-5"} {
		if fx.store.Get(kept) == nil {
			t.Errorf("newest terminal job %s should be kept", kept)
		}
	}
	// Empty batch records (even recent ones whose jobs were pruned by count) must be removed.
	fx.store.mu.Lock()
	_, hasExpiredBatch := fx.store.batches["req-expired"]
	_, hasTerm1Batch := fx.store.batches["req-term-1"]
	_, hasUnackedBatch := fx.store.batches["req-unacked"]
	fx.store.mu.Unlock()
	if hasExpiredBatch || hasTerm1Batch || !hasUnackedBatch {
		t.Fatalf("unexpected batch retention: expired=%v term1=%v unacked=%v", hasExpiredBatch, hasTerm1Batch, hasUnackedBatch)
	}

	// Once an old abnormal job is acknowledged, it becomes eligible for retention pruning.
	if _, err := fx.store.Ack("unacked-fail"); err != nil {
		t.Fatalf("ack unacked-fail: %v", err)
	}
	if fx.store.Get("unacked-fail") != nil || exists(filepath.Join(fx.store.dir, "unacked-fail.json")) {
		t.Fatalf("acknowledged expired job should be pruned")
	}

	// Confirm default retention constants match spec (30 days / 200 entries).
	if defaultRetainAge != 30*24*time.Hour || defaultRetainMax != 200 {
		t.Fatalf("unexpected default retention: age=%v max=%d", defaultRetainAge, defaultRetainMax)
	}
}

// --- Requirement: 批量提交、取消与运行时设置

func TestBatchSubmitIdempotencyAndDedup(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie1.mkv": "one"})
	fx.addTorrent(t, testHash2, "Incomplete", fx.src, map[string]string{"movie2.mkv": "two"})
	fx.tr.mutateTorrent(testHash2, func(ft *fakeTorrent) { ft.LeftUntilDone = 1; ft.PercentDone = 0.5 })

	body := fmt.Sprintf(`{"hashes":[%q,%q,%q],"target":%q,"verify":false,"request_id":"req-abc-1"}`,
		testHash, testHash, testHash2, fx.dst)

	// First submission accepts only testHash (helper), rejects testHash2 (incomplete), deduplicates testHash.
	rec1 := doAPIRequest(t, fx.api, http.MethodPost, "/relocations", body, "u", "p", "application/json")
	if rec1.Code != http.StatusAccepted {
		t.Fatalf("submit1 status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	var resp1 BatchResponse
	if err := json.Unmarshal(rec1.Body.Bytes(), &resp1); err != nil {
		t.Fatal(err)
	}
	if len(resp1.Jobs) != 1 || resp1.Jobs[0].Hash != testHash || !resp1.Jobs[0].DeleteSource {
		t.Fatalf("unexpected resp1: %+v", resp1)
	}
	if len(resp1.Rejected) != 1 || resp1.Rejected[0].Reason != reasonIncomplete {
		t.Fatalf("expected testHash2 rejected as incomplete, got %+v", resp1.Rejected)
	}

	// Repeat with same request_id returns exact same batch_id and job id without creating duplicates.
	rec2 := doAPIRequest(t, fx.api, http.MethodPost, "/relocations", body, "u", "p", "application/json")
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("submit2 status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	var resp2 BatchResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if resp2.BatchID != resp1.BatchID || len(resp2.Jobs) != 1 || resp2.Jobs[0].ID != resp1.Jobs[0].ID {
		t.Fatalf("idempotent replay mismatch: resp1=%+v resp2=%+v", resp1, resp2)
	}
	if fx.store.ActiveCount() != 1 {
		t.Fatalf("expected 1 active job, got %d", fx.store.ActiveCount())
	}

	// Re-open store (restart) and replay same request_id -> still idempotent!
	fx.open(t)
	rec3 := doAPIRequest(t, fx.api, http.MethodPost, "/relocations", body, "u", "p", "application/json")
	var resp3 BatchResponse
	_ = json.Unmarshal(rec3.Body.Bytes(), &resp3)
	if resp3.BatchID != resp1.BatchID || resp3.Jobs[0].ID != resp1.Jobs[0].ID {
		t.Fatalf("post-restart idempotent replay mismatch: %+v", resp3)
	}

	// Submitting same hash with a NEW request_id while active -> rejected as busy (409).
	bodyNew := fmt.Sprintf(`{"hashes":[%q],"target":%q,"request_id":"req-abc-2"}`, testHash, fx.dst)
	rec4 := doAPIRequest(t, fx.api, http.MethodPost, "/relocations", bodyNew, "u", "p", "application/json")
	assertAPIError(t, rec4, http.StatusConflict, reasonBusy)
}

func TestCancelAllowedAndDisallowedPhases(t *testing.T) {
	t.Run("cancel_queued", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)
		rec := doAPIRequest(t, fx.api, http.MethodPost, "/relocations/"+j.ID+"/cancel", "{}", "u", "p", "application/json")
		if rec.Code != http.StatusOK {
			t.Fatalf("cancel queued got %d: %s", rec.Code, rec.Body.String())
		}
		if got := fx.store.Get(j.ID); got.Phase != phaseCancelled {
			t.Fatalf("phase=%s want=cancelled", got.Phase)
		}
	})

	t.Run("cancel_preflight", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)
		fx.store.mu.Lock()
		fx.store.jobs[j.ID].Phase = phasePreflight
		_ = fx.store.saveLocked(fx.store.jobs[j.ID])
		fx.store.mu.Unlock()

		rec := doAPIRequest(t, fx.api, http.MethodPost, "/relocations/"+j.ID+"/cancel", "{}", "u", "p", "application/json")
		if rec.Code != http.StatusOK {
			t.Fatalf("cancel preflight got %d: %s", rec.Code, rec.Body.String())
		}
		if got := fx.store.Get(j.ID); got.Phase != phaseCancelled {
			t.Fatalf("phase=%s want=cancelled", got.Phase)
		}
	})

	t.Run("cancel_during_copying_deletes_staging", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"BigMovie/a.mkv": strings.Repeat("x", 4<<20)})
		limit := 1 // 1 MiB/s gives plenty of time to observe copying and cancel mid-flight.
		_, _ = fx.settings.Update(SettingsPatch{LimitMBps: &limit})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)

		ctx, cancel := context.WithCancel(context.Background())
		fx.store.start(ctx)
		defer func() { cancel(); fx.store.wait() }()

		// Wait until job enters copying and has written some bytes.
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			cur := fx.store.Get(j.ID)
			if cur.Phase == phaseCopying && cur.CopiedBytes > 0 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}

		rec := doAPIRequest(t, fx.api, http.MethodPost, "/relocations/"+j.ID+"/cancel", "{}", "u", "p", "application/json")
		if rec.Code != http.StatusOK {
			t.Fatalf("cancel copying got %d: %s", rec.Code, rec.Body.String())
		}
		var cancelled Job
		_ = json.Unmarshal(rec.Body.Bytes(), &cancelled)
		if cancelled.Phase != phaseCancelled {
			t.Fatalf("phase=%s want=cancelled", cancelled.Phase)
		}
		if exists(filepath.Join(fx.dst, "BigMovie"+stagingSuffix)) {
			t.Fatal("staging must be deleted when cancelled during copying")
		}
		if len(fx.tr.writeCalls()) != 0 {
			t.Fatalf("cancelled copy must not invoke RPC writes: %v", fx.tr.writeCalls())
		}
	})

	t.Run("cancel_disallowed_phases_return_409", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)
		for _, ph := range []string{phasePublishing, phaseSwitching, phaseVerifying, phaseStarting, phaseCleaning, phaseDone} {
			fx.store.mu.Lock()
			fx.store.jobs[j.ID].Phase = ph
			fx.store.mu.Unlock()
			rec := doAPIRequest(t, fx.api, http.MethodPost, "/relocations/"+j.ID+"/cancel", "{}", "u", "p", "application/json")
			assertAPIError(t, rec, http.StatusConflict, "cannot_cancel")
		}
	})
}

func TestSettingsDisableAllowsExistingJobsToFinish(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	fx.addTorrent(t, testHash2, "Movie2", fx.src, map[string]string{"movie2.mkv": "data2"})

	// Submit job 1 while enabled.
	j1 := fx.submitSingle(t, testHash, fx.dst, false, false)

	// Disable service via API.
	rec := doAPIRequest(t, fx.api, http.MethodPut, "/settings", `{"enabled":false}`, "u", "p", "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("disable failed: %d", rec.Code)
	}

	// New preflight reports unsupported/disabled for all items.
	pf, err := fx.store.Preflight(context.Background(), []string{testHash2}, fx.dst)
	if err != nil {
		t.Fatal(err)
	}
	if pf.Items[0].Route != routeUnsupported || pf.Items[0].Reason != reasonDisabled {
		t.Fatalf("expected disabled, got %+v", pf.Items[0])
	}

	// New submit is rejected with 409 disabled.
	body := fmt.Sprintf(`{"hashes":[%q],"target":%q}`, testHash2, fx.dst)
	rec = doAPIRequest(t, fx.api, http.MethodPost, "/relocations", body, "u", "p", "application/json")
	assertAPIError(t, rec, http.StatusConflict, reasonDisabled)

	// Already-accepted job 1 still runs to done!
	done := fx.runUntilIdle(t, j1.ID)
	if done.Phase != phaseDone {
		t.Fatalf("already-accepted job should finish when disabled, got phase=%s err=%s", done.Phase, done.Error)
	}
}

func TestDynamicRateLimit(t *testing.T) {
	t.Run("enforces_configured_limit", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": strings.Repeat("x", 2<<20)})
		limit := 4 // 2 MiB at 4 MiB/s -> >= ~450ms (fast enough for -count=10!)
		_, _ = fx.settings.Update(SettingsPatch{LimitMBps: &limit})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)
		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseDone {
			t.Fatalf("phase=%s err=%s", done.Phase, done.Error)
		}
		if elapsed := done.CopyFinished.Sub(*done.CopyStarted); elapsed < 420*time.Millisecond {
			t.Fatalf("copy took %v, expected >= 420ms at 4 MiB/s for 2 MiB", elapsed)
		}
	})

	t.Run("live_update_applies_immediately", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": strings.Repeat("y", 3<<20)})
		slow := 1 // 3 MiB at 1 MiB/s would take 3.0s if not raised.
		_, _ = fx.settings.Update(SettingsPatch{LimitMBps: &slow})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)

		ctx, cancel := context.WithCancel(context.Background())
		fx.store.start(ctx)
		defer func() { cancel(); fx.store.wait() }()

		// Wait for first chunk to be copied under 1 MiB/s, then lift limit to 0 (unlimited).
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			if cur := fx.store.Get(j.ID); cur.Phase == phaseCopying && cur.CopiedBytes > 0 {
				break
			}
			time.Sleep(15 * time.Millisecond)
		}
		liftedAt := time.Now()
		unlimited := 0
		_, _ = fx.settings.Update(SettingsPatch{LimitMBps: &unlimited})

		deadline = time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			if cur := fx.store.Get(j.ID); terminal(cur.Phase) {
				if cur.Phase != phaseDone {
					t.Fatalf("phase=%s err=%s", cur.Phase, cur.Error)
				}
				// Remaining >2 MiB should finish well under 1.5s once limit is removed.
				if after := time.Since(liftedAt); after > 1500*time.Millisecond {
					t.Fatalf("dynamic limit lift took %v, did not take effect immediately", after)
				}
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
		t.Fatal("job did not finish after lifting rate limit")
	})
}

func TestCancelActiveQueuedJobRace(t *testing.T) {
	fx := newFixture(t, map[string]string{"Movie/a.mkv": "data"})
	j := fx.submitSingle(t, testHash, fx.dst, false, true)

	inQueued := make(chan struct{})
	cancelReturned := make(chan struct{})
	fx.store.onQueuedStep = func(ctx context.Context, _ *Job) {
		close(inQueued)
		select {
		case <-ctx.Done():
		case <-cancelReturned:
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	fx.store.start(ctx)
	defer func() { cancel(); fx.store.wait() }()

	// Wait deterministically until the worker has popped j and entered the queued step.
	<-inQueued

	// Cancel while the worker is actively executing the queued step (before it returns).
	rec := doAPIRequest(t, fx.api, http.MethodPost, "/relocations/"+j.ID+"/cancel", "{}", "u", "p", "application/json")
	close(cancelReturned)

	if rec.Code != http.StatusOK {
		t.Fatalf("cancel active queued got %d: %s", rec.Code, rec.Body.String())
	}
	var cancelled Job
	if err := json.Unmarshal(rec.Body.Bytes(), &cancelled); err != nil {
		t.Fatal(err)
	}
	if cancelled.Phase != phaseCancelled {
		t.Fatalf("returned phase=%s want=cancelled", cancelled.Phase)
	}
	if got := fx.store.Get(j.ID); got.Phase != phaseCancelled {
		t.Fatalf("stored phase=%s want=cancelled (cancel must not be overwritten)", got.Phase)
	}
	if len(fx.tr.writeCalls()) != 0 {
		t.Fatalf("cancelled job must not call any RPC write methods, got %v", fx.tr.writeCalls())
	}
	if exists(filepath.Join(fx.dst, "Movie"+stagingSuffix)) || exists(filepath.Join(fx.dst, "Movie")) {
		t.Fatal("cancelled queued job must leave no staging or target files behind")
	}
}

func TestProcessCommitDoesNotOverwriteChangedPhase(t *testing.T) {
	t.Run("non_terminal_transition_guard", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)

		// Simulate an external terminal phase mutation before queued->preflight commit
		// (without setting cancelRequested) to verify the j.Phase == curPhase guard.
		fx.store.onQueuedStep = func(_ context.Context, job *Job) {
			fx.store.mu.Lock()
			job.Phase = phaseCancelled
			fx.store.mu.Unlock()
		}

		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseCancelled {
			t.Fatalf("phase=%s want=cancelled (must not overwrite terminal phase)", done.Phase)
		}
		if len(fx.tr.writeCalls()) != 0 {
			t.Fatalf("must not invoke RPC write methods after phase became terminal, got %v", fx.tr.writeCalls())
		}
	})

	t.Run("terminal_transition_guard", func(t *testing.T) {
		fx := newFixture(t, map[string]string{"movie.mkv": "data"})
		j := fx.submitSingle(t, testHash, fx.dst, false, false)

		// During starting->done (terminal(next) branch), mutate Phase to needs_review.
		// The commit guard must not overwrite needs_review with done.
		fx.tr.onStart = func(_ *fakeTorrent) {
			fx.store.mu.Lock()
			fx.store.jobs[j.ID].Phase = phaseReview
			fx.store.mu.Unlock()
		}

		done := fx.runUntilIdle(t, j.ID)
		if done.Phase != phaseReview {
			t.Fatalf("phase=%s want=needs_review (terminal(next) must not overwrite changed phase)", done.Phase)
		}
	})
}

func TestJobStoreStartWaitNoRace(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	for i := 0; i < 20; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		fx.store.start(ctx)
		cancel()
		fx.store.wait()
	}
}
