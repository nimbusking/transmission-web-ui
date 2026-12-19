package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

// errUnauthorized means Transmission rejected the credentials.
var errUnauthorized = errors.New("transmission rejected credentials")

// errInvalidSessionResponse means Transmission responded with success but omitted
// or returned wrong types for required session fields.
var errInvalidSessionResponse = errors.New("invalid or incomplete transmission session response")

const (
	minPolicySpeedLimitKBps  = 10
	maxPolicySpeedLimitKBps  = 1000000
	maxPolicyPeerLimitGlobal = 65535
)

// allowedMethods is the only RPC surface the helper may use.
var allowedMethods = map[string]bool{
	"session-get":          true,
	"session-stats":        true,
	"session-set":          true,
	"torrent-get":          true,
	"torrent-stop":         true,
	"torrent-start":        true,
	"torrent-set-location": true,
	"torrent-verify":       true,
}

type RPC struct {
	url, user, pass string
	hc              *http.Client
	mu              sync.Mutex
	sid             string
}

func newRPC(url, user, pass string) *RPC {
	return &RPC{url: url, user: user, pass: pass, hc: &http.Client{Timeout: 30 * time.Second}}
}

// URL returns the configured Transmission RPC endpoint URL.
func (c *RPC) URL() string {
	return c.url
}

// Call uses the helper's own credentials.
func (c *RPC) Call(ctx context.Context, method string, args, out any) error {
	return c.call(ctx, c.user, c.pass, method, args, out)
}

// CheckCredentials returns nil when Transmission accepts user/pass.
func (c *RPC) CheckCredentials(ctx context.Context, user, pass string) error {
	return c.call(ctx, user, pass, "session-get", map[string]any{"fields": []string{"version"}}, nil)
}

// sessionRestoreArgs is the restricted payload type used solely by
// RestoreSessionOriginal so validateRPCCall can permit exact snapshot values
// (including 0, < 10, and speed-limit-up-enabled:false) without relaxing policy writes.
type sessionRestoreArgs struct {
	SpeedLimitUp        int  `json:"speed-limit-up"`
	SpeedLimitUpEnabled bool `json:"speed-limit-up-enabled"`
	PeerLimitGlobal     int  `json:"peer-limit-global"`
}

func asStrictInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int32:
		return int(n), true
	case int64:
		if int64(int(n)) != n {
			return 0, false
		}
		return int(n), true
	default:
		return 0, false
	}
}

func validateRPCCall(method string, args any) error {
	if !allowedMethods[method] {
		return fmt.Errorf("rpc method %q is not allowed", method)
	}
	switch method {
	case "torrent-set-location":
		m, ok := args.(map[string]any)
		if !ok {
			return errors.New("torrent-set-location requires map arguments with move:false")
		}
		mv, present := m["move"]
		if !present {
			return errors.New("torrent-set-location must explicitly specify move:false")
		}
		mvBool, ok := mv.(bool)
		if !ok || mvBool {
			return errors.New("torrent-set-location is only permitted with move:false")
		}
	case "session-set":
		switch a := args.(type) {
		case sessionRestoreArgs:
			if a.SpeedLimitUp < 0 {
				return fmt.Errorf("session-set restore speed-limit-up %d must be >= 0", a.SpeedLimitUp)
			}
			if a.PeerLimitGlobal < 0 {
				return fmt.Errorf("session-set restore peer-limit-global %d must be >= 0", a.PeerLimitGlobal)
			}
			return nil
		case map[string]any:
			if len(a) == 0 {
				return errors.New("session-set requires at least one allowed field")
			}
			hasSpeed := false
			hasSpeedEnabled := false
			for k, v := range a {
				switch k {
				case "speed-limit-up":
					n, ok := asStrictInt(v)
					if !ok {
						return fmt.Errorf("session-set field %q must be an integer", k)
					}
					if n < minPolicySpeedLimitKBps || n > maxPolicySpeedLimitKBps {
						return fmt.Errorf("session-set policy speed-limit-up %d out of range [%d, %d]", n, minPolicySpeedLimitKBps, maxPolicySpeedLimitKBps)
					}
					hasSpeed = true
				case "speed-limit-up-enabled":
					b, ok := v.(bool)
					if !ok {
						return fmt.Errorf("session-set field %q must be a boolean", k)
					}
					if !b {
						return errors.New("session-set policy write requires speed-limit-up-enabled=true")
					}
					hasSpeedEnabled = true
				case "peer-limit-global":
					n, ok := asStrictInt(v)
					if !ok {
						return fmt.Errorf("session-set field %q must be an integer", k)
					}
					if n < 0 || n > maxPolicyPeerLimitGlobal {
						return fmt.Errorf("session-set peer-limit-global %d out of range [0, %d]", n, maxPolicyPeerLimitGlobal)
					}
				default:
					return fmt.Errorf("session-set field %q is not allowed", k)
				}
			}
			if hasSpeed && !hasSpeedEnabled {
				return errors.New("session-set policy write with speed-limit-up must also set speed-limit-up-enabled=true")
			}
			return nil
		default:
			return errors.New("session-set requires policy map or restore snapshot arguments")
		}
	}
	return nil
}

func (c *RPC) call(ctx context.Context, user, pass, method string, args, out any) error {
	if err := validateRPCCall(method, args); err != nil {
		return err
	}
	if args == nil {
		args = map[string]any{}
	}
	body, err := json.Marshal(map[string]any{"method": method, "arguments": args})
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if user != "" || pass != "" {
			req.SetBasicAuth(user, pass)
		}
		c.mu.Lock()
		if c.sid != "" {
			req.Header.Set("X-Transmission-Session-Id", c.sid)
		}
		c.mu.Unlock()

		resp, err := c.hc.Do(req)
		if err != nil {
			return err
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if err != nil {
			return err
		}
		switch resp.StatusCode {
		case http.StatusConflict:
			c.mu.Lock()
			c.sid = resp.Header.Get("X-Transmission-Session-Id")
			c.mu.Unlock()
			continue
		case http.StatusUnauthorized, http.StatusForbidden:
			return errUnauthorized
		case http.StatusOK:
		default:
			return fmt.Errorf("%s: HTTP %d", method, resp.StatusCode)
		}
		var envelope struct {
			Result    string          `json:"result"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return fmt.Errorf("%s: bad response: %w", method, err)
		}
		if envelope.Result != "success" {
			return fmt.Errorf("%s: %s", method, envelope.Result)
		}
		if out != nil && len(envelope.Arguments) > 0 {
			return json.Unmarshal(envelope.Arguments, out)
		}
		return nil
	}
	return fmt.Errorf("%s: session id negotiation failed", method)
}

// rpcWanted unmarshals elements of Transmission's torrent-get "wanted" field,
// accepting both JSON integers (0/1, standard Transmission RPC) and booleans.
type rpcWanted bool

func (w *rpcWanted) UnmarshalJSON(b []byte) error {
	var bv bool
	if err := json.Unmarshal(b, &bv); err == nil {
		*w = rpcWanted(bv)
		return nil
	}
	var iv int
	if err := json.Unmarshal(b, &iv); err == nil {
		*w = rpcWanted(iv != 0)
		return nil
	}
	return fmt.Errorf("invalid wanted value: %s", string(b))
}

type rpcFile struct {
	Name   string `json:"name"`
	Length int64  `json:"length"`
}

type rpcTorrent struct {
	ID            int         `json:"id"`
	Name          string      `json:"name"`
	HashString    string      `json:"hashString"`
	DownloadDir   string      `json:"downloadDir"`
	Status        int         `json:"status"`
	Error         int         `json:"error"`
	ErrorString   string      `json:"errorString"`
	LeftUntilDone int64       `json:"leftUntilDone"`
	PercentDone   float64     `json:"percentDone"`
	Files         []rpcFile   `json:"files"`
	Wanted        []rpcWanted `json:"wanted"`
}

const (
	statusStopped   = 0
	statusCheckWait = 1
	statusChecking  = 2
)

// Transmission torrent-get "error" codes (libtransmission tr_stat_errtype).
// Only trErrLocal (3) relates to local data/storage; 1 and 2 are tracker status.
const (
	trErrNone           = 0
	trErrTrackerWarning = 1
	trErrTrackerError   = 2
	trErrLocal          = 3
)

func hasLocalError(t *rpcTorrent) bool {
	return t != nil && t.Error == trErrLocal
}

func isTrackerError(t *rpcTorrent) bool {
	return t != nil && (t.Error == trErrTrackerWarning || t.Error == trErrTrackerError)
}

var errTorrentNotFound = errors.New("torrent not found")

func (c *RPC) Torrent(ctx context.Context, hash string, withFiles bool) (*rpcTorrent, error) {
	list, err := c.Torrents(ctx, []string{hash}, withFiles)
	if err != nil {
		return nil, err
	}
	t, ok := list[hash]
	if !ok {
		return nil, fmt.Errorf("%w: %s", errTorrentNotFound, hash)
	}
	return t, nil
}

// Torrents fetches multiple torrents by hash in a single torrent-get call.
func (c *RPC) Torrents(ctx context.Context, hashes []string, withFiles bool) (map[string]*rpcTorrent, error) {
	fields := []string{"id", "name", "hashString", "downloadDir", "status", "error", "errorString", "leftUntilDone", "percentDone"}
	if withFiles {
		fields = append(fields, "files", "wanted")
	}
	var out struct {
		Torrents []rpcTorrent `json:"torrents"`
	}
	if err := c.Call(ctx, "torrent-get", map[string]any{"ids": hashes, "fields": fields}, &out); err != nil {
		return nil, err
	}
	res := make(map[string]*rpcTorrent, len(out.Torrents))
	for i := range out.Torrents {
		t := out.Torrents[i]
		res[normalizeHash(t.HashString)] = &t
	}
	return res, nil
}

// OriginalSessionSnapshot holds the exact managed Transmission fields captured
// before policy takeover so they can be restored verbatim on disable.
type OriginalSessionSnapshot struct {
	RPCURL              string `json:"rpc_url"`
	SpeedLimitUp        int    `json:"speed_limit_up"`
	SpeedLimitUpEnabled bool   `json:"speed_limit_up_enabled"`
	PeerLimitGlobal     int    `json:"peer_limit_global"`
	CapturedAt          string `json:"captured_at"`
}

func (s OriginalSessionSnapshot) Validate() error {
	if s.RPCURL == "" {
		return errors.New("snapshot missing rpc_url")
	}
	if s.SpeedLimitUp < 0 {
		return fmt.Errorf("snapshot speed_limit_up %d must be >= 0", s.SpeedLimitUp)
	}
	if s.PeerLimitGlobal < 0 {
		return fmt.Errorf("snapshot peer_limit_global %d must be >= 0", s.PeerLimitGlobal)
	}
	return nil
}

// PolicySessionWrite is the typed payload for policy-driven session-set writes.
// speed-limit-up-enabled is always written as true.
type PolicySessionWrite struct {
	SpeedLimitUp    int
	PeerLimitGlobal *int
}

// PolicySessionState holds the six Transmission session fields required by the
// upload policy control loop.
type PolicySessionState struct {
	SpeedLimitUp        int
	SpeedLimitUpEnabled bool
	PeerLimitGlobal     int
	AltSpeedEnabled     bool
	AltSpeedTimeEnabled bool
	AltSpeedUp          int
}

// SessionStats holds the cumulative and current-session upload counters from
// Transmission's session-stats RPC.
type SessionStats struct {
	CumulativeUploadedBytes int64
	CumulativeSessionCount  int64
	CumulativeSecondsActive int64
	CurrentUploadedBytes    int64
	CurrentSecondsActive    int64
}

func decodeStrictJSONInt(m map[string]json.RawMessage, field string) (int, error) {
	v, err := decodeStrictJSONInt64(m, field)
	if err != nil {
		return 0, err
	}
	if int64(int(v)) != v {
		return 0, fmt.Errorf("%w: field %q overflows int", errInvalidSessionResponse, field)
	}
	return int(v), nil
}

func decodeStrictJSONInt64(m map[string]json.RawMessage, field string) (int64, error) {
	raw, ok := m[field]
	if !ok {
		return 0, fmt.Errorf("%w: missing field %q", errInvalidSessionResponse, field)
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, fmt.Errorf("%w: null field %q", errInvalidSessionResponse, field)
	}
	var v int64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return 0, fmt.Errorf("%w: field %q must be integer: %v", errInvalidSessionResponse, field, err)
	}
	if v < 0 {
		return 0, fmt.Errorf("%w: field %q must be non-negative (got %d)", errInvalidSessionResponse, field, v)
	}
	return v, nil
}

func decodeStrictJSONBool(m map[string]json.RawMessage, field string) (bool, error) {
	raw, ok := m[field]
	if !ok {
		return false, fmt.Errorf("%w: missing field %q", errInvalidSessionResponse, field)
	}
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("true")) {
		return true, nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return false, nil
	}
	return false, fmt.Errorf("%w: field %q must be boolean", errInvalidSessionResponse, field)
}

var policySessionFields = []string{
	"speed-limit-up",
	"speed-limit-up-enabled",
	"peer-limit-global",
	"alt-speed-enabled",
	"alt-speed-time-enabled",
	"alt-speed-up",
}

// GetPolicySession reads the 6 policy-relevant fields from Transmission and
// rejects missing, null, negative, or mistyped values (distinguishing missing from 0/false).
func (c *RPC) GetPolicySession(ctx context.Context) (PolicySessionState, error) {
	var raw map[string]json.RawMessage
	if err := c.Call(ctx, "session-get", map[string]any{"fields": policySessionFields}, &raw); err != nil {
		return PolicySessionState{}, err
	}
	if raw == nil {
		return PolicySessionState{}, fmt.Errorf("%w: empty session-get arguments", errInvalidSessionResponse)
	}
	speedUp, err := decodeStrictJSONInt(raw, "speed-limit-up")
	if err != nil {
		return PolicySessionState{}, err
	}
	speedUpEnabled, err := decodeStrictJSONBool(raw, "speed-limit-up-enabled")
	if err != nil {
		return PolicySessionState{}, err
	}
	peerLimit, err := decodeStrictJSONInt(raw, "peer-limit-global")
	if err != nil {
		return PolicySessionState{}, err
	}
	altEnabled, err := decodeStrictJSONBool(raw, "alt-speed-enabled")
	if err != nil {
		return PolicySessionState{}, err
	}
	altTimeEnabled, err := decodeStrictJSONBool(raw, "alt-speed-time-enabled")
	if err != nil {
		return PolicySessionState{}, err
	}
	altUp, err := decodeStrictJSONInt(raw, "alt-speed-up")
	if err != nil {
		return PolicySessionState{}, err
	}
	return PolicySessionState{
		SpeedLimitUp:        speedUp,
		SpeedLimitUpEnabled: speedUpEnabled,
		PeerLimitGlobal:     peerLimit,
		AltSpeedEnabled:     altEnabled,
		AltSpeedTimeEnabled: altTimeEnabled,
		AltSpeedUp:          altUp,
	}, nil
}

// GetSessionStats reads cumulative and current session upload counters from Transmission.
func (c *RPC) GetSessionStats(ctx context.Context) (SessionStats, error) {
	var raw map[string]json.RawMessage
	if err := c.Call(ctx, "session-stats", map[string]any{}, &raw); err != nil {
		return SessionStats{}, err
	}
	if raw == nil {
		return SessionStats{}, fmt.Errorf("%w: empty session-stats arguments", errInvalidSessionResponse)
	}
	decodeSub := func(name string) (map[string]json.RawMessage, error) {
		subRaw, ok := raw[name]
		if !ok {
			return nil, fmt.Errorf("%w: missing %q", errInvalidSessionResponse, name)
		}
		trimmed := bytes.TrimSpace(subRaw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return nil, fmt.Errorf("%w: null %q", errInvalidSessionResponse, name)
		}
		var sub map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &sub); err != nil {
			return nil, fmt.Errorf("%w: invalid %q: %v", errInvalidSessionResponse, name, err)
		}
		return sub, nil
	}
	cum, err := decodeSub("cumulative-stats")
	if err != nil {
		return SessionStats{}, err
	}
	cur, err := decodeSub("current-stats")
	if err != nil {
		return SessionStats{}, err
	}
	cumUp, err := decodeStrictJSONInt64(cum, "uploadedBytes")
	if err != nil {
		return SessionStats{}, err
	}
	cumSess, err := decodeStrictJSONInt64(cum, "sessionCount")
	if err != nil {
		return SessionStats{}, err
	}
	cumSec, err := decodeStrictJSONInt64(cum, "secondsActive")
	if err != nil {
		return SessionStats{}, err
	}
	curUp, err := decodeStrictJSONInt64(cur, "uploadedBytes")
	if err != nil {
		return SessionStats{}, err
	}
	curSec, err := decodeStrictJSONInt64(cur, "secondsActive")
	if err != nil {
		return SessionStats{}, err
	}
	return SessionStats{
		CumulativeUploadedBytes: cumUp,
		CumulativeSessionCount:  cumSess,
		CumulativeSecondsActive: cumSec,
		CurrentUploadedBytes:    curUp,
		CurrentSecondsActive:    curSec,
	}, nil
}

// SetSessionPolicy writes policy-computed limits. It always forces
// speed-limit-up-enabled=true and enforces speed-limit-up in [10, 1000000].
func (c *RPC) SetSessionPolicy(ctx context.Context, w PolicySessionWrite) error {
	args := map[string]any{
		"speed-limit-up":         w.SpeedLimitUp,
		"speed-limit-up-enabled": true,
	}
	if w.PeerLimitGlobal != nil {
		args["peer-limit-global"] = *w.PeerLimitGlobal
	}
	return c.Call(ctx, "session-set", args, nil)
}

// RestoreSessionOriginal writes the exact managed fields saved in snap back to
// Transmission, allowing 0, < 10, and speed-limit-up-enabled=false.
func (c *RPC) RestoreSessionOriginal(ctx context.Context, snap OriginalSessionSnapshot) error {
	if err := snap.Validate(); err != nil {
		return fmt.Errorf("invalid restore snapshot: %w", err)
	}
	payload := sessionRestoreArgs{
		SpeedLimitUp:        snap.SpeedLimitUp,
		SpeedLimitUpEnabled: snap.SpeedLimitUpEnabled,
		PeerLimitGlobal:     snap.PeerLimitGlobal,
	}
	return c.Call(ctx, "session-set", payload, nil)
}

// CountUnrestrictedTorrents returns the number of torrents whose
// honorsSessionLimits flag is false.
func (c *RPC) CountUnrestrictedTorrents(ctx context.Context) (int, error) {
	var out struct {
		Torrents []struct {
			ID                  int   `json:"id"`
			HonorsSessionLimits *bool `json:"honorsSessionLimits"`
		} `json:"torrents"`
	}
	if err := c.Call(ctx, "torrent-get", map[string]any{"fields": []string{"id", "honorsSessionLimits"}}, &out); err != nil {
		return 0, err
	}
	count := 0
	for _, t := range out.Torrents {
		if t.HonorsSessionLimits != nil && !*t.HonorsSessionLimits {
			count++
		}
	}
	return count, nil
}
