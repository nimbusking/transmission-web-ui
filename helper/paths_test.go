package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRootsResolve(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{root, outside} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	roots, err := newRoots([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	ok := []string{root, filepath.Join(root, "a"), filepath.Join(root, "a/b/../c"), filepath.Join(root, "new/deep")}
	for _, p := range ok {
		if _, err := roots.Resolve(p); err != nil {
			t.Errorf("Resolve(%q) unexpected error: %v", p, err)
		}
	}
	bad := []string{
		"relative/path",
		outside,
		root + "-sibling/x",
		filepath.Join(root, "../outside"),
		filepath.Join(root, "escape"),
		filepath.Join(root, "escape/new"),
	}
	for _, p := range bad {
		_, err := roots.Resolve(p)
		if !errors.Is(err, errOutsideRoots) {
			t.Errorf("Resolve(%q) got err=%v, want errOutsideRoots", p, err)
		}
	}
}

func TestRootsStartupAllowsMissingAndDetectsMount(t *testing.T) {
	base := t.TempDir()
	missing := filepath.Join(base, "usb-not-mounted")

	roots, err := newRoots([]string{missing})
	if err != nil {
		t.Fatalf("newRoots must allow missing root at startup: %v", err)
	}
	sts := roots.Statuses()
	if len(sts) != 1 || sts[0].Status != rootStatusMissing {
		t.Fatalf("expected missing status, got %+v", sts)
	}
	if _, err := roots.Resolve(filepath.Join(missing, "movies")); !errors.Is(err, errRootUnavailable) {
		t.Fatalf("expected errRootUnavailable for missing root, got %v", err)
	}

	// Simulate mounting the USB drive.
	if err := os.Mkdir(missing, 0o755); err != nil {
		t.Fatal(err)
	}
	sts = roots.Statuses()
	if len(sts) != 1 || sts[0].Status != rootStatusOK {
		t.Fatalf("expected ok status after mount, got %+v", sts)
	}
	if _, err := roots.Resolve(filepath.Join(missing, "movies")); err != nil {
		t.Fatalf("expected Resolve to succeed after mount, got %v", err)
	}
}

func TestRootsDeniedPermission(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root; chmod 0000 does not deny access")
	}
	base := t.TempDir()
	denied := filepath.Join(base, "unshared")
	if err := os.Mkdir(denied, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(denied, 0o755) })

	roots, err := newRoots([]string{denied})
	if err != nil {
		t.Fatalf("newRoots must allow denied root at startup: %v", err)
	}
	sts := roots.Statuses()
	if len(sts) != 1 || sts[0].Status != rootStatusDenied {
		t.Fatalf("expected denied status, got %+v", sts)
	}
	if _, err := roots.Resolve(filepath.Join(denied, "sub")); !errors.Is(err, errRootUnavailable) {
		t.Fatalf("expected errRootUnavailable for denied root, got %v", err)
	}

	// Also verify read-only (0555) directory is reported as denied (no write permission).
	ro := filepath.Join(base, "readonly")
	if err := os.Mkdir(ro, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(ro, 0o755) })
	roRoots, err := newRoots([]string{ro})
	if err != nil {
		t.Fatal(err)
	}
	if got := roRoots.Statuses()[0].Status; got != rootStatusDenied {
		t.Fatalf("expected denied for read-only root, got %s", got)
	}
}

func TestSafeRel(t *testing.T) {
	for _, n := range []string{"a.mkv", "dir/a.mkv", "dir/sub/a"} {
		if _, err := safeRel(n); err != nil {
			t.Errorf("safeRel(%q): %v", n, err)
		}
	}
	for _, n := range []string{"", ".", "..", "../x", "/abs", "dir/../../x"} {
		if _, err := safeRel(n); err == nil {
			t.Errorf("safeRel(%q) should fail", n)
		}
	}
}

func TestConfigLoopbackOnlyAndDataDirDefault(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")

	// Reject non-loopback addresses.
	for _, addr := range []string{"0.0.0.0:9095", ":9095", "192.168.1.50:9095", "[::]:9095"} {
		raw := `{"listen":"` + addr + `","rpc_url":"http://127.0.0.1:9093/transmission/rpc","roots":["/tmp"]}`
		if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(cfgPath); err == nil {
			t.Errorf("listen=%q should be rejected", addr)
		}
	}

	// Accept loopback addresses and default data_dir to config file directory.
	for _, addr := range []string{"127.0.0.1:9095", "localhost:9095", "[::1]:9095"} {
		raw := `{"listen":"` + addr + `","rpc_url":"http://127.0.0.1:9093/transmission/rpc","roots":["/tmp"]}`
		if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, err := loadConfig(cfgPath)
		if err != nil {
			t.Errorf("listen=%q should be accepted: %v", addr, err)
			continue
		}
		if cfg.DataDir != dir {
			t.Errorf("DataDir=%q, want %q", cfg.DataDir, dir)
		}
	}
}
