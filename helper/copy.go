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
	copyBufferSize = 4 << 20 // 4 MiB
	readbackMethod = "sha256"
)

// Injectable hooks for deterministic unit tests (mtime failure, fadvise call count).
var (
	chtimesFunc       = os.Chtimes
	dropPageCacheFunc = dropPageCache
)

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

func (rl *rateLimiter) wait(ctx context.Context, n int) error {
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
	if rl.nextAllowed.IsZero() || now.After(rl.nextAllowed) {
		rl.nextAllowed = now.Add(dur)
	} else {
		rl.nextAllowed = rl.nextAllowed.Add(dur)
	}
	sleep := time.Until(rl.nextAllowed)
	if sleep <= 0 {
		return nil
	}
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
// fsyncs, attempts to drop page cache via posix_fadvise(DONTNEED), and best-effort
// preserves mode and mtime. The second return value is a non-fatal mtime error.
func copyAndHash(ctx context.Context, src, dst string, buf []byte, rl *rateLimiter, progress func(int)) (string, error, error) {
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
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", nil, err
	}
	h := sha256.New()
	var copyErr error
	for {
		if err := ctx.Err(); err != nil {
			copyErr = err
			break
		}
		chunk := buf[:rl.chunkSize(len(buf))]
		n, rerr := in.Read(chunk)
		if n > 0 {
			if _, werr := out.Write(chunk[:n]); werr != nil {
				copyErr = werr
				break
			}
			h.Write(chunk[:n])
			progress(n)
			if werr := rl.wait(ctx, n); werr != nil {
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
		copyErr = out.Sync()
	}
	if copyErr == nil {
		dropPageCacheFunc(out)
	}
	if cerr := out.Close(); copyErr == nil {
		copyErr = cerr
	}
	if copyErr != nil {
		return "", nil, copyErr
	}
	_ = os.Chmod(dst, st.Mode().Perm())
	mtimeErr := chtimesFunc(dst, st.ModTime(), st.ModTime())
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
