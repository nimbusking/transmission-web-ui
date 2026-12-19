package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestValidateRPCCallSessionSetAndWhitelist(t *testing.T) {
	// Valid policy writes.
	validPolicy := []map[string]any{
		{"speed-limit-up": 10, "speed-limit-up-enabled": true},
		{"speed-limit-up": 500, "speed-limit-up-enabled": true, "peer-limit-global": 200},
		{"speed-limit-up": 1000000, "speed-limit-up-enabled": true, "peer-limit-global": 0},
		{"peer-limit-global": 150},
	}
	for i, args := range validPolicy {
		if err := validateRPCCall("session-set", args); err != nil {
			t.Fatalf("case %d: expected valid policy session-set, got %v", i, err)
		}
	}

	// Invalid policy writes: 0, <10, out of range, false enabled, missing enabled, wrong types, unauthorized fields.
	invalidPolicy := []struct {
		name string
		args any
	}{
		{"nil args", nil},
		{"empty map", map[string]any{}},
		{"speed zero", map[string]any{"speed-limit-up": 0, "speed-limit-up-enabled": true}},
		{"speed below 10", map[string]any{"speed-limit-up": 9, "speed-limit-up-enabled": true}},
		{"speed negative", map[string]any{"speed-limit-up": -5, "speed-limit-up-enabled": true}},
		{"speed above max", map[string]any{"speed-limit-up": 1000001, "speed-limit-up-enabled": true}},
		{"speed float", map[string]any{"speed-limit-up": 50.0, "speed-limit-up-enabled": true}},
		{"speed string", map[string]any{"speed-limit-up": "50", "speed-limit-up-enabled": true}},
		{"missing speed-limit-up-enabled", map[string]any{"speed-limit-up": 50}},
		{"speed-limit-up-enabled false", map[string]any{"speed-limit-up": 50, "speed-limit-up-enabled": false}},
		{"only speed-limit-up-enabled false", map[string]any{"speed-limit-up-enabled": false}},
		{"enabled int type", map[string]any{"speed-limit-up": 50, "speed-limit-up-enabled": 1}},
		{"peer negative", map[string]any{"peer-limit-global": -1}},
		{"peer above max", map[string]any{"peer-limit-global": 1000001}},
		{"peer float", map[string]any{"peer-limit-global": 100.5}},
		{"unauthorized alt-speed-enabled", map[string]any{"alt-speed-enabled": false}},
		{"unauthorized alt-speed-time-enabled", map[string]any{"alt-speed-time-enabled": false}},
		{"unauthorized mixed", map[string]any{"speed-limit-up": 50, "speed-limit-up-enabled": true, "download-dir": "/tmp"}},
		{"unauthorized speed-limit-down", map[string]any{"speed-limit-down": 100}},
		{"wrong args type", struct{}{}},
	}
	for _, tc := range invalidPolicy {
		if err := validateRPCCall("session-set", tc.args); err == nil {
			t.Errorf("%s: expected error, got nil", tc.name)
		}
	}

	// Restore args allow 0, <10, and enabled=false, but reject negative values.
	for _, r := range []sessionRestoreArgs{
		{SpeedLimitUp: 0, SpeedLimitUpEnabled: false, PeerLimitGlobal: 0},
		{SpeedLimitUp: 5, SpeedLimitUpEnabled: true, PeerLimitGlobal: 50},
	} {
		if err := validateRPCCall("session-set", r); err != nil {
			t.Fatalf("expected valid restore args %+v, got %v", r, err)
		}
	}
	for _, r := range []sessionRestoreArgs{
		{SpeedLimitUp: -1, SpeedLimitUpEnabled: true, PeerLimitGlobal: 100},
		{SpeedLimitUp: 100, SpeedLimitUpEnabled: true, PeerLimitGlobal: -1},
	} {
		if err := validateRPCCall("session-set", r); err == nil {
			t.Errorf("expected invalid restore args %+v to fail", r)
		}
	}

	// Existing torrent-set-location constraints must remain strictly enforced.
	if err := validateRPCCall("torrent-set-location", map[string]any{"ids": []string{"a"}, "location": "/x", "move": false}); err != nil {
		t.Fatalf("valid torrent-set-location failed: %v", err)
	}
	for _, bad := range []any{
		nil,
		map[string]any{"ids": []string{"a"}, "location": "/x"},
		map[string]any{"ids": []string{"a"}, "location": "/x", "move": true},
		map[string]any{"ids": []string{"a"}, "location": "/x", "move": "false"},
	} {
		if err := validateRPCCall("torrent-set-location", bad); err == nil {
			t.Errorf("expected torrent-set-location %v to fail", bad)
		}
	}

	// Disallowed methods still rejected.
	for _, m := range []string{"torrent-remove", "torrent-set", "session-close"} {
		if err := validateRPCCall(m, map[string]any{}); err == nil {
			t.Errorf("expected disallowed method %q to fail", m)
		}
	}
}

func TestRPCSetSessionPolicyVsRestoreAndPreSendRejection(t *testing.T) {
	var hits atomic.Int32
	var lastMethod string
	var lastArgs map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("X-Transmission-Session-Id") != "sid" {
			w.Header().Set("X-Transmission-Session-Id", "sid")
			w.WriteHeader(http.StatusConflict)
			return
		}
		var req struct {
			Method    string         `json:"method"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode rpc request: %v", err)
		}
		lastMethod = req.Method
		lastArgs = req.Arguments
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "arguments": map[string]any{}})
	}))
	defer srv.Close()

	rpc := newRPC(srv.URL, "u", "p")
	ctx := context.Background()

	// Unauthorized field and invalid speed must fail BEFORE any HTTP call.
	if err := rpc.Call(ctx, "session-set", map[string]any{"alt-speed-enabled": false}, nil); err == nil {
		t.Fatal("expected unauthorized field to fail")
	}
	if err := rpc.SetSessionPolicy(ctx, PolicySessionWrite{SpeedLimitUp: 0}); err == nil {
		t.Fatal("expected policy speed 0 to fail")
	}
	if err := rpc.SetSessionPolicy(ctx, PolicySessionWrite{SpeedLimitUp: 9}); err == nil {
		t.Fatal("expected policy speed 9 to fail")
	}
	if err := rpc.RestoreSessionOriginal(ctx, OriginalSessionSnapshot{SpeedLimitUp: 0}); err == nil {
		t.Fatal("expected snapshot without rpc_url to fail")
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests for rejected calls, got %d", hits.Load())
	}

	// Valid policy write sends speed-limit-up-enabled=true.
	peers := 180
	if err := rpc.SetSessionPolicy(ctx, PolicySessionWrite{SpeedLimitUp: 120, PeerLimitGlobal: &peers}); err != nil {
		t.Fatalf("SetSessionPolicy failed: %v", err)
	}
	if lastMethod != "session-set" || lastArgs["speed-limit-up"] != float64(120) ||
		lastArgs["speed-limit-up-enabled"] != true || lastArgs["peer-limit-global"] != float64(180) {
		t.Fatalf("unexpected policy payload: method=%s args=%v", lastMethod, lastArgs)
	}

	// Valid restore allows 0, <10, and enabled=false.
	for _, snap := range []OriginalSessionSnapshot{
		{RPCURL: srv.URL, SpeedLimitUp: 0, SpeedLimitUpEnabled: false, PeerLimitGlobal: 0},
		{RPCURL: srv.URL, SpeedLimitUp: 5, SpeedLimitUpEnabled: true, PeerLimitGlobal: 50},
	} {
		if err := rpc.RestoreSessionOriginal(ctx, snap); err != nil {
			t.Fatalf("RestoreSessionOriginal(%+v) failed: %v", snap, err)
		}
		if lastMethod != "session-set" ||
			lastArgs["speed-limit-up"] != float64(snap.SpeedLimitUp) ||
			lastArgs["speed-limit-up-enabled"] != snap.SpeedLimitUpEnabled ||
			lastArgs["peer-limit-global"] != float64(snap.PeerLimitGlobal) {
			t.Fatalf("unexpected restore payload: %v", lastArgs)
		}
	}
}

func TestRPCGetPolicySessionMissingVsZeroAndStats(t *testing.T) {
	var respArgs any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Transmission-Session-Id") != "sid" {
			w.Header().Set("X-Transmission-Session-Id", "sid")
			w.WriteHeader(http.StatusConflict)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "success", "arguments": respArgs})
	}))
	defer srv.Close()

	rpc := newRPC(srv.URL, "u", "p")
	ctx := context.Background()

	// All zero / false values must succeed and preserve zero values.
	respArgs = map[string]any{
		"speed-limit-up":         0,
		"speed-limit-up-enabled": false,
		"peer-limit-global":      0,
		"alt-speed-enabled":      false,
		"alt-speed-time-enabled": false,
		"alt-speed-up":           0,
	}
	st, err := rpc.GetPolicySession(ctx)
	if err != nil {
		t.Fatalf("all-zero session-get should succeed, got %v", err)
	}
	if st.SpeedLimitUp != 0 || st.SpeedLimitUpEnabled || st.PeerLimitGlobal != 0 ||
		st.AltSpeedEnabled || st.AltSpeedTimeEnabled || st.AltSpeedUp != 0 {
		t.Fatalf("unexpected zero session state: %+v", st)
	}

	// Missing each required field individually must fail with errInvalidSessionResponse.
	for _, missing := range policySessionFields {
		m := map[string]any{
			"speed-limit-up":         100,
			"speed-limit-up-enabled": true,
			"peer-limit-global":      200,
			"alt-speed-enabled":      false,
			"alt-speed-time-enabled": false,
			"alt-speed-up":           50,
		}
		delete(m, missing)
		respArgs = m
		_, err := rpc.GetPolicySession(ctx)
		if !errors.Is(err, errInvalidSessionResponse) {
			t.Errorf("missing %q: expected errInvalidSessionResponse, got %v", missing, err)
		}
	}

	// Null, float, string, negative values must fail.
	badOverrides := []map[string]any{
		{"speed-limit-up": nil},
		{"speed-limit-up": 12.5},
		{"speed-limit-up": "100"},
		{"speed-limit-up": -1},
		{"speed-limit-up-enabled": nil},
		{"speed-limit-up-enabled": 1},
		{"alt-speed-enabled": "false"},
		{"peer-limit-global": -5},
	}
	for i, ov := range badOverrides {
		m := map[string]any{
			"speed-limit-up":         100,
			"speed-limit-up-enabled": true,
			"peer-limit-global":      200,
			"alt-speed-enabled":      false,
			"alt-speed-time-enabled": false,
			"alt-speed-up":           50,
		}
		for k, v := range ov {
			m[k] = v
		}
		respArgs = m
		if _, err := rpc.GetPolicySession(ctx); !errors.Is(err, errInvalidSessionResponse) {
			t.Errorf("bad override %d (%v): expected errInvalidSessionResponse, got %v", i, ov, err)
		}
	}

	// session-stats: zero values succeed, missing fields fail.
	respArgs = map[string]any{
		"cumulative-stats": map[string]any{
			"uploadedBytes": 0,
			"sessionCount":  0,
			"secondsActive": 0,
		},
		"current-stats": map[string]any{
			"uploadedBytes": 0,
			"secondsActive": 0,
		},
	}
	stats, err := rpc.GetSessionStats(ctx)
	if err != nil {
		t.Fatalf("zero session-stats failed: %v", err)
	}
	if stats.CumulativeUploadedBytes != 0 || stats.CurrentUploadedBytes != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	respArgs = map[string]any{
		"cumulative-stats": map[string]any{"uploadedBytes": 100, "secondsActive": 10}, // missing sessionCount
		"current-stats":    map[string]any{"uploadedBytes": 10, "secondsActive": 10},
	}
	if _, err := rpc.GetSessionStats(ctx); !errors.Is(err, errInvalidSessionResponse) {
		t.Fatalf("missing sessionCount should fail with errInvalidSessionResponse, got %v", err)
	}

	// CountUnrestrictedTorrents counts honorsSessionLimits=false only.
	respArgs = map[string]any{
		"torrents": []map[string]any{
			{"id": 1, "honorsSessionLimits": true},
			{"id": 2, "honorsSessionLimits": false},
			{"id": 3, "honorsSessionLimits": false},
		},
	}
	n, err := rpc.CountUnrestrictedTorrents(ctx)
	if err != nil || n != 2 {
		t.Fatalf("CountUnrestrictedTorrents=%d err=%v, want 2", n, err)
	}
}

func TestPeerLimitGlobalUint16Bounds(t *testing.T) {
	if maxPolicyPeerLimitGlobal != 65535 {
		t.Fatalf("maxPolicyPeerLimitGlobal = %d, want 65535", maxPolicyPeerLimitGlobal)
	}

	// RPC session-set whitelist bounds: 65535 allowed, 65536 rejected.
	if err := validateRPCCall("session-set", map[string]any{"peer-limit-global": 65535}); err != nil {
		t.Fatalf("peer-limit-global=65535 should be valid, got %v", err)
	}
	if err := validateRPCCall("session-set", map[string]any{"peer-limit-global": 65536}); err == nil {
		t.Fatal("peer-limit-global=65536 should be rejected (exceeds uint16 max)")
	}

	// Policy config validation bounds: 65535 allowed, 65536 rejected.
	cfgOk := DefaultPolicyConfig()
	cfgOk.PeerLimit.Enabled = true
	cfgOk.PeerLimit.MaxPeers = 65535
	if err := ValidatePolicyConfig(cfgOk); err != nil {
		t.Fatalf("peer_limit.max_peers=65535 should be valid, got %v", err)
	}

	cfgBad := DefaultPolicyConfig()
	cfgBad.PeerLimit.Enabled = true
	cfgBad.PeerLimit.MaxPeers = 65536
	if err := ValidatePolicyConfig(cfgBad); err == nil {
		t.Fatal("peer_limit.max_peers=65536 should be rejected (exceeds uint16 max)")
	}
}
