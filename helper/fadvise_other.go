//go:build !(linux && (amd64 || arm64))

package main

import "os"

func dropPageCacheRange(*os.File, int64, int64) {}

func dropPageCache(f *os.File) {
	dropPageCacheRange(f, 0, 0)
}
