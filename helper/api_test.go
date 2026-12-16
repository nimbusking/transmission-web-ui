package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func doAPIRequest(t *testing.T, h http.Handler, method, path, body string, user, pass string, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, apiPrefix+path, strings.NewReader(body))
	} else {
		r = httptest.NewRequest(method, apiPrefix+path, nil)
	}
	if user != "" || pass != "" {
		r.SetBasicAuth(user, pass)
	}
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func assertAPIError(t *testing.T, rec *httptest.ResponseRecorder, wantStatus int, wantCode string) {
	t.Helper()
	if rec.Code != wantStatus {
		t.Fatalf("status=%d want=%d body=%s", rec.Code, wantStatus, rec.Body.String())
	}
	var env struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("error body is not valid JSON: %v (%s)", err, rec.Body.String())
	}
	if env.Error.Code == "" || env.Error.Message == "" {
		t.Fatalf("error envelope missing code/message: %s", rec.Body.String())
	}
	if wantCode != "" && env.Error.Code != wantCode {
		t.Fatalf("error.code=%q want=%q body=%s", env.Error.Code, wantCode, rec.Body.String())
	}
}

func TestHealthEndpointMinimal(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	rec := doAPIRequest(t, fx.api, http.MethodGet, "/health", "", "", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("health status=%d body=%s", rec.Code, rec.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("health must expose strictly 3 fields, got %v", got)
	}
	if got["service"] != "twui-helper" || got["version"] != "1.0.0" || got["api"] != float64(1) {
		t.Fatalf("unexpected health payload: %v", got)
	}
}

func TestAuthCredentialsAndCache(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	now := time.Now()
	fx.auth.now = func() time.Time { return now }

	// Valid credentials -> 200 and cached for 60s.
	rec := doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("valid auth got %d: %s", rec.Code, rec.Body.String())
	}
	c1 := fx.tr.sessionGets()
	if c1 != 1 {
		t.Fatalf("expected 1 session-get, got %d", c1)
	}

	// Second call within 60s hits cache, does not call Transmission.
	now = now.Add(30 * time.Second)
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("cached auth got %d", rec.Code)
	}
	if fx.tr.sessionGets() != 1 {
		t.Fatalf("expected cached auth without extra session-get, got %d", fx.tr.sessionGets())
	}

	// After 60s cache expires -> calls Transmission again.
	now = now.Add(31 * time.Second)
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("re-validated auth got %d", rec.Code)
	}
	if fx.tr.sessionGets() != 2 {
		t.Fatalf("expected re-check after 60s, got %d", fx.tr.sessionGets())
	}

	// Wrong password -> 401.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "wrong", "")
	assertAPIError(t, rec, http.StatusUnauthorized, "unauthorized")

	// Missing Authorization header -> 401.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "", "", "")
	assertAPIError(t, rec, http.StatusUnauthorized, "unauthorized")

	// Transmission 403 -> 401.
	fx.tr.setAuthStatus(http.StatusForbidden)
	now = now.Add(61 * time.Second)
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "p", "")
	assertAPIError(t, rec, http.StatusUnauthorized, "unauthorized")

	// Transmission unreachable -> 502.
	fx.srv.Close()
	now = now.Add(61 * time.Second)
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "p", "")
	assertAPIError(t, rec, http.StatusBadGateway, "upstream_unavailable")
}

func TestLogsNeverContainCredentials(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	secretPass := "S3cr3t-P@ssw0rd-XYZ!"
	fx.tr.setCreds("adminuser", secretPass)

	var buf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&buf)
	defer log.SetOutput(origOut)

	rec := doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "adminuser", secretPass, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "adminuser", "wrong-secret-pass", "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d", rec.Code)
	}

	logged := buf.String()
	for _, forbidden := range []string{secretPass, "wrong-secret-pass", "Authorization", "Basic "} {
		if strings.Contains(logged, forbidden) {
			t.Fatalf("logs leaked %q:\n%s", forbidden, logged)
		}
	}
}

func TestAPIRequestGuardsAndPoCEndpointsRemoved(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})

	// Non-JSON POST -> 415.
	rec := doAPIRequest(t, fx.api, http.MethodPost, "/relocations", "hashes=x", "u", "p", "application/x-www-form-urlencoded")
	assertAPIError(t, rec, http.StatusUnsupportedMediaType, "unsupported_media_type")

	// Non-JSON PUT -> 415.
	rec = doAPIRequest(t, fx.api, http.MethodPut, "/settings", "enabled=false", "u", "p", "text/plain")
	assertAPIError(t, rec, http.StatusUnsupportedMediaType, "unsupported_media_type")

	// Body > 64 KiB -> 413 (with Content-Length).
	bigBody := `{"target":"` + fx.dst + `","hashes":["` + strings.Repeat("a", 70<<10) + `"]}`
	rec = doAPIRequest(t, fx.api, http.MethodPost, "/relocations", bigBody, "u", "p", "application/json")
	assertAPIError(t, rec, http.StatusRequestEntityTooLarge, "body_too_large")

	// Body > 64 KiB -> 413 (chunked / ContentLength == -1).
	req := httptest.NewRequest(http.MethodPost, apiPrefix+"/relocations/preflight", strings.NewReader(bigBody))
	req.ContentLength = -1
	req.SetBasicAuth("u", "p")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	fx.api.ServeHTTP(rec, req)
	assertAPIError(t, rec, http.StatusRequestEntityTooLarge, "body_too_large")

	// Batch > 200 items -> 400 (both preflight and submit), no jobs created.
	hashes := make([]string, 201)
	for i := range hashes {
		hashes[i] = fmt.Sprintf("%040x", i+1)
	}
	raw, _ := json.Marshal(map[string]any{"hashes": hashes, "target": fx.dst})
	rec = doAPIRequest(t, fx.api, http.MethodPost, "/relocations/preflight", string(raw), "u", "p", "application/json")
	assertAPIError(t, rec, http.StatusBadRequest, "batch_too_large")

	rec = doAPIRequest(t, fx.api, http.MethodPost, "/relocations", string(raw), "u", "p", "application/json")
	assertAPIError(t, rec, http.StatusBadRequest, "batch_too_large")
	if fx.store.ActiveCount() != 0 {
		t.Fatalf("expected 0 jobs created, got %d", fx.store.ActiveCount())
	}

	// Deleted PoC endpoints return JSON 404.
	for _, ep := range []struct{ method, path string }{
		{http.MethodPost, "/probe/fs"},
		{http.MethodPost, "/probe/latency"},
		{http.MethodGet, "/jobs"},
		{http.MethodPost, "/jobs"},
		{http.MethodGet, "/auth/check"},
	} {
		rec = doAPIRequest(t, fx.api, ep.method, ep.path, "{}", "u", "p", "application/json")
		assertAPIError(t, rec, http.StatusNotFound, "not_found")
	}
}

func TestSettingsPersistenceAndValidation(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})

	// Check defaults via GET /status.
	rec := doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var st map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st["enabled"] != true || st["limit_mbps"] != float64(0) || st["delete_source_default"] != true {
		t.Fatalf("unexpected default status settings: %v", st)
	}

	// Invalid limit_mbps rejected.
	for _, bad := range []string{`{"limit_mbps":-1}`, `{"limit_mbps":10001}`} {
		rec = doAPIRequest(t, fx.api, http.MethodPut, "/settings", bad, "u", "p", "application/json")
		assertAPIError(t, rec, http.StatusBadRequest, "invalid_settings")
	}

	// Valid update persists atomically to settings.json and reloads cleanly.
	rec = doAPIRequest(t, fx.api, http.MethodPut, "/settings",
		`{"enabled":false,"limit_mbps":50,"delete_source_default":false}`, "u", "p", "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT settings got %d: %s", rec.Code, rec.Body.String())
	}
	settingsPath := filepath.Join(fx.data, "settings.json")
	if !exists(settingsPath) {
		t.Fatalf("settings.json was not written")
	}
	reloaded, err := newSettingsStore(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	got := reloaded.Get()
	if got.Enabled || got.LimitMBps != 50 || got.DeleteSourceDefault {
		t.Fatalf("reloaded settings mismatch: %+v", got)
	}
}

func TestDiagnoseRootsEndpoint(t *testing.T) {
	base := t.TempDir()
	okRoot := filepath.Join(base, "ok")
	missingRoot := filepath.Join(base, "missing")
	deniedRoot := filepath.Join(base, "denied")
	if err := os.Mkdir(okRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(deniedRoot, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(deniedRoot, 0o755) })

	fx := newFixtureWithRoots(t, map[string]string{"movie.mkv": "data"}, []string{okRoot, missingRoot, deniedRoot})

	// Must require auth.
	rec := doAPIRequest(t, fx.api, http.MethodPost, "/diagnostics/roots", "{}", "", "", "application/json")
	assertAPIError(t, rec, http.StatusUnauthorized, "unauthorized")

	rec = doAPIRequest(t, fx.api, http.MethodPost, "/diagnostics/roots", "{}", "u", "p", "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("diagnostics status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Roots []RootDiag `json:"roots"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Roots) != 3 {
		t.Fatalf("expected 3 root diags, got %+v", resp.Roots)
	}
	if !resp.Roots[0].OK || resp.Roots[0].Status != rootStatusOK || resp.Roots[0].FSType == "" {
		t.Errorf("okRoot diag unexpected: %+v", resp.Roots[0])
	}
	if resp.Roots[1].OK || resp.Roots[1].Status != rootStatusMissing {
		t.Errorf("missingRoot diag unexpected: %+v", resp.Roots[1])
	}
	if os.Geteuid() != 0 {
		if resp.Roots[2].OK || resp.Roots[2].Status != rootStatusDenied {
			t.Errorf("deniedRoot diag unexpected: %+v", resp.Roots[2])
		}
	}
	// Verify no temp files were left behind in okRoot.
	entries, err := os.ReadDir(okRoot)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("diagnostics left files behind: %v", entries)
	}
}

func TestQueryJobsListAndDetail(t *testing.T) {
	fx := newFixture(t, map[string]string{"Movie/a.mkv": strings.Repeat("z", 1<<20)})
	limit := 2 // 1 MiB at 2 MiB/s -> ~500ms copying window to observe real copying progress.
	_, _ = fx.settings.Update(SettingsPatch{LimitMBps: &limit})
	// Submit a job via API (worker not running yet -> stays queued/active).
	body := fmt.Sprintf(`{"hashes":[%q],"target":%q,"verify":false,"delete_source":false,"request_id":"q-1"}`, testHash, fx.dst)
	rec := doAPIRequest(t, fx.api, http.MethodPost, "/relocations", body, "u", "p", "application/json")
	if rec.Code != http.StatusAccepted {
		t.Fatalf("submit status=%d body=%s", rec.Code, rec.Body.String())
	}
	var br BatchResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &br); err != nil {
		t.Fatal(err)
	}
	jobID := br.Jobs[0].ID

	// GET /relocations?state=active contains the job and omits per-file details.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations?state=active", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list active status=%d", rec.Code)
	}
	var activeRaw struct {
		Jobs []map[string]any `json:"jobs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &activeRaw); err != nil {
		t.Fatal(err)
	}
	if len(activeRaw.Jobs) != 1 || activeRaw.Jobs[0]["id"] != jobID {
		t.Fatalf("unexpected active list: %v", activeRaw.Jobs)
	}
	if _, hasFiles := activeRaw.Jobs[0]["files"]; hasFiles {
		t.Fatalf("list summary must not include per-file details: %v", activeRaw.Jobs[0])
	}

	// GET /relocations?state=recent is empty while job is active.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations?state=recent", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list recent status=%d", rec.Code)
	}
	var recentRaw struct {
		Jobs []JobSummary `json:"jobs"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &recentRaw)
	if len(recentRaw.Jobs) != 0 {
		t.Fatalf("expected 0 recent jobs while active, got %d", len(recentRaw.Jobs))
	}

	// Start worker and observe live copying progress via GET /relocations/{id}.
	ctx, cancel := context.WithCancel(context.Background())
	fx.store.start(ctx)
	defer func() { cancel(); fx.store.wait() }()

	sawCopying := false
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations/"+jobID, "", "u", "p", "")
		var cur Job
		_ = json.Unmarshal(rec.Body.Bytes(), &cur)
		if cur.Phase == phaseCopying && cur.CopiedBytes > 0 {
			sawCopying = true
		}
		if terminal(cur.Phase) {
			if cur.Phase != phaseDone {
				t.Fatalf("phase=%s err=%s", cur.Phase, cur.Error)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !sawCopying {
		t.Fatalf("expected to observe phase=copying with copied_bytes > 0")
	}

	// Now active is empty, recent has 1, detail has files/events/readback and zero speed/eta.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations?state=recent", "", "u", "p", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &recentRaw)
	if len(recentRaw.Jobs) != 1 || recentRaw.Jobs[0].ID != jobID {
		t.Fatalf("expected 1 recent job, got %+v", recentRaw.Jobs)
	}

	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations/"+jobID, "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get detail status=%d", rec.Code)
	}
	var detail Job
	if err := json.Unmarshal(rec.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Readback != "sha256" || detail.CopiedBytes != detail.TotalBytes || len(detail.Files) != 1 || len(detail.Events) == 0 {
		t.Fatalf("unexpected job detail: %+v", detail)
	}
	if detail.SpeedBps != 0 || detail.ETASeconds != 0 {
		t.Fatalf("post-copy phase should separate speed/eta from copy phase, got speed=%d eta=%d", detail.SpeedBps, detail.ETASeconds)
	}

	// Unknown job -> 404.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations/nonexistent", "", "u", "p", "")
	assertAPIError(t, rec, http.StatusNotFound, "not_found")

	// Invalid state query -> 400.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations?state=bogus", "", "u", "p", "")
	assertAPIError(t, rec, http.StatusBadRequest, "invalid_request")
}
