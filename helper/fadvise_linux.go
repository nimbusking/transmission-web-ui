//go:build linux && (amd64 || arm64)

package main

import (
	"os"
	"runtime"
	"syscall"
)

const posixFadvDontNeed = 4

// dropPageCacheRange hints the kernel to evict [offset, offset+length) (or the
// whole file when offset == 0 && length == 0) from page cache. Failures are
// intentionally ignored (e.g. FUSE/ntfs-3g).
func dropPageCacheRange(f *os.File, offset, length int64) {
	if f == nil || offset < 0 || length < 0 {
		return
	}
	_, _, _ = syscall.Syscall6(sysFadvise64, f.Fd(), uintptr(offset), uintptr(length), posixFadvDontNeed, 0, 0)
	runtime.KeepAlive(f)
}

// dropPageCache hints the kernel to evict the file's pages from page cache
// before SHA-256 readback. Failures are intentionally ignored (e.g. FUSE/ntfs-3g).
func dropPageCache(f *os.File) {
	dropPageCacheRange(f, 0, 0)
}
