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

	// GET /relocations?state=recent and empty state are removed -> 400.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations?state=recent", "", "u", "p", "")
	assertAPIError(t, rec, http.StatusBadRequest, "invalid_request")
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations", "", "u", "p", "")
	assertAPIError(t, rec, http.StatusBadRequest, "invalid_request")

	// GET /relocations?state=attention is empty while job is active.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations?state=attention", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list attention status=%d", rec.Code)
	}
	var attentionRaw struct {
		Jobs []JobSummary `json:"jobs"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &attentionRaw)
	if len(attentionRaw.Jobs) != 0 {
		t.Fatalf("expected 0 attention jobs while active, got %d", len(attentionRaw.Jobs))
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

	// Now active is empty, finished batch appears in GET /relocations/batches, detail has files/events/readback and zero speed/eta.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations/batches", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("list batches status=%d body=%s", rec.Code, rec.Body.String())
	}
	var batchResp BatchListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &batchResp); err != nil {
		t.Fatal(err)
	}
	if len(batchResp.Batches) != 1 || len(batchResp.Batches[0].Jobs) != 1 || batchResp.Batches[0].Jobs[0].ID != jobID {
		t.Fatalf("expected 1 finished batch with job %s, got %+v", jobID, batchResp)
	}
	if batchResp.Batches[0].Counts.Done != 1 || batchResp.NextBefore != "" {
		t.Fatalf("unexpected batch summary: %+v", batchResp)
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

func seedTestJob(t *testing.T, fx *fixture, j *Job) {
	t.Helper()
	if j.Events == nil {
		j.Events = []Event{}
	}
	if j.Hash == "" {
		j.Hash = testHash
	}
	if j.SourceDir == "" {
		j.SourceDir = fx.src
	}
	if j.TargetDir == "" {
		j.TargetDir = fx.dst
	}
	fx.store.mu.Lock()
	fx.store.jobs[j.ID] = j
	err := writeJSONAtomic(filepath.Join(fx.store.dir, j.ID+".json"), j, 0o600)
	fx.store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

func seedTestBatchRecord(t *testing.T, fx *fixture, rec *batchRecord) {
	t.Helper()
	fx.store.mu.Lock()
	fx.store.batches[rec.RequestID] = rec
	err := fx.store.saveBatchesLocked()
	fx.store.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
}

func TestAttentionAckAndStatusCount(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	base := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	ackTime := base.Add(30 * time.Minute)
	fx.store.nowFunc = func() time.Time { return ackTime }

	// Seed active, done, cancelled, already-acked failed, and three unacked abnormal jobs.
	seedTestJob(t, fx, &Job{ID: "j-active", BatchID: "b-act", Name: "Active", Phase: phaseCopying, CreatedAt: base, UpdatedAt: base})
	seedTestJob(t, fx, &Job{ID: "j-done", BatchID: "b-ok", Name: "Done", Phase: phaseDone, CreatedAt: base, UpdatedAt: base.Add(1 * time.Minute)})
	seedTestJob(t, fx, &Job{ID: "j-cancel", BatchID: "b-can", Name: "Cancelled", Phase: phaseCancelled, CreatedAt: base, UpdatedAt: base.Add(2 * time.Minute)})
	prevAck := base.Add(5 * time.Minute)
	seedTestJob(t, fx, &Job{ID: "j-acked", BatchID: "b-ack", Name: "AckedFailed", Phase: phaseFailed, Error: "disk full", CreatedAt: base, UpdatedAt: base.Add(3 * time.Minute), AcknowledgedAt: &prevAck})
	seedTestJob(t, fx, &Job{ID: "j-fail", BatchID: "b-att1", Name: "Failed", Phase: phaseFailed, Error: "io error", CreatedAt: base, UpdatedAt: base.Add(4 * time.Minute)})
	seedTestJob(t, fx, &Job{ID: "j-review", BatchID: "b-att2", Name: "Review", Phase: phaseReview, Error: "changed", CreatedAt: base, UpdatedAt: base.Add(6 * time.Minute)})
	seedTestJob(t, fx, &Job{ID: "j-warn", BatchID: "b-att3", Name: "Warn", Phase: phaseDoneWithWarnings, Warnings: []string{"leftover"}, ResidualFiles: []string{"/a/b"}, CreatedAt: base, UpdatedAt: base.Add(5 * time.Minute)})

	// Unauthenticated requests to new endpoints -> 401.
	for _, ep := range []struct{ method, path string }{
		{http.MethodGet, "/relocations?state=attention"},
		{http.MethodGet, "/relocations/batches"},
		{http.MethodPost, "/relocations/j-fail/ack"},
		{http.MethodPost, "/relocations/clear"},
	} {
		ct := ""
		body := ""
		if ep.method == http.MethodPost {
			ct = "application/json"
			body = "{}"
		}
		rec := doAPIRequest(t, fx.api, ep.method, ep.path, body, "", "", ct)
		assertAPIError(t, rec, http.StatusUnauthorized, "unauthorized")
	}

	// GET /relocations?state=attention returns the 3 unacked abnormal jobs sorted by UpdatedAt desc.
	rec := doAPIRequest(t, fx.api, http.MethodGet, "/relocations?state=attention", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("attention status=%d body=%s", rec.Code, rec.Body.String())
	}
	var attResp struct {
		Jobs []JobSummary `json:"jobs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &attResp); err != nil {
		t.Fatal(err)
	}
	if len(attResp.Jobs) != 3 {
		t.Fatalf("expected 3 attention jobs, got %d: %+v", len(attResp.Jobs), attResp.Jobs)
	}
	if attResp.Jobs[0].ID != "j-review" || attResp.Jobs[1].ID != "j-warn" || attResp.Jobs[2].ID != "j-fail" {
		t.Fatalf("unexpected attention order: %s, %s, %s", attResp.Jobs[0].ID, attResp.Jobs[1].ID, attResp.Jobs[2].ID)
	}

	// GET /status reports matching active_jobs and attention_jobs.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var st struct {
		ActiveJobs    int `json:"active_jobs"`
		AttentionJobs int `json:"attention_jobs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.ActiveJobs != 1 || st.AttentionJobs != 3 {
		t.Fatalf("status counts mismatch: active=%d attention=%d", st.ActiveJobs, st.AttentionJobs)
	}

	// Ack j-fail succeeds, returns updated summary with acknowledged_at, preserves UpdatedAt.
	rec = doAPIRequest(t, fx.api, http.MethodPost, "/relocations/j-fail/ack", "{}", "u", "p", "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("ack status=%d body=%s", rec.Code, rec.Body.String())
	}
	var acked JobSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &acked); err != nil {
		t.Fatal(err)
	}
	if acked.ID != "j-fail" || acked.AcknowledgedAt == nil || !acked.AcknowledgedAt.Equal(ackTime) {
		t.Fatalf("unexpected acked summary: %+v", acked)
	}
	if !acked.UpdatedAt.Equal(base.Add(4 * time.Minute)) {
		t.Fatalf("ack should preserve finish UpdatedAt, got %v", acked.UpdatedAt)
	}

	// Re-acking j-fail -> 409.
	rec = doAPIRequest(t, fx.api, http.MethodPost, "/relocations/j-fail/ack", "{}", "u", "p", "application/json")
	assertAPIError(t, rec, http.StatusConflict, "cannot_ack")

	// Acking active, done, cancelled, already-acked -> 409.
	for _, id := range []string{"j-active", "j-done", "j-cancel", "j-acked"} {
		rec = doAPIRequest(t, fx.api, http.MethodPost, "/relocations/"+id+"/ack", "{}", "u", "p", "application/json")
		assertAPIError(t, rec, http.StatusConflict, "cannot_ack")
	}

	// Acking unknown job -> 404.
	rec = doAPIRequest(t, fx.api, http.MethodPost, "/relocations/no-such-job/ack", "{}", "u", "p", "application/json")
	assertAPIError(t, rec, http.StatusNotFound, "not_found")

	// Reload store from disk: ack persisted, attention_jobs == 2.
	fx.open(t)
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "p", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &st)
	if st.AttentionJobs != 2 {
		t.Fatalf("expected 2 attention jobs after reload, got %d", st.AttentionJobs)
	}
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations?state=attention", "", "u", "p", "")
	_ = json.Unmarshal(rec.Body.Bytes(), &attResp)
	if len(attResp.Jobs) != 2 {
		t.Fatalf("expected 2 attention jobs after reload, got %d", len(attResp.Jobs))
	}
}

func TestClearFinishedScopeAndEmptyBatchCleanup(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	ackAt := now.Add(-1 * time.Minute)

	seedTestJob(t, fx, &Job{ID: "j-active", BatchID: "b-act", Phase: phaseCopying, CreatedAt: now, UpdatedAt: now})
	seedTestJob(t, fx, &Job{ID: "j-unacked", BatchID: "b-mix", Phase: phaseFailed, Error: "err", CreatedAt: now, UpdatedAt: now})
	seedTestJob(t, fx, &Job{ID: "j-mix-done", BatchID: "b-mix", Phase: phaseDone, CreatedAt: now, UpdatedAt: now})
	seedTestJob(t, fx, &Job{ID: "j-done", BatchID: "b-clear", Phase: phaseDone, CreatedAt: now, UpdatedAt: now})
	seedTestJob(t, fx, &Job{ID: "j-cancel", BatchID: "b-clear", Phase: phaseCancelled, CreatedAt: now, UpdatedAt: now})
	seedTestJob(t, fx, &Job{ID: "j-acked-warn", BatchID: "b-clear", Phase: phaseDoneWithWarnings, AcknowledgedAt: &ackAt, CreatedAt: now, UpdatedAt: now})
	seedTestJob(t, fx, &Job{ID: "j-acked-review", BatchID: "b-clear2", Phase: phaseReview, AcknowledgedAt: &ackAt, CreatedAt: now, UpdatedAt: now})

	seedTestBatchRecord(t, fx, &batchRecord{BatchID: "b-act", RequestID: "r-act", JobIDs: []string{"j-active"}, CreatedAt: now})
	seedTestBatchRecord(t, fx, &batchRecord{BatchID: "b-mix", RequestID: "r-mix", JobIDs: []string{"j-unacked", "j-mix-done"}, CreatedAt: now})
	seedTestBatchRecord(t, fx, &batchRecord{BatchID: "b-clear", RequestID: "r-clear", JobIDs: []string{"j-done", "j-cancel", "j-acked-warn"}, CreatedAt: now})
	seedTestBatchRecord(t, fx, &batchRecord{BatchID: "b-clear2", RequestID: "r-clear2", JobIDs: []string{"j-acked-review"}, CreatedAt: now})

	rec := doAPIRequest(t, fx.api, http.MethodPost, "/relocations/clear", "{}", "u", "p", "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("clear status=%d body=%s", rec.Code, rec.Body.String())
	}
	var clearResp struct {
		Removed int `json:"removed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &clearResp); err != nil {
		t.Fatal(err)
	}
	if clearResp.Removed != 5 {
		t.Fatalf("expected removed=5, got %d", clearResp.Removed)
	}

	// Deleted job files must be gone from memory and disk.
	for _, id := range []string{"j-mix-done", "j-done", "j-cancel", "j-acked-warn", "j-acked-review"} {
		if fx.store.Get(id) != nil || exists(filepath.Join(fx.store.dir, id+".json")) {
			t.Errorf("job %s should have been cleared", id)
		}
	}
	// Active and unacked jobs must remain intact.
	for _, id := range []string{"j-active", "j-unacked"} {
		if fx.store.Get(id) == nil || !exists(filepath.Join(fx.store.dir, id+".json")) {
			t.Errorf("job %s should have survived clear", id)
		}
	}

	// Reload from disk and verify batches.json removed empty batches (r-clear, r-clear2) and kept r-act, r-mix.
	fx.open(t)
	fx.store.mu.Lock()
	_, hasAct := fx.store.batches["r-act"]
	_, hasMix := fx.store.batches["r-mix"]
	_, hasClear := fx.store.batches["r-clear"]
	_, hasClear2 := fx.store.batches["r-clear2"]
	fx.store.mu.Unlock()
	if !hasAct || !hasMix || hasClear || hasClear2 {
		t.Fatalf("batches.json mismatch after clear: act=%v mix=%v clear=%v clear2=%v", hasAct, hasMix, hasClear, hasClear2)
	}

	// Clearing again removes 0.
	rec = doAPIRequest(t, fx.api, http.MethodPost, "/relocations/clear", "{}", "u", "p", "application/json")
	_ = json.Unmarshal(rec.Body.Bytes(), &clearResp)
	if clearResp.Removed != 0 {
		t.Fatalf("second clear expected removed=0, got %d", clearResp.Removed)
	}
}

func TestListBatchesPaginationOrderingAndValidation(t *testing.T) {
	fx := newFixture(t, map[string]string{"movie.mkv": "data"})
	t0 := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)

	// Active batch (1 done + 1 copying) must NOT appear in /relocations/batches.
	seedTestJob(t, fx, &Job{ID: "j-act-1", BatchID: "b-active", Phase: phaseDone, TotalBytes: 100, CreatedAt: t0, UpdatedAt: t0.Add(10 * time.Minute)})
	seedTestJob(t, fx, &Job{ID: "j-act-2", BatchID: "b-active", Phase: phaseCopying, TotalBytes: 200, CreatedAt: t0, UpdatedAt: t0.Add(10 * time.Minute)})

	// 5 finished batches, including 3 with identical finished_at to verify deterministic tie-breaking.
	// Expected descending order:
	// 1. b-newest (t0+5m) - multi-job with mixed terminal counts
	// 2. b-tie-c  (t0+3m)
	// 3. b-tie-b  (t0+3m)
	// 4. b-tie-a  (t0+3m)
	// 5. b-oldest (t0+1m)
	seedTestJob(t, fx, &Job{ID: "j-n1", BatchID: "b-newest", Name: "N1", TargetDir: fx.dst, Phase: phaseDone, TotalBytes: 1000, CreatedAt: t0.Add(1 * time.Minute), UpdatedAt: t0.Add(4 * time.Minute)})
	seedTestJob(t, fx, &Job{ID: "j-n2", BatchID: "b-newest", Name: "N2", TargetDir: fx.dst, Phase: phaseFailed, TotalBytes: 2000, CreatedAt: t0.Add(2 * time.Minute), UpdatedAt: t0.Add(5 * time.Minute)})
	seedTestJob(t, fx, &Job{ID: "j-n3", BatchID: "b-newest", Name: "N3", TargetDir: fx.dst, Phase: phaseDoneWithWarnings, TotalBytes: 300, CreatedAt: t0.Add(3 * time.Minute), UpdatedAt: t0.Add(4 * time.Minute)})
	seedTestJob(t, fx, &Job{ID: "j-n4", BatchID: "b-newest", Name: "N4", TargetDir: fx.dst, Phase: phaseCancelled, TotalBytes: 400, CreatedAt: t0.Add(3 * time.Minute), UpdatedAt: t0.Add(4 * time.Minute)})
	seedTestJob(t, fx, &Job{ID: "j-n5", BatchID: "b-newest", Name: "N5", TargetDir: fx.dst, Phase: phaseReview, TotalBytes: 500, CreatedAt: t0.Add(3 * time.Minute), UpdatedAt: t0.Add(4 * time.Minute)})

	tieTime := t0.Add(3 * time.Minute)
	seedTestJob(t, fx, &Job{ID: "j-ta", BatchID: "b-tie-a", Phase: phaseDone, TotalBytes: 10, CreatedAt: t0, UpdatedAt: tieTime})
	seedTestJob(t, fx, &Job{ID: "j-tb", BatchID: "b-tie-b", Phase: phaseDone, TotalBytes: 20, CreatedAt: t0, UpdatedAt: tieTime})
	seedTestJob(t, fx, &Job{ID: "j-tc", BatchID: "b-tie-c", Phase: phaseDone, TotalBytes: 30, CreatedAt: t0, UpdatedAt: tieTime})
	seedTestJob(t, fx, &Job{ID: "j-old", BatchID: "b-oldest", Phase: phaseDone, TotalBytes: 5, CreatedAt: t0, UpdatedAt: t0.Add(1 * time.Minute)})

	// Invalid query parameters -> 400.
	for _, bad := range []string{
		"/relocations/batches?limit=0",
		"/relocations/batches?limit=-5",
		"/relocations/batches?limit=101",
		"/relocations/batches?limit=abc",
		"/relocations/batches?before=not-valid-base64!!!",
		"/relocations/batches?before=YWJj", // decodes to "abc" without colon
	} {
		rec := doAPIRequest(t, fx.api, http.MethodGet, bad, "", "u", "p", "")
		assertAPIError(t, rec, http.StatusBadRequest, "invalid_request")
	}

	// Boundary limits 1 and 100 are accepted.
	rec := doAPIRequest(t, fx.api, http.MethodGet, "/relocations/batches?limit=100", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("limit=100 status=%d", rec.Code)
	}
	var full BatchListResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &full)
	if len(full.Batches) != 5 || full.NextBefore != "" {
		t.Fatalf("limit=100 expected 5 batches with empty next_before, got %d next=%q", len(full.Batches), full.NextBefore)
	}

	// Verify aggregated fields on b-newest.
	bn := full.Batches[0]
	if bn.BatchID != "b-newest" || bn.TargetDir != fx.dst || bn.TotalBytes != 4200 ||
		!bn.CreatedAt.Equal(t0.Add(1*time.Minute)) || !bn.FinishedAt.Equal(t0.Add(5*time.Minute)) ||
		bn.Counts != (BatchCounts{Done: 1, DoneWithWarnings: 1, Failed: 1, Cancelled: 1, NeedsReview: 1}) ||
		len(bn.Jobs) != 5 {
		t.Fatalf("unexpected b-newest aggregation: %+v", bn)
	}

	// Page through with limit=2 and insert a brand-new finished batch mid-pagination.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations/batches?limit=2", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("page1 status=%d", rec.Code)
	}
	var p1 BatchListResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &p1)
	if len(p1.Batches) != 2 || p1.Batches[0].BatchID != "b-newest" || p1.Batches[1].BatchID != "b-tie-c" || p1.NextBefore == "" {
		t.Fatalf("unexpected page1: %+v", p1)
	}

	// Insert a new finished batch newer than page1 while client is paginating.
	seedTestJob(t, fx, &Job{ID: "j-mid", BatchID: "b-inserted-mid", Phase: phaseDone, TotalBytes: 99, CreatedAt: t0.Add(6 * time.Minute), UpdatedAt: t0.Add(7 * time.Minute)})

	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations/batches?limit=2&before="+p1.NextBefore, "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("page2 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var p2 BatchListResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &p2)
	if len(p2.Batches) != 2 || p2.Batches[0].BatchID != "b-tie-b" || p2.Batches[1].BatchID != "b-tie-a" || p2.NextBefore == "" {
		t.Fatalf("unexpected page2: %+v", p2)
	}

	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations/batches?limit=2&before="+p2.NextBefore, "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("page3 status=%d body=%s", rec.Code, rec.Body.String())
	}
	var p3 BatchListResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &p3)
	if len(p3.Batches) != 1 || p3.Batches[0].BatchID != "b-oldest" || p3.NextBefore != "" {
		t.Fatalf("unexpected page3: %+v", p3)
	}

	// Default limit is 20 when > 20 batches exist.
	for i := 0; i < 22; i++ {
		ts := t0.Add(-time.Duration(i+1) * time.Minute)
		seedTestJob(t, fx, &Job{ID: fmt.Sprintf("j-extra-%02d", i), BatchID: fmt.Sprintf("b-extra-%02d", i), Phase: phaseDone, CreatedAt: ts, UpdatedAt: ts})
	}
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/relocations/batches", "", "u", "p", "")
	var defPage BatchListResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &defPage)
	if len(defPage.Batches) != 20 || defPage.NextBefore == "" {
		t.Fatalf("default limit expected 20 batches with cursor, got %d next=%q", len(defPage.Batches), defPage.NextBefore)
	}
}
