package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"time"
)

const (
	copyBufferSize = 4 << 20  // 4 MiB
	flushEvery     = 32 << 20 // 32 MiB
	readbackMethod = "sha256"
)

// Injectable hooks for deterministic unit tests (mtime failure, fadvise call count,
// incremental flush behavior and error injection).
var (
	chtimesFunc            = os.Chtimes
	dropPageCacheFunc      = dropPageCache
	dropPageCacheRangeFunc = dropPageCacheRange
	flushDataFunc          = flushFileData
	syncFileFunc           = func(f *os.File) error { return f.Sync() }
	copyFlushEvery         = int64(flushEvery)
)

// Copier copies a file while hashing, incrementally flushing dirty data every
// flushEvery bytes, and advising the kernel to drop flushed ranges from cache.
type Copier struct {
	flushEvery         int64
	flushData          func(*os.File) error
	syncFile           func(*os.File) error
	dropPageCache      func(*os.File)
	dropPageCacheRange func(*os.File, int64, int64)
	chtimes            func(string, time.Time, time.Time) error
}

func defaultCopier() Copier {
	return Copier{
		flushEvery:         copyFlushEvery,
		flushData:          flushDataFunc,
		syncFile:           syncFileFunc,
		dropPageCache:      dropPageCacheFunc,
		dropPageCacheRange: dropPageCacheRangeFunc,
		chtimes:            chtimesFunc,
	}
}

// rateLimiter paces copy throughput according to a live limit (MiB/s).
// Changing the limit takes effect immediately on the next chunk.
type rateLimiter struct {
	getLimit    func() int
	nextAllowed time.Time
}

func newRateLimiter(getLimit func() int) *rateLimiter {
	return &rateLimiter{getLimit: getLimit}
}

// chunkSize returns an appropriate read slice size from buf so low limits
// respond smoothly to cancellation and live limit changes.
func (rl *rateLimiter) chunkSize(bufLen int) int {
	if rl == nil || rl.getLimit == nil {
		return bufLen
	}
	mbps := rl.getLimit()
	if mbps <= 0 || mbps >= 16 {
		return bufLen
	}
	// Aim for ~125-250ms per chunk at low limits (min 64 KiB, max bufLen).
	sz := (mbps << 20) / 4
	if sz < 64<<10 {
		sz = 64 << 10
	}
	if sz > bufLen {
		sz = bufLen
	}
	return sz
}

func (rl *rateLimiter) wait(ctx context.Context, n int, since time.Time) error {
	if rl == nil || rl.getLimit == nil || n <= 0 {
		return nil
	}
	mbps := rl.getLimit()
	if mbps <= 0 {
		rl.nextAllowed = time.Time{}
		return nil
	}
	dur := time.Duration(float64(n) / float64(int64(mbps)<<20) * float64(time.Second))
	now := time.Now()
	if since.IsZero() {
		since = now
	}
	base := rl.nextAllowed
	if base.IsZero() || base.Before(since) {
		base = since
	}
	target := base.Add(dur)
	if !target.After(now) {
		// I/O and any incremental flush already consumed this chunk's pacing budget;
		// do not sleep again, and clamp nextAllowed to now to avoid a subsequent burst.
		rl.nextAllowed = now
		return nil
	}
	rl.nextAllowed = target
	sleep := target.Sub(now)
	timer := time.NewTimer(sleep)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// copyAndHash copies src to a new file dst (using O_EXCL), computes its SHA-256,
// incrementally flushes data every flushEvery bytes, runs a final full Sync,
// attempts to drop page cache via posix_fadvise(DONTNEED), and best-effort
// preserves mtime. It intentionally avoids chmod on dst so target files inherit
// directory ACLs (e.g. Synology ACL) or default creation permissions.
// The second return value is a non-fatal mtime error.
func copyAndHash(ctx context.Context, src, dst string, buf []byte, rl *rateLimiter, progress func(int)) (string, error, error) {
	return defaultCopier().copyAndHash(ctx, src, dst, buf, rl, progress)
}

func (c Copier) copyAndHash(ctx context.Context, src, dst string, buf []byte, rl *rateLimiter, progress func(int)) (string, error, error) {
	threshold := c.flushEvery
	if threshold == 0 {
		threshold = flushEvery
	}
	flushData := c.flushData
	if flushData == nil {
		flushData = flushDataFunc
	}
	syncFile := c.syncFile
	if syncFile == nil {
		syncFile = syncFileFunc
	}
	dropCache := c.dropPageCache
	if dropCache == nil {
		dropCache = dropPageCacheFunc
	}
	dropRange := c.dropPageCacheRange
	if dropRange == nil {
		dropRange = dropPageCacheRangeFunc
	}
	chtimes := c.chtimes
	if chtimes == nil {
		chtimes = chtimesFunc
	}

	in, err := os.Open(src)
	if err != nil {
		return "", nil, err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o775); err != nil {
		return "", nil, err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return "", nil, err
	}
	h := sha256.New()
	var written, flushedOffset, pending int64
	var copyErr error
	for {
		if err := ctx.Err(); err != nil {
			copyErr = err
			break
		}
		chunkStart := time.Now()
		chunk := buf[:rl.chunkSize(len(buf))]
		n, rerr := in.Read(chunk)
		if n > 0 {
			if _, werr := out.Write(chunk[:n]); werr != nil {
				copyErr = werr
				break
			}
			h.Write(chunk[:n])
			if progress != nil {
				progress(n)
			}
			written += int64(n)
			pending += int64(n)
			if threshold > 0 && pending >= threshold {
				if err := ctx.Err(); err != nil {
					copyErr = err
					break
				}
				if ferr := flushData(out); ferr != nil {
					copyErr = ferr
					break
				}
				dropRange(out, flushedOffset, pending)
				flushedOffset = written
				pending = 0
			}
			if werr := rl.wait(ctx, n, chunkStart); werr != nil {
				copyErr = werr
				break
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			copyErr = rerr
			break
		}
	}
	if copyErr == nil {
		copyErr = syncFile(out)
	}
	if copyErr == nil {
		dropCache(out)
	}
	if cerr := out.Close(); copyErr == nil {
		copyErr = cerr
	}
	if copyErr != nil {
		return "", nil, copyErr
	}
	mtimeErr := chtimes(dst, st.ModTime(), st.ModTime())
	return hex.EncodeToString(h.Sum(nil)), mtimeErr, nil
}

func hashFile(ctx context.Context, path string, buf []byte) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, rerr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if rerr == io.EOF {
			return hex.EncodeToString(h.Sum(nil)), nil
		}
		if rerr != nil {
			return "", rerr
		}
	}
}
