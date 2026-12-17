package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRotatingFileInvalidArgsAndClose(t *testing.T) {
	if _, err := newRotatingFile("", 100); err == nil {
		t.Fatal("expected error for empty path")
	}
	p := filepath.Join(t.TempDir(), "test.log")
	for _, bad := range []int64{0, -1, -100} {
		if _, err := newRotatingFile(p, bad); err == nil {
			t.Fatalf("expected error for maxBytes=%d", bad)
		}
	}

	rf, err := newRotatingFile(p, 100)
	if err != nil {
		t.Fatalf("newRotatingFile: %v", err)
	}
	if n, err := rf.Write(nil); err != nil || n != 0 {
		t.Fatalf("empty Write = (%d, %v), want (0, nil)", n, err)
	}
	if err := rf.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := rf.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := rf.Write([]byte("after close\n")); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("Write after Close = %v, want os.ErrClosed", err)
	}
}

func TestRotatingFileBelowThresholdNoRotate(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "app.log")

	rf, err := newRotatingFile(p, 20)
	if err != nil {
		t.Fatalf("newRotatingFile: %v", err)
	}
	defer rf.Close()

	if _, err := rf.Write([]byte("1234567890")); err != nil {
		t.Fatalf("write 1: %v", err)
	}
	// Exact boundary (10 + 10 == 20) should not rotate yet.
	if _, err := rf.Write([]byte("abcdefghij")); err != nil {
		t.Fatalf("write 2: %v", err)
	}

	if _, err := os.Stat(p + ".1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected backup file %s.1: err=%v", p, err)
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	if string(got) != "1234567890abcdefghij" {
		t.Fatalf("log content = %q, want %q", got, "1234567890abcdefghij")
	}
}

func TestRotatingFileCrossThreshold(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "app.log")

	rf, err := newRotatingFile(p, 20)
	if err != nil {
		t.Fatalf("newRotatingFile: %v", err)
	}
	defer rf.Close()

	if _, err := rf.Write([]byte("first-line\n")); err != nil { // 11 bytes
		t.Fatalf("write 1: %v", err)
	}
	if _, err := rf.Write([]byte("second-line\n")); err != nil { // 11 + 12 > 20 -> rotate
		t.Fatalf("write 2: %v", err)
	}

	backup, err := os.ReadFile(p + ".1")
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(backup) != "first-line\n" {
		t.Fatalf("backup = %q, want %q", backup, "first-line\n")
	}

	current, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read current: %v", err)
	}
	if string(current) != "second-line\n" {
		t.Fatalf("current = %q, want %q", current, "second-line\n")
	}
}

func TestRotatingFileDoubleRotationKeepsSingleBackup(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "app.log")

	rf, err := newRotatingFile(p, 15)
	if err != nil {
		t.Fatalf("newRotatingFile: %v", err)
	}
	defer rf.Close()

	for _, line := range []string{"round-one\n", "round-two\n", "round-three\n"} {
		if _, err := rf.Write([]byte(line)); err != nil {
			t.Fatalf("write %q: %v", line, err)
		}
	}

	backup, err := os.ReadFile(p + ".1")
	if err != nil {
		t.Fatalf("read .1: %v", err)
	}
	if string(backup) != "round-two\n" {
		t.Fatalf(".1 = %q, want %q", backup, "round-two\n")
	}

	current, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read current: %v", err)
	}
	if string(current) != "round-three\n" {
		t.Fatalf("current = %q, want %q", current, "round-three\n")
	}

	if _, err := os.Stat(p + ".2"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected .2 backup: err=%v", err)
	}
}

func TestRotatingFileRotateOnOpenWhenAtOrOverLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		init string
		max  int64
	}{
		{name: "equal", init: "1234567890", max: 10},
		{name: "over", init: "1234567890abcdef", max: 10},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			p := filepath.Join(dir, "app.log")
			if err := os.WriteFile(p, []byte(tc.init), 0o644); err != nil {
				t.Fatalf("seed file: %v", err)
			}

			rf, err := newRotatingFile(p, tc.max)
			if err != nil {
				t.Fatalf("newRotatingFile: %v", err)
			}
			defer rf.Close()

			backup, err := os.ReadFile(p + ".1")
			if err != nil {
				t.Fatalf("read .1: %v", err)
			}
			if string(backup) != tc.init {
				t.Fatalf(".1 = %q, want %q", backup, tc.init)
			}

			current, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("read current: %v", err)
			}
			if len(current) != 0 {
				t.Fatalf("expected fresh empty file after open rotation, got %q", current)
			}

			if _, err := rf.Write([]byte("new\n")); err != nil {
				t.Fatalf("write after open rotation: %v", err)
			}
			current, err = os.ReadFile(p)
			if err != nil {
				t.Fatalf("read current after write: %v", err)
			}
			if string(current) != "new\n" {
				t.Fatalf("current = %q, want %q", current, "new\n")
			}
		})
	}
}

func TestRotatingFileSingleOversizedWrite(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "app.log")

	rf, err := newRotatingFile(p, 10)
	if err != nil {
		t.Fatalf("newRotatingFile: %v", err)
	}
	defer rf.Close()

	// Oversized write into an empty file must succeed without truncation or rotating empty file.
	big1 := strings.Repeat("A", 25) + "\n"
	n, err := rf.Write([]byte(big1))
	if err != nil || n != len(big1) {
		t.Fatalf("oversized write 1 = (%d, %v), want (%d, nil)", n, err, len(big1))
	}
	if _, err := os.Stat(p + ".1"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("should not rotate empty file before oversized write, err=%v", err)
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read current: %v", err)
	}
	if string(got) != big1 {
		t.Fatalf("current = %q, want %q", got, big1)
	}

	// Next write rotates the oversized file to .1 and writes the new (also oversized) entry cleanly.
	big2 := strings.Repeat("B", 18) + "\n"
	n, err = rf.Write([]byte(big2))
	if err != nil || n != len(big2) {
		t.Fatalf("oversized write 2 = (%d, %v), want (%d, nil)", n, err, len(big2))
	}
	backup, err := os.ReadFile(p + ".1")
	if err != nil {
		t.Fatalf("read .1: %v", err)
	}
	if string(backup) != big1 {
		t.Fatalf(".1 = %q, want %q", backup, big1)
	}
	got, err = os.ReadFile(p)
	if err != nil {
		t.Fatalf("read current: %v", err)
	}
	if string(got) != big2 {
		t.Fatalf("current = %q, want %q", got, big2)
	}
}

func TestRotatingFileExternalAppendTriggersRotation(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "app.log")

	rf, err := newRotatingFile(p, 30)
	if err != nil {
		t.Fatalf("newRotatingFile: %v", err)
	}
	defer rf.Close()

	if _, err := rf.Write([]byte("helper-1\n")); err != nil { // 9 bytes
		t.Fatalf("write 1: %v", err)
	}

	// Simulate shell log_msg appending via a separate O_APPEND handle.
	ext, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open external append handle: %v", err)
	}
	extLine := "external-shell-append-25b\n" // 26 bytes -> total 35 > 30
	if _, err := ext.WriteString(extLine); err != nil {
		_ = ext.Close()
		t.Fatalf("external write: %v", err)
	}
	if err := ext.Close(); err != nil {
		t.Fatalf("external close: %v", err)
	}

	// Next write through rf must observe external bytes via f.Stat() and rotate first.
	if _, err := rf.Write([]byte("helper-2\n")); err != nil {
		t.Fatalf("write 2: %v", err)
	}

	backup, err := os.ReadFile(p + ".1")
	if err != nil {
		t.Fatalf("read .1: %v", err)
	}
	wantBackup := "helper-1\n" + extLine
	if string(backup) != wantBackup {
		t.Fatalf(".1 = %q, want %q", backup, wantBackup)
	}

	current, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read current: %v", err)
	}
	if string(current) != "helper-2\n" {
		t.Fatalf("current = %q, want %q", current, "helper-2\n")
	}
}

func TestRotatingFileRenameFailureContinuesWithoutDataLoss(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "app.log")

	// Pre-create <path>.1 as a non-empty directory so os.Rename(p, p+".1") fails.
	blockerDir := p + ".1"
	if err := os.Mkdir(blockerDir, 0o755); err != nil {
		t.Fatalf("mkdir blocker: %v", err)
	}
	if err := os.WriteFile(filepath.Join(blockerDir, "keep"), []byte("x"), 0o644); err != nil {
		t.Fatalf("seed blocker: %v", err)
	}

	rf, err := newRotatingFile(p, 15)
	if err != nil {
		t.Fatalf("newRotatingFile: %v", err)
	}
	defer rf.Close()

	var errBuf bytes.Buffer
	rf.stderr = &errBuf

	lines := []string{
		"line-00001\n", // 11 bytes (below threshold)
		"line-00002\n", // triggers rename failure #1
		"line-00003\n", // triggers rename failure #2 (should NOT spam stderr again)
	}
	for _, line := range lines {
		n, err := rf.Write([]byte(line))
		if err != nil || n != len(line) {
			t.Fatalf("Write(%q) = (%d, %v), want (%d, nil)", line, n, err, len(line))
		}
	}

	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read original log: %v", err)
	}
	want := strings.Join(lines, "")
	if string(got) != want {
		t.Fatalf("original log = %q, want %q", got, want)
	}

	warnLines := strings.Split(strings.TrimSpace(errBuf.String()), "\n")
	if len(warnLines) != 1 || warnLines[0] == "" {
		t.Fatalf("expected exactly 1 warning line on stderr, got %d: %q", len(warnLines), errBuf.String())
	}

	// Once the obstruction is removed, the next Write should rotate successfully.
	if err := os.RemoveAll(blockerDir); err != nil {
		t.Fatalf("remove blocker: %v", err)
	}
	if _, err := rf.Write([]byte("after-fix\n")); err != nil {
		t.Fatalf("write after fix: %v", err)
	}
	backup, err := os.ReadFile(p + ".1")
	if err != nil {
		t.Fatalf("read .1 after recovery: %v", err)
	}
	if string(backup) != want {
		t.Fatalf(".1 after recovery = %q, want %q", backup, want)
	}
	current, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read current after recovery: %v", err)
	}
	if string(current) != "after-fix\n" {
		t.Fatalf("current after recovery = %q, want %q", current, "after-fix\n")
	}
}

func TestRotatingFileConcurrentWrites(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "concurrent.log")

	const (
		workers      = 8
		linesPerWork = 50
		totalLines   = workers * linesPerWork
	)

	// Each line is 32 bytes ("worker=00 seq=0000 payload=xxxx\n").
	// Total bytes = 400 * 32 = 12800. Choosing maxBytes = 8000 ensures
	// rotation happens exactly once, so path + path.1 contain every line.
	sample := fmt.Sprintf("worker=%02d seq=%04d payload=xxxx\n", 0, 0)
	if len(sample) != 32 {
		t.Fatalf("unexpected sample length %d", len(sample))
	}
	rf, err := newRotatingFile(p, 8000)
	if err != nil {
		t.Fatalf("newRotatingFile: %v", err)
	}
	defer rf.Close()

	var wg sync.WaitGroup
	errCh := make(chan error, workers)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := 0; i < linesPerWork; i++ {
				line := fmt.Sprintf("worker=%02d seq=%04d payload=xxxx\n", workerID, i)
				n, err := rf.Write([]byte(line))
				if err != nil {
					errCh <- err
					return
				}
				if n != len(line) {
					errCh <- fmt.Errorf("short write: %d != %d", n, len(line))
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent write error: %v", err)
	}

	backupRaw, err := os.ReadFile(p + ".1")
	if err != nil {
		t.Fatalf("expected backup .1 to exist after concurrent writes: %v", err)
	}
	currentRaw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read current log: %v", err)
	}
	if len(backupRaw) == 0 || len(currentRaw) == 0 {
		t.Fatalf("expected both .1 (%d B) and current (%d B) to be non-empty", len(backupRaw), len(currentRaw))
	}

	seen := make(map[string]int, totalLines)
	checkFile := func(name string, raw []byte) int {
		if raw[len(raw)-1] != '\n' {
			t.Fatalf("%s does not end with newline (possible truncation)", name)
		}
		lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		for _, line := range lines {
			if len(line) != len(sample)-1 {
				t.Fatalf("%s has malformed/interleaved line %q (len=%d)", name, line, len(line))
			}
			var wID, seq int
			if _, err := fmt.Sscanf(line, "worker=%02d seq=%04d payload=xxxx", &wID, &seq); err != nil {
				t.Fatalf("%s has corrupted line %q: %v", name, line, err)
			}
			seen[line]++
		}
		return len(lines)
	}

	n1 := checkFile(p+".1", backupRaw)
	n2 := checkFile(p, currentRaw)
	if n1+n2 != totalLines {
		t.Fatalf("total lines across .1 (%d) + current (%d) = %d, want %d", n1, n2, n1+n2, totalLines)
	}
	if len(seen) != totalLines {
		t.Fatalf("unique lines = %d, want %d", len(seen), totalLines)
	}
}
