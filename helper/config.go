package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	serviceName = "twui-helper"
	version     = "1.0.0"
	apiVersion  = 1
	apiPrefix   = "/transmission/helper/v1"

	maxLimitMBps = 10000
)

// Config holds the static installation configuration loaded from config.json.
type Config struct {
	Listen  string   `json:"listen"`
	RPCURL  string   `json:"rpc_url"`
	RPCUser string   `json:"rpc_user"`
	RPCPass string   `json:"rpc_pass"`
	Roots   []string `json:"roots"`
	DataDir string   `json:"data_dir,omitempty"`
}

func loadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Config{
		Listen: "127.0.0.1:9095",
		RPCURL: "http://127.0.0.1:9093/transmission/rpc",
	}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := validateListenLoopback(c.Listen); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if strings.TrimSpace(c.RPCURL) == "" {
		return nil, errors.New("config: rpc_url must not be empty")
	}
	if len(c.Roots) == 0 {
		return nil, errors.New("config: roots must list at least one directory")
	}
	if c.DataDir == "" {
		c.DataDir = filepath.Dir(path)
	}
	return c, nil
}

// validateListenLoopback ensures the helper only binds to a loopback address.
func validateListenLoopback(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid listen address %q: %w", addr, err)
	}
	if port == "" {
		return fmt.Errorf("listen address %q must specify a port", addr)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("listen address %q must be a loopback address", addr)
	}
	return nil
}

// Settings holds runtime-mutable settings persisted in settings.json,
// separate from the static installation config.json.
type Settings struct {
	Enabled             bool `json:"enabled"`
	LimitMBps           int  `json:"limit_mbps"`
	DeleteSourceDefault bool `json:"delete_source_default"`
}

// SettingsPatch represents a partial or full update to Settings.
type SettingsPatch struct {
	Enabled             *bool `json:"enabled,omitempty"`
	LimitMBps           *int  `json:"limit_mbps,omitempty"`
	DeleteSourceDefault *bool `json:"delete_source_default,omitempty"`
}

func defaultSettings() Settings {
	return Settings{
		Enabled:             true,
		LimitMBps:           0,
		DeleteSourceDefault: true,
	}
}

// SettingsStore manages thread-safe access and atomic persistence of settings.json.
type SettingsStore struct {
	path string
	mu   sync.RWMutex
	cur  Settings
}

func newSettingsStore(path string) (*SettingsStore, error) {
	s := &SettingsStore{
		path: path,
		cur:  defaultSettings(),
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, fmt.Errorf("read settings %s: %w", path, err)
	}
	loaded := defaultSettings()
	if err := json.Unmarshal(raw, &loaded); err != nil {
		return nil, fmt.Errorf("parse settings %s: %w", path, err)
	}
	if err := validateSettings(loaded); err != nil {
		return nil, fmt.Errorf("invalid settings %s: %w", path, err)
	}
	s.cur = loaded
	return s, nil
}

func validateSettings(st Settings) error {
	if st.LimitMBps < 0 || st.LimitMBps > maxLimitMBps {
		return fmt.Errorf("limit_mbps must be between 0 and %d", maxLimitMBps)
	}
	return nil
}

// Get returns a snapshot of the current runtime settings.
func (s *SettingsStore) Get() Settings {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur
}

// Update applies a partial or full patch, validates it, and atomically writes settings.json.
func (s *SettingsStore) Update(patch SettingsPatch) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.cur
	if patch.Enabled != nil {
		next.Enabled = *patch.Enabled
	}
	if patch.LimitMBps != nil {
		next.LimitMBps = *patch.LimitMBps
	}
	if patch.DeleteSourceDefault != nil {
		next.DeleteSourceDefault = *patch.DeleteSourceDefault
	}
	if err := validateSettings(next); err != nil {
		return Settings{}, err
	}
	if err := writeJSONAtomic(s.path, next, 0o600); err != nil {
		return Settings{}, err
	}
	s.cur = next
	return next, nil
}

// writeJSONAtomic writes v as indented JSON via temp file + fsync + rename.
func writeJSONAtomic(path string, v any, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
