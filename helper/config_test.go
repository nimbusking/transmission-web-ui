package main

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestInitConfigSpecialPasswordAndPerm(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	pkgVar := filepath.Join(dir, "pkgvar")

	// Include quotes, backslashes, dollar signs, backticks, Chinese chars,
	// internal & boundary spaces, and a control char (tab).
	specialPass := "  p@ss\"\\$1`中文 空格\t!  "

	err := initConfigFromEnv(cfgPath, WizardEnv{
		RPCURL:  "", // verify default
		RPCUser: "admin",
		RPCPass: specialPass,
		Roots:   "/volume1/video, /volumeUSB1/usbshare1-2",
		PkgVar:  pkgVar,
	})
	if err != nil {
		t.Fatalf("initConfigFromEnv failed: %v", err)
	}

	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("config permission = %#o, want 0600", perm)
	}

	cfg, err := loadConfig(cfgPath)
	if err != nil {
		t.Fatalf("loadConfig failed: %v", err)
	}
	if cfg.Listen != "127.0.0.1:9095" {
		t.Errorf("Listen = %q, want 127.0.0.1:9095", cfg.Listen)
	}
	if cfg.RPCURL != "http://127.0.0.1:9093/transmission/rpc" {
		t.Errorf("RPCURL = %q, want default URL", cfg.RPCURL)
	}
	if cfg.RPCUser != "admin" {
		t.Errorf("RPCUser = %q, want admin", cfg.RPCUser)
	}
	if cfg.RPCPass != specialPass {
		t.Errorf("RPCPass = %q, want %q", cfg.RPCPass, specialPass)
	}
	wantRoots := []string{"/volume1/video", "/volumeUSB1/usbshare1-2"}
	if !reflect.DeepEqual(cfg.Roots, wantRoots) {
		t.Errorf("Roots = %v, want %v", cfg.Roots, wantRoots)
	}
	if cfg.DataDir != pkgVar {
		t.Errorf("DataDir = %q, want %q", cfg.DataDir, pkgVar)
	}
}

func TestInitConfigDataDirFallback(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "sub", "config.json")

	err := initConfigFromEnv(cfgPath, WizardEnv{
		RPCURL: "http://127.0.0.1:19093/transmission/rpc",
		Roots:  "/volume1/downloads",
		PkgVar: "", // empty -> should fall back to filepath.Dir(cfgPath)
	})
	if err != nil {
		t.Fatalf("initConfigFromEnv failed: %v", err)
	}
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		t.Fatalf("loadConfig failed: %v", err)
	}
	if cfg.DataDir != filepath.Dir(cfgPath) {
		t.Errorf("DataDir = %q, want %q", cfg.DataDir, filepath.Dir(cfgPath))
	}
}

func TestParseWizardRootsSplittingCleaningAndDedup(t *testing.T) {
	raw := " , /volume1/video/ ; /volume2//media/../media \n\r\n /volume1/video , ; /volumeUSB1/My Drive/ \n /volumeUSB1/My Drive "
	got, err := parseWizardRoots(raw)
	if err != nil {
		t.Fatalf("parseWizardRoots failed: %v", err)
	}
	want := []string{"/volume1/video", "/volume2/media", "/volumeUSB1/My Drive"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("parseWizardRoots = %v, want %v", got, want)
	}
}

func TestInitConfigRejectsInvalidRootsWithoutWriting(t *testing.T) {
	cases := []struct {
		name  string
		roots string
	}{
		{"empty", ""},
		{"only_separators", " , ; \n \r "},
		{"relative_single", "volume1/video"},
		{"relative_dot", "./video"},
		{"relative_in_list", "/volume1/video, relative/path"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cfgPath := filepath.Join(dir, "config.json")
			err := initConfigFromEnv(cfgPath, WizardEnv{
				RPCUser: "u",
				RPCPass: "p",
				Roots:   tc.roots,
			})
			if err == nil {
				t.Fatalf("expected error for roots %q, got nil", tc.roots)
			}
			// Error must be in Chinese for DSM UI display.
			if !strings.Contains(err.Error(), "授权根目录") {
				t.Errorf("error %q does not contain expected Chinese message", err.Error())
			}
			if _, statErr := os.Stat(cfgPath); !os.IsNotExist(statErr) {
				t.Errorf("config file should not be created on validation failure, stat err=%v", statErr)
			}
		})
	}
}

func TestInitConfigDoesNotOverwriteExisting(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	original := []byte("{\"listen\":\"127.0.0.1:9095\",\"rpc_url\":\"http://127.0.0.1:9093/transmission/rpc\",\"roots\":[\"/volume1/orig\"]}\n")
	if err := os.WriteFile(cfgPath, original, 0o600); err != nil {
		t.Fatalf("write original: %v", err)
	}

	// Even with different or empty wizard inputs, init must not touch existing config.
	if err := initConfigFromEnv(cfgPath, WizardEnv{
		RPCURL:  "http://127.0.0.1:19999/transmission/rpc",
		RPCUser: "newuser",
		RPCPass: "newpass",
		Roots:   "",
	}); err != nil {
		t.Fatalf("initConfigFromEnv returned error on existing config: %v", err)
	}

	after, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read after: %v", err)
	}
	if !bytes.Equal(after, original) {
		t.Errorf("existing config was modified:\ngot:  %s\nwant: %s", after, original)
	}
}

func TestUpgradeConfigCreatesIfMissing(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	err := upgradeConfigFromEnv(cfgPath, WizardEnv{
		RPCUser: "u1",
		RPCPass: "p1",
		Roots:   "/volume1/a",
		PkgVar:  dir,
	})
	if err != nil {
		t.Fatalf("upgradeConfigFromEnv on missing file failed: %v", err)
	}
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.RPCUser != "u1" || cfg.RPCPass != "p1" || !reflect.DeepEqual(cfg.Roots, []string{"/volume1/a"}) {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestUpgradeConfigBlankPreservesExactBytesAndData(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	settingsPath := filepath.Join(dir, "settings.json")
	jobPath := filepath.Join(dir, "jobs", "job-1.json")

	if err := initConfigFromEnv(cfgPath, WizardEnv{
		RPCURL:  "http://127.0.0.1:9093/transmission/rpc",
		RPCUser: "orig-user",
		RPCPass: "orig-pass",
		Roots:   "/volume1/video",
		PkgVar:  dir,
	}); err != nil {
		t.Fatalf("init: %v", err)
	}
	settingsBytes := []byte("{\"enabled\":false,\"limit_mbps\":50,\"delete_source_default\":false}\n")
	if err := os.WriteFile(settingsPath, settingsBytes, 0o600); err != nil {
		t.Fatalf("write settings: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(jobPath), 0o700); err != nil {
		t.Fatalf("mkdir jobs: %v", err)
	}
	jobBytes := []byte("{\"id\":\"job-1\",\"state\":\"done\"}\n")
	if err := os.WriteFile(jobPath, jobBytes, 0o600); err != nil {
		t.Fatalf("write job: %v", err)
	}

	beforeCfg, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read before: %v", err)
	}

	if err := upgradeConfigFromEnv(cfgPath, WizardEnv{PkgVar: dir}); err != nil {
		t.Fatalf("upgradeConfigFromEnv blank failed: %v", err)
	}

	afterCfg, _ := os.ReadFile(cfgPath)
	afterSettings, _ := os.ReadFile(settingsPath)
	afterJob, _ := os.ReadFile(jobPath)

	if !bytes.Equal(afterCfg, beforeCfg) {
		t.Errorf("config.json bytes changed on blank upgrade")
	}
	if !bytes.Equal(afterSettings, settingsBytes) {
		t.Errorf("settings.json bytes changed on blank upgrade")
	}
	if !bytes.Equal(afterJob, jobBytes) {
		t.Errorf("jobs/job-1.json bytes changed on blank upgrade")
	}
}

func TestUpgradeConfigSelectiveOverrideAndValidation(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	if err := initConfigFromEnv(cfgPath, WizardEnv{
		RPCURL:  "http://127.0.0.1:9093/transmission/rpc",
		RPCUser: "old-user",
		RPCPass: "old-pass",
		Roots:   "/volume1/old1, /volume1/old2",
		PkgVar:  dir,
	}); err != nil {
		t.Fatalf("init: %v", err)
	}

	// Override only password and roots; rpc_url and rpc_user must stay intact.
	newPass := "new\"\\$`中文 密码"
	if err := upgradeConfigFromEnv(cfgPath, WizardEnv{
		RPCPass: newPass,
		Roots:   "/volume2/new1; /volumeUSB1/usbshare1-2/",
		PkgVar:  dir,
	}); err != nil {
		t.Fatalf("upgrade selective failed: %v", err)
	}

	fi, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("config permission after upgrade = %#o, want 0600", perm)
	}

	cfg, err := loadConfig(cfgPath)
	if err != nil {
		t.Fatalf("loadConfig: %v", err)
	}
	if cfg.Listen != "127.0.0.1:9095" {
		t.Errorf("Listen = %q, want 127.0.0.1:9095", cfg.Listen)
	}
	if cfg.RPCURL != "http://127.0.0.1:9093/transmission/rpc" {
		t.Errorf("RPCURL = %q, want preserved", cfg.RPCURL)
	}
	if cfg.RPCUser != "old-user" {
		t.Errorf("RPCUser = %q, want old-user", cfg.RPCUser)
	}
	if cfg.RPCPass != newPass {
		t.Errorf("RPCPass = %q, want %q", cfg.RPCPass, newPass)
	}
	wantRoots := []string{"/volume2/new1", "/volumeUSB1/usbshare1-2"}
	if !reflect.DeepEqual(cfg.Roots, wantRoots) {
		t.Errorf("Roots = %v, want %v", cfg.Roots, wantRoots)
	}

	// Invalid roots during upgrade must fail and not alter the existing file.
	beforeBad, _ := os.ReadFile(cfgPath)
	if err := upgradeConfigFromEnv(cfgPath, WizardEnv{
		RPCUser: "should-not-write",
		Roots:   "relative/bad",
	}); err == nil {
		t.Fatalf("expected error on invalid upgrade roots")
	}
	afterBad, _ := os.ReadFile(cfgPath)
	if !bytes.Equal(afterBad, beforeBad) {
		t.Errorf("config.json was modified despite failed upgrade validation")
	}
}

func TestReadWizardEnv(t *testing.T) {
	t.Setenv("wizard_rpc_url", "http://127.0.0.1:9093/rpc")
	t.Setenv("wizard_rpc_user", "alice")
	t.Setenv("wizard_rpc_pass", "s3cr3t \"\\$`")
	t.Setenv("wizard_roots", "/volume1/a,/volume2/b")
	t.Setenv("SYNOPKG_PKGVAR", "/var/packages/twui-helper/var")

	env := readWizardEnv(os.Getenv)
	if env.RPCURL != "http://127.0.0.1:9093/rpc" ||
		env.RPCUser != "alice" ||
		env.RPCPass != "s3cr3t \"\\$`" ||
		env.Roots != "/volume1/a,/volume2/b" ||
		env.PkgVar != "/var/packages/twui-helper/var" {
		t.Errorf("unexpected WizardEnv: %+v", env)
	}
}
