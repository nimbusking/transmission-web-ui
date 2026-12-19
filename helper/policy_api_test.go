package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// policyHTTPTransmission is a real HTTP Transmission mock supporting session-get,
// session-stats, session-set, and torrent-get over httptest.Server.
type policyHTTPTransmission struct {
	mu                  sync.Mutex
	user, pass          string
	session             PolicySessionState
	stats               SessionStats
	unrestrictedCount   int
	onSessionStatsBlock func()
}

func newPolicyHTTPTransmission() *policyHTTPTransmission {
	return &policyHTTPTransmission{
		user: "u",
		pass: "p",
		session: PolicySessionState{
			SpeedLimitUp:        0,
			SpeedLimitUpEnabled: false,
			PeerLimitGlobal:     500,
			AltSpeedEnabled:     false,
			AltSpeedTimeEnabled: false,
			AltSpeedUp:          50,
		},
		stats: SessionStats{
			CumulativeUploadedBytes: 1_000_000,
			CumulativeSessionCount:  1,
			CumulativeSecondsActive: 3600,
			CurrentUploadedBytes:    500_000,
			CurrentSecondsActive:    1800,
		},
	}
}

func (f *policyHTTPTransmission) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Transmission-Session-Id") != "sid" {
		w.Header().Set("X-Transmission-Session-Id", "sid")
		w.WriteHeader(http.StatusConflict)
		return
	}
	f.mu.Lock()
	wantU, wantP := f.user, f.pass
	f.mu.Unlock()
	if u, p, ok := r.BasicAuth(); !ok || u != wantU || p != wantP {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	var req struct {
		Method    string         `json:"method"`
		Arguments map[string]any `json:"arguments"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)

	if req.Method == "session-stats" {
		f.mu.Lock()
		blk := f.onSessionStatsBlock
		f.mu.Unlock()
		if blk != nil {
			blk()
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	args := map[string]any{}
	switch req.Method {
	case "session-get":
		args = map[string]any{
			"version":                "4.1.0",
			"speed-limit-up":         f.session.SpeedLimitUp,
			"speed-limit-up-enabled": f.session.SpeedLimitUpEnabled,
			"peer-limit-global":      f.session.PeerLimitGlobal,
			"alt-speed-enabled":      f.session.AltSpeedEnabled,
			"alt-speed-time-enabled": f.session.AltSpeedTimeEnabled,
			"alt-speed-up":           f.session.AltSpeedUp,
		}
	case "session-stats":
		args = map[string]any{
			"cumulative-stats": map[string]any{
				"uploadedBytes": f.stats.CumulativeUploadedBytes,
				"sessionCount":  f.stats.CumulativeSessionCount,
				"secondsActive": f.stats.CumulativeSecondsActive,
			},
			"current-stats": map[string]any{
				"uploadedBytes": f.stats.CurrentUploadedBytes,
				"secondsActive": f.stats.CurrentSecondsActive,
			},
		}
	case "session-set":
		if v, ok := req.Arguments["speed-limit-up"].(float64); ok {
			f.session.SpeedLimitUp = int(v)
		}
		if v, ok := req.Arguments["speed-limit-up-enabled"].(bool); ok {
			f.session.SpeedLimitUpEnabled = v
		}
		if v, ok := req.Arguments["peer-limit-global"].(float64); ok {
			f.session.PeerLimitGlobal = int(v)
		}
	case "torrent-get":
		list := make([]map[string]any, 0, f.unrestrictedCount+1)
		list = append(list, map[string]any{"id": 1, "honorsSessionLimits": true})
		for i := 0; i < f.unrestrictedCount; i++ {
			list = append(list, map[string]any{"id": i + 2, "honorsSessionLimits": false})
		}
		args["torrents"] = list
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "arguments": args})
}

type policyAPIFixture struct {
	tr     *policyHTTPTransmission
	srv    *httptest.Server
	clk    *fakePolicyClock
	rpc    *RPC
	auth   *Authenticator
	policy *PolicyController
	api    http.Handler
}

func newPolicyAPIFixture(t *testing.T) *policyAPIFixture {
	t.Helper()
	base := t.TempDir()
	rootDir := filepath.Join(base, "root")
	dataDir := filepath.Join(base, "var")
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tr := newPolicyHTTPTransmission()
	srv := httptest.NewServer(tr)
	t.Cleanup(srv.Close)

	rpc := newRPC(srv.URL, "u", "p")
	auth := newAuthenticator(rpc)
	roots, err := newRoots([]string{rootDir})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := newSettingsStore(filepath.Join(dataDir, "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	jobs, err := newJobStore(filepath.Join(dataDir, "jobs"), rpc, roots, settings)
	if err != nil {
		t.Fatal(err)
	}
	clk := newFakePolicyClock(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	policy := newPolicyControllerWithClock(dataDir, rpc, clk)
	api := newAPIServer(auth, roots, settings, jobs, policy)
	return &policyAPIFixture{
		tr:     tr,
		srv:    srv,
		clk:    clk,
		rpc:    rpc,
		auth:   auth,
		policy: policy,
		api:    api,
	}
}

func TestUploadPolicyAPIStatusCapabilitiesAndEndpoints(t *testing.T) {
	fx := newPolicyAPIFixture(t)

	// 1. GET /status exposes capabilities: ["relocation", "upload-policy"].
	rec := doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /status = %d: %s", rec.Code, rec.Body.String())
	}
	var st struct {
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if len(st.Capabilities) != 2 || st.Capabilities[0] != "relocation" || st.Capabilities[1] != "upload-policy" {
		t.Fatalf("unexpected capabilities: %v", st.Capabilities)
	}

	// Disable relocation feature; upload policy must still operate independently!
	rec = doAPIRequest(t, fx.api, http.MethodPut, "/settings", `{"enabled":false}`, "u", "p", "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /settings failed: %d %s", rec.Code, rec.Body.String())
	}

	// 2. Auth required on upload-policy endpoints.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy", "", "u", "wrong", "")
	assertAPIError(t, rec, http.StatusUnauthorized, "unauthorized")
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/history", "", "", "", "")
	assertAPIError(t, rec, http.StatusUnauthorized, "unauthorized")

	// 3. PUT unknown top-level & nested fields -> 400 invalid_json, config unchanged.
	for _, badJSON := range []string{
		`{"unknown_field": true}`,
		`{"config": {"no_such_layer": 123}}`,
		`{"config": {"daily": {"bad_key": 1}}}`,
		`[]`,
		`{"throttled_mode": true} {"extra": 1}`,
	} {
		rec = doAPIRequest(t, fx.api, http.MethodPut, "/upload-policy", badJSON, "u", "p", "application/json")
		assertAPIError(t, rec, http.StatusBadRequest, "invalid_json")
	}

	// 4. PUT invalid policy config -> 400 invalid_policy, existing config unchanged.
	rec = doAPIRequest(t, fx.api, http.MethodPut, "/upload-policy",
		`{"config":{"instant":{"enabled":false}}}`, "u", "p", "application/json")
	assertAPIError(t, rec, http.StatusBadRequest, "invalid_policy")

	rec = doAPIRequest(t, fx.api, http.MethodPut, "/upload-policy",
		`{"config":{"floor_kbps":500,"daily":{"budget_bytes":10000000000}}}`, "u", "p", "application/json")
	assertAPIError(t, rec, http.StatusBadRequest, "invalid_policy")

	// Verify config unchanged after validation errors.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /upload-policy = %d", rec.Code)
	}
	var view PolicyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Config.FloorKBps != 30 || !view.Config.Instant.Enabled {
		t.Fatalf("config mutated after rejected PUT: %+v", view.Config)
	}

	// 5. Partial config update merges with existing config.
	rec = doAPIRequest(t, fx.api, http.MethodPut, "/upload-policy",
		`{"config":{"daily":{"budget_bytes":12000000000}}}`, "u", "p", "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("partial PUT failed: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Config.Daily.BudgetBytes != 12_000_000_000 || !view.Config.Daily.Enabled || view.Config.FloorKBps != 30 {
		t.Fatalf("partial merge wrong: %+v", view.Config)
	}

	// 6. Alt-speed conflict returns 409, then accept_alt_override enables and reports overridden.
	fx.tr.mu.Lock()
	fx.tr.session.AltSpeedEnabled = true
	fx.tr.session.AltSpeedUp = 0
	fx.tr.mu.Unlock()

	rec = doAPIRequest(t, fx.api, http.MethodPut, "/upload-policy", `{"enabled":true}`, "u", "p", "application/json")
	assertAPIError(t, rec, http.StatusConflict, "alt_speed_conflict")

	rec = doAPIRequest(t, fx.api, http.MethodPut, "/upload-policy",
		`{"enabled":true,"accept_alt_override":true}`, "u", "p", "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("enable with accept_alt_override failed: %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.Phase != PhaseActive || view.Status != "overridden" || !view.Runtime.EffectiveUnlimited {
		t.Fatalf("unexpected enabled overridden view: %+v", view)
	}

	// Simulate upload and verify GET /upload-policy/history.
	fx.clk.Advance(30 * time.Second)
	fx.tr.mu.Lock()
	fx.tr.session.AltSpeedEnabled = false
	fx.tr.stats.CumulativeUploadedBytes += 3_000_000
	fx.tr.stats.CurrentUploadedBytes += 3_000_000
	fx.tr.stats.CurrentSecondsActive += 30
	fx.tr.mu.Unlock()
	_ = fx.policy.StepOnce(context.Background())

	rec = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/history?days=90", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET history = %d %s", rec.Code, rec.Body.String())
	}
	var hist PolicyHistoryResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &hist); err != nil {
		t.Fatal(err)
	}
	if hist.Days != 90 || len(hist.Items) != 1 || hist.Items[0].RawBytes != 3_000_000 || hist.Items[0].EstimatedBytes != 3_300_000 || hist.Items[0].HasEstimated {
		t.Fatalf("unexpected history: %+v", hist)
	}

	// Invalid days parameter -> 400.
	for _, q := range []string{"?days=0", "?days=401", "?days=abc"} {
		rec = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/history"+q, "", "u", "p", "")
		assertAPIError(t, rec, http.StatusBadRequest, "invalid_request")
	}

	// 7. Disable restores original 0 / false / 500 verbatim.
	rec = doAPIRequest(t, fx.api, http.MethodPut, "/upload-policy", `{"enabled":false}`, "u", "p", "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("disable failed: %d %s", rec.Code, rec.Body.String())
	}
	fx.tr.mu.Lock()
	gotSess := fx.tr.session
	fx.tr.mu.Unlock()
	if gotSess.SpeedLimitUp != 0 || gotSess.SpeedLimitUpEnabled || gotSess.PeerLimitGlobal != 500 {
		t.Fatalf("original settings not restored: %+v", gotSess)
	}
}

func TestUploadPolicyGETNonBlockingDuringSlowRPC(t *testing.T) {
	fx := newPolicyAPIFixture(t)
	fx.policy.pollInterval = 5 * time.Millisecond

	// Warm auth cache so GET doesn't need to call Transmission for auth.
	rec := doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("initial GET = %d", rec.Code)
	}
	// Enable policy first.
	rec = doAPIRequest(t, fx.api, http.MethodPut, "/upload-policy", `{"enabled":true}`, "u", "p", "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("enable = %d %s", rec.Code, rec.Body.String())
	}

	inStats := make(chan struct{})
	releaseStats := make(chan struct{})
	var once sync.Once
	fx.tr.mu.Lock()
	fx.tr.onSessionStatsBlock = func() {
		once.Do(func() {
			close(inStats)
			<-releaseStats
		})
	}
	fx.tr.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fx.policy.Start(ctx)
	<-inStats

	// All GET policy & audit endpoints must return promptly while RPC is blocked!
	done := make(chan struct{})
	go func() {
		r1 := doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy", "", "u", "p", "")
		r2 := doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/history?days=7", "", "u", "p", "")
		r3 := doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/audit/report?hours=24", "", "u", "p", "")
		r4 := doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/audit?hours=24", "", "u", "p", "")
		if r1.Code != http.StatusOK || r2.Code != http.StatusOK || r3.Code != http.StatusOK || r4.Code != http.StatusOK {
			t.Errorf("GET failed while RPC blocked: %d %d %d %d", r1.Code, r2.Code, r3.Code, r4.Code)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(300 * time.Millisecond):
		close(releaseStats)
		t.Fatal("GET endpoints blocked on slow RPC!")
	}

	close(releaseStats)
	cancel()
	fx.policy.Shutdown()
}

func TestUploadPolicyAuditEndpointsAndAccessLogSuppression(t *testing.T) {
	fx := newPolicyAPIFixture(t)

	// 1. Auth required on both audit endpoints.
	rec := doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/audit/report", "", "u", "wrong", "")
	assertAPIError(t, rec, http.StatusUnauthorized, "unauthorized")
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/audit", "", "", "", "")
	assertAPIError(t, rec, http.StatusUnauthorized, "unauthorized")

	// 2. Invalid hours parameter -> 400 invalid_request.
	for _, ep := range []string{"/upload-policy/audit/report", "/upload-policy/audit"} {
		for _, q := range []string{"?hours=0", "?hours=-1", "?hours=721", "?hours=abc"} {
			rec = doAPIRequest(t, fx.api, http.MethodGet, ep+q, "", "u", "p", "")
			assertAPIError(t, rec, http.StatusBadRequest, "invalid_request")
		}
	}

	// 3. Before policy is ever enabled (no audit file yet): both return 200 cleanly.
	rec = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/audit/report", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("empty audit report = %d: %s", rec.Code, rec.Body.String())
	}
	var emptyRep AuditReport
	if err := json.Unmarshal(rec.Body.Bytes(), &emptyRep); err != nil {
		t.Fatal(err)
	}
	if emptyRep.Verdict != "insufficient" || emptyRep.RequestedHours != 48 {
		t.Fatalf("unexpected empty audit report: %+v", emptyRep)
	}

	rec = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/audit", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("empty audit download = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("unexpected Content-Type: %q", rec.Header().Get("Content-Type"))
	}
	if len(strings.TrimSpace(rec.Body.String())) != 0 {
		t.Fatalf("expected empty body when no audit file exists, got %q", rec.Body.String())
	}

	// 4. Enable policy and run 10 ticks (5 minutes -> 1 interval).
	rec = doAPIRequest(t, fx.api, http.MethodPut, "/upload-policy", `{"enabled":true}`, "u", "p", "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("enable = %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < 10; i++ {
		fx.clk.Advance(30 * time.Second)
		fx.tr.mu.Lock()
		fx.tr.stats.CumulativeUploadedBytes += 3_000_000
		fx.tr.stats.CurrentUploadedBytes += 3_000_000
		fx.tr.stats.CurrentSecondsActive += 30
		fx.tr.mu.Unlock()
		if err := fx.policy.StepOnce(context.Background()); err != nil {
			t.Fatal(err)
		}
	}

	rec = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/audit/report?hours=24", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET audit report = %d: %s", rec.Code, rec.Body.String())
	}
	var rep AuditReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.RequestedHours != 24 || rep.Summary.IntervalCount != 1 || rep.Summary.TotalRawBytes != 30_000_000 {
		t.Fatalf("unexpected report: %+v", rep)
	}

	rec = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/audit?hours=24", "", "u", "p", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET audit download = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Disposition"), "upload-audit.jsonl") {
		t.Fatalf("missing attachment filename in Content-Disposition: %q", rec.Header().Get("Content-Disposition"))
	}
	bodyStr := rec.Body.String()
	lines := strings.Split(strings.TrimSpace(bodyStr), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected events + interval in audit download, got %d lines: %s", len(lines), bodyStr)
	}
	if strings.Contains(bodyStr, fx.srv.URL) || strings.Contains(bodyStr, "http://") {
		t.Fatalf("audit download leaked RPC URL: %s", bodyStr)
	}

	// 5. Access log suppression check:
	// GET /upload-policy, /upload-policy/audit, /upload-policy/audit/report returning 200 MUST NOT log;
	// non-200 on those endpoints and 200 on other endpoints MUST log.
	var logBuf bytes.Buffer
	origOut := log.Writer()
	log.SetOutput(&logBuf)
	defer log.SetOutput(origOut)

	// Suppressed 200 requests.
	for _, ep := range []string{"/upload-policy", "/upload-policy/audit?hours=24", "/upload-policy/audit/report?hours=24"} {
		r := doAPIRequest(t, fx.api, http.MethodGet, ep, "", "u", "p", "")
		if r.Code != http.StatusOK {
			t.Fatalf("GET %s = %d", ep, r.Code)
		}
	}
	if got := strings.TrimSpace(logBuf.String()); got != "" {
		t.Fatalf("expected 0 access log lines for 200 GET policy/audit endpoints, got:\n%s", got)
	}

	// Non-200 on those endpoints MUST still be logged!
	_ = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/audit/report?hours=999", "", "u", "p", "")
	_ = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/audit", "", "u", "wrong", "")
	_ = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy", "", "u", "wrong", "")
	// Normal 200 endpoints MUST still be logged!
	_ = doAPIRequest(t, fx.api, http.MethodGet, "/status", "", "u", "p", "")
	_ = doAPIRequest(t, fx.api, http.MethodGet, "/upload-policy/history?days=7", "", "u", "p", "")

	logged := logBuf.String()
	for _, want := range []string{
		"GET " + apiPrefix + "/upload-policy/audit/report 400",
		"GET " + apiPrefix + "/upload-policy/audit 401",
		"GET " + apiPrefix + "/upload-policy 401",
		"GET " + apiPrefix + "/status 200",
		"GET " + apiPrefix + "/upload-policy/history 200",
	} {
		if !strings.Contains(logged, want) {
			t.Fatalf("expected access log line %q, got:\n%s", want, logged)
		}
	}
}
