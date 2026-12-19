package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
)

const (
	defaultLogMaxBytes     int64 = 10 << 20 // 10 MiB (10485760)
	defaultLogMaxBackups         = 3
	defaultAuditMaxBytes   int64 = 5 << 20 // 5 MiB (5242880)
	defaultAuditMaxBackups       = 5
)

// rotatingFile is a concurrency-safe io.WriteCloser that rotates up to
// maxBackups backup files (<path>.1 newest .. <path>.<maxBackups> oldest)
// whenever the active file would exceed maxBytes.
//
// Size strategy: external processes (such as the SPK start-stop-status script's
// log_msg helper) may append to the same log file via O_APPEND. Because of this,
// Write calls f.Stat() on the open file descriptor before each rotation check to
// read the true on-disk size, falling back to the internally tracked byte count
// if Stat fails. Using fstat on an already-open descriptor avoids path lookups
// and has negligible cost relative to the log write itself. Actual bytes written
// are also added to the internal counter after every Write.
type rotatingFile struct {
	mu           sync.Mutex
	path         string
	maxBytes     int64
	maxBackups   int
	perm         os.FileMode
	file         *os.File
	size         int64
	stderr       io.Writer // defaults to os.Stderr when nil
	warnedRotate bool
	closed       bool
}

func newRotatingFile(path string, maxBytes int64) (*rotatingFile, error) {
	return newRotatingFileWithOptions(path, maxBytes, 1, 0o644)
}

func newRotatingFileWithOptions(path string, maxBytes int64, maxBackups int, perm os.FileMode) (*rotatingFile, error) {
	if path == "" {
		return nil, errors.New("log file path must not be empty")
	}
	if maxBytes <= 0 {
		return nil, fmt.Errorf("log max bytes must be positive, got %d", maxBytes)
	}
	if maxBackups < 1 {
		return nil, fmt.Errorf("log max backups must be >= 1, got %d", maxBackups)
	}
	if perm == 0 {
		perm = 0o644
	}
	rf := &rotatingFile{
		path:       path,
		maxBytes:   maxBytes,
		maxBackups: maxBackups,
		perm:       perm,
		stderr:     os.Stderr,
	}
	if err := rf.openLocked(); err != nil {
		return nil, err
	}
	if rf.size >= rf.maxBytes {
		if err := rf.rotateLocked(); err != nil {
			return nil, err
		}
	}
	return rf, nil
}

func (rf *rotatingFile) openLocked() error {
	f, err := os.OpenFile(rf.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, rf.perm)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	rf.file = f
	rf.size = info.Size()
	return nil
}

func (rf *rotatingFile) warnRotateOnce(format string, args ...any) {
	if rf.warnedRotate {
		return
	}
	rf.warnedRotate = true
	w := rf.stderr
	if w == nil {
		w = os.Stderr
	}
	_, _ = fmt.Fprintf(w, "twui-helper: log rotation warning: "+format+"\n", args...)
}

// rotateLocked closes the current file, shifts existing backups (.1 -> .2 -> ...
// up to maxBackups, dropping the oldest beyond maxBackups), renames path to
// path+".1", and reopens path. On failure it never panics and tries to keep a
// valid handle open on the original path so subsequent writes do not lose data;
// it returns an error only when no writable file handle can be opened.
func (rf *rotatingFile) rotateLocked() error {
	if rf.file != nil {
		_ = rf.file.Close()
		rf.file = nil
	}
	for i := rf.maxBackups - 1; i >= 1; i-- {
		src := fmt.Sprintf("%s.%d", rf.path, i)
		dst := fmt.Sprintf("%s.%d", rf.path, i+1)
		if err := os.Rename(src, dst); err != nil && !errors.Is(err, os.ErrNotExist) {
			rf.warnRotateOnce("rename %s -> %s: %v", src, dst, err)
			if openErr := rf.openLocked(); openErr != nil {
				return fmt.Errorf("rotate shift failed (%v); reopen %s failed: %w", err, rf.path, openErr)
			}
			return nil
		}
	}
	backup := rf.path + ".1"
	if err := os.Rename(rf.path, backup); err != nil {
		rf.warnRotateOnce("rename %s -> %s: %v", rf.path, backup, err)
		if openErr := rf.openLocked(); openErr != nil {
			return fmt.Errorf("rotate rename failed (%v); reopen %s failed: %w", err, rf.path, openErr)
		}
		return nil
	}
	if err := rf.openLocked(); err != nil {
		rf.warnRotateOnce("reopen %s after rename: %v", rf.path, err)
		if retryErr := rf.openLocked(); retryErr != nil {
			return fmt.Errorf("reopen %s after rotate failed: %w", rf.path, retryErr)
		}
	}
	rf.warnedRotate = false
	return nil
}

func (rf *rotatingFile) Write(p []byte) (int, error) {
	rf.mu.Lock()
	defer rf.mu.Unlock()

	if rf.closed {
		return 0, os.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}
	if rf.file == nil {
		if err := rf.openLocked(); err != nil {
			return 0, err
		}
	}

	if info, err := rf.file.Stat(); err == nil {
		rf.size = info.Size()
	}

	if rf.size > 0 && rf.size+int64(len(p)) > rf.maxBytes {
		if err := rf.rotateLocked(); err != nil {
			return 0, err
		}
	}

	n, err := rf.file.Write(p)
	rf.size += int64(n)
	return n, err
}

func (rf *rotatingFile) Close() error {
	rf.mu.Lock()
	defer rf.mu.Unlock()

	if rf.closed {
		return nil
	}
	rf.closed = true
	if rf.file == nil {
		return nil
	}
	err := rf.file.Close()
	rf.file = nil
	return err
}
