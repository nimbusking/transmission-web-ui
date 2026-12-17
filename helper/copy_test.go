package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCopyAndHashIncrementalFlush100MiB(t *testing.T) {
	const fileSize = 100 << 20 // 100 MiB

	dir := t.TempDir()
	src := filepath.Join(dir, "src-100m.bin")
	dst := filepath.Join(dir, "dst-100m.bin")

	// Create a 100 MiB sparse source file (reads as zeros, fast and low disk use).
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(fileSize); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	type cacheRange struct {
		offset int64
		length int64
	}
	var (
		flushOffsets []int64
		dropRanges   []cacheRange
		syncSizes    []int64
		fullDrops    int
		totalProg    int64
	)

	copier := Copier{
		flushEvery: flushEvery, // 32 MiB
		flushData: func(out *os.File) error {
			pos, err := out.Seek(0, io.SeekCurrent)
			if err != nil {
				return err
			}
			flushOffsets = append(flushOffsets, pos)
			return nil
		},
		dropPageCacheRange: func(_ *os.File, offset, length int64) {
			dropRanges = append(dropRanges, cacheRange{offset: offset, length: length})
		},
		syncFile: func(out *os.File) error {
			st, err := out.Stat()
			if err != nil {
				return err
			}
			syncSizes = append(syncSizes, st.Size())
			return nil
		},
		dropPageCache: func(*os.File) {
			fullDrops++
		},
	}

	buf := make([]byte, copyBufferSize)
	sum, mtimeErr, err := copier.copyAndHash(context.Background(), src, dst, buf, nil, func(n int) {
		totalProg += int64(n)
	})
	if err != nil {
		t.Fatalf("copyAndHash failed: %v", err)
	}
	if mtimeErr != nil {
		t.Fatalf("unexpected mtime error: %v", mtimeErr)
	}
	if totalProg != fileSize {
		t.Fatalf("progress=%d, want %d", totalProg, fileSize)
	}

	wantFlushes := []int64{32 << 20, 64 << 20, 96 << 20}
	if !reflect.DeepEqual(flushOffsets, wantFlushes) {
		t.Fatalf("incremental flush offsets = %v, want %v", flushOffsets, wantFlushes)
	}
	wantRanges := []cacheRange{
		{offset: 0, length: 32 << 20},
		{offset: 32 << 20, length: 32 << 20},
		{offset: 64 << 20, length: 32 << 20},
	}
	if !reflect.DeepEqual(dropRanges, wantRanges) {
		t.Fatalf("dropPageCacheRange calls = %+v, want %+v", dropRanges, wantRanges)
	}
	wantSyncs := []int64{fileSize}
	if !reflect.DeepEqual(syncSizes, wantSyncs) {
		t.Fatalf("final sync sizes = %v, want %v", syncSizes, wantSyncs)
	}
	if fullDrops != 1 {
		t.Fatalf("final dropPageCache calls = %d, want 1", fullDrops)
	}

	readBack, err := hashFile(context.Background(), dst, buf)
	if err != nil {
		t.Fatalf("hashFile failed: %v", err)
	}
	if readBack != sum {
		t.Fatalf("sha256 mismatch: copy=%s readback=%s", sum, readBack)
	}
}

func TestCopyAndHashRateLimitDoesNotDoubleSleepWithFlush(t *testing.T) {
	const fileSize = 2 << 20 // 2 MiB
	dir := t.TempDir()
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "dst.bin")
	if err := os.WriteFile(src, make([]byte, fileSize), 0o644); err != nil {
		t.Fatal(err)
	}

	// 8 MiB/s with 1 MiB chunks -> 125ms pacing budget per chunk.
	// Simulated incremental flush takes 200ms per 1 MiB (> 125ms budget).
	// Without double-sleeping, 2 chunks take ~400ms; double-sleeping would take >= 650ms.
	var flushes, syncs int
	copier := Copier{
		flushEvery: 1 << 20,
		flushData: func(*os.File) error {
			flushes++
			time.Sleep(200 * time.Millisecond)
			return nil
		},
		dropPageCacheRange: func(*os.File, int64, int64) {},
		syncFile: func(*os.File) error {
			syncs++
			return nil
		},
		dropPageCache: func(*os.File) {},
	}

	rl := newRateLimiter(func() int { return 8 })
	buf := make([]byte, 1<<20)
	start := time.Now()
	if _, _, err := copier.copyAndHash(context.Background(), src, dst, buf, rl, nil); err != nil {
		t.Fatalf("copyAndHash failed: %v", err)
	}
	elapsed := time.Since(start)
	if flushes != 2 || syncs != 1 {
		t.Fatalf("flushes=%d syncs=%d, want 2 and 1", flushes, syncs)
	}
	if elapsed < 380*time.Millisecond || elapsed > 600*time.Millisecond {
		t.Fatalf("elapsed=%v, expected ~400ms without double-sleeping with rate limiter", elapsed)
	}
}

func TestFlushFileDataRealFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "real.bin")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(make([]byte, 8192)); err != nil {
		t.Fatal(err)
	}
	if err := flushFileData(f); err != nil {
		t.Fatalf("flushFileData failed: %v", err)
	}
	dropPageCacheRange(f, 0, 8192)
}

func TestJobIncrementalFlushErrorCleansStaging(t *testing.T) {
	fx := newFixture(t, map[string]string{
		"Movie/a.mkv": strings.Repeat("z", 3<<20),
		"Movie/b.srt": "subtitles",
	})

	origFlushEvery := copyFlushEvery
	origFlushData := flushDataFunc
	copyFlushEvery = 1 << 20 // 1 MiB so 3 MiB file triggers incremental flush
	var calls atomic.Int32
	flushErr := errors.New("simulated fdatasync EIO")
	flushDataFunc = func(*os.File) error {
		calls.Add(1)
		return flushErr
	}
	t.Cleanup(func() {
		copyFlushEvery = origFlushEvery
		flushDataFunc = origFlushData
	})

	j := fx.submitSingle(t, testHash, fx.dst, false, true)
	done := fx.runUntilIdle(t, j.ID)
	if done.Phase != phaseFailed {
		t.Fatalf("phase=%s err=%s, want failed", done.Phase, done.Error)
	}
	if !strings.Contains(done.Error, flushErr.Error()) {
		t.Fatalf("error=%q, want substring %q", done.Error, flushErr.Error())
	}
	if calls.Load() != 1 {
		t.Fatalf("flushDataFunc calls=%d, want 1", calls.Load())
	}

	entries, err := os.ReadDir(fx.dst)
	if err != nil {
		t.Fatalf("ReadDir target: %v", err)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), stagingSuffix) || entry.Name() == "Movie" {
			t.Fatalf("unexpected leftover entry in target dir: %s", entry.Name())
		}
	}
	if !exists(filepath.Join(fx.src, "Movie", "a.mkv")) {
		t.Fatal("source file should remain intact after flush failure")
	}
}

func TestCopyAndHashDoesNotChmodTarget(t *testing.T) {
	dir := t.TempDir()
	ref := filepath.Join(dir, "ref.bin")
	src := filepath.Join(dir, "src.bin")
	dst := filepath.Join(dir, "dst.bin")

	rf, err := os.Create(ref)
	if err != nil {
		t.Fatalf("create reference file: %v", err)
	}
	if err := rf.Close(); err != nil {
		t.Fatalf("close reference file: %v", err)
	}
	refStat, err := os.Stat(ref)
	if err != nil {
		t.Fatalf("stat reference file: %v", err)
	}
	refPerm := refStat.Mode().Perm()
	if refPerm == 0o600 {
		t.Skip("default file creation permission is 0600 (restrictive umask); cannot distinguish from source 0600")
	}

	if err := os.WriteFile(src, []byte("payload-for-acl-check"), 0o600); err != nil {
		t.Fatalf("write source file: %v", err)
	}
	if err := os.Chmod(src, 0o600); err != nil {
		t.Fatalf("chmod source file: %v", err)
	}
	wantMtime := time.Date(2023, 5, 6, 7, 8, 9, 0, time.UTC)
	if err := os.Chtimes(src, wantMtime, wantMtime); err != nil {
		t.Fatalf("chtimes source file: %v", err)
	}
	srcStat, err := os.Stat(src)
	if err != nil {
		t.Fatalf("stat source file: %v", err)
	}
	if srcStat.Mode().Perm() != 0o600 {
		t.Fatalf("source perm = %#o, want 0600", srcStat.Mode().Perm())
	}

	buf := make([]byte, 64<<10)
	if _, mtimeErr, err := copyAndHash(context.Background(), src, dst, buf, nil, nil); err != nil {
		t.Fatalf("copyAndHash failed: %v", err)
	} else if mtimeErr != nil {
		t.Fatalf("unexpected mtime error: %v", mtimeErr)
	}

	dstStat, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("stat dst file: %v", err)
	}
	dstPerm := dstStat.Mode().Perm()
	if dstPerm == 0o600 {
		t.Fatalf("dst perm = %#o, should not copy source 0600 via chmod", dstPerm)
	}
	if dstPerm != refPerm {
		t.Fatalf("dst perm = %#o, want default creation perm %#o", dstPerm, refPerm)
	}
	if !dstStat.ModTime().Equal(wantMtime) {
		t.Fatalf("dst mtime = %v, want %v", dstStat.ModTime(), wantMtime)
	}
}
