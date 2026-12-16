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

// allowedMethods is the only RPC surface the helper may use.
var allowedMethods = map[string]bool{
	"session-get":          true,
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

// Call uses the helper's own credentials.
func (c *RPC) Call(ctx context.Context, method string, args, out any) error {
	return c.call(ctx, c.user, c.pass, method, args, out)
}

// CheckCredentials returns nil when Transmission accepts user/pass.
func (c *RPC) CheckCredentials(ctx context.Context, user, pass string) error {
	return c.call(ctx, user, pass, "session-get", map[string]any{"fields": []string{"version"}}, nil)
}

func validateRPCCall(method string, args any) error {
	if !allowedMethods[method] {
		return fmt.Errorf("rpc method %q is not allowed", method)
	}
	if method == "torrent-set-location" {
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
