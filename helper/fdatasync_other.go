//go:build !linux

package main

import "os"

// flushFileData falls back to f.Sync() on platforms without syscall.Fdatasync.
func flushFileData(f *os.File) error {
	if f == nil {
		return nil
	}
	return f.Sync()
}
