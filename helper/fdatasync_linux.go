//go:build linux

package main

import (
	"os"
	"runtime"
	"syscall"
)

// flushFileData flushes written file data to disk via fdatasync(2) without
// forcing non-essential metadata updates.
func flushFileData(f *os.File) error {
	if f == nil {
		return nil
	}
	fd := int(f.Fd())
	defer runtime.KeepAlive(f)
	for {
		err := syscall.Fdatasync(fd)
		if err != syscall.EINTR {
			return err
		}
	}
}
