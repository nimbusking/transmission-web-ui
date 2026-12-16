//go:build linux

package main

import (
	"os"
	"syscall"
)

// copyFileRange issues one copy_file_range(2) call using the files' offsets.
func copyFileRange(in, out *os.File, n int) (int, error) {
	r, _, errno := syscall.Syscall6(sysCopyFileRange, in.Fd(), 0, out.Fd(), 0, uintptr(n), 0)
	if errno != 0 {
		return 0, errno
	}
	return int(r), nil
}
