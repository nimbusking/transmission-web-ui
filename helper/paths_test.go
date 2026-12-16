package main

import (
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
		if _, err := roots.Resolve(p); err == nil {
			t.Errorf("Resolve(%q) should be rejected", p)
		}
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
