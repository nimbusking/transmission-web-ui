//go:build linux && (amd64 || arm64)

package main

import (
	"os"
	"syscall"
)

const posixFadvDontNeed = 4

// dropPageCache hints the kernel to evict the file's pages from page cache
// before SHA-256 readback. Failures are intentionally ignored (e.g. FUSE/ntfs-3g).
func dropPageCache(f *os.File) {
	if f == nil {
		return
	}
	_, _, _ = syscall.Syscall6(sysFadvise64, f.Fd(), 0, 0, posixFadvDontNeed, 0, 0)
}
