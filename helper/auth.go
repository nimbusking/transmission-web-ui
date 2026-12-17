package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"sync"
	"time"
)

const defaultAuthCacheTTL = 60 * time.Second

// Authenticator validates caller Basic credentials against Transmission via
// session-get and caches accepted credentials only as SHA-256 hashes.
type Authenticator struct {
	rpc   *RPC
	ttl   time.Duration
	now   func() time.Time
	mu    sync.Mutex
	cache map[[32]byte]time.Time
}

func newAuthenticator(rpc *RPC) *Authenticator {
	return &Authenticator{
		rpc:   rpc,
		ttl:   defaultAuthCacheTTL,
		now:   time.Now,
		cache: map[[32]byte]time.Time{},
	}
}

// Verify returns nil when credentials are valid, errUnauthorized when rejected,
// or another error when Transmission cannot be reached.
func (a *Authenticator) Verify(ctx context.Context, user, pass string, hasBasic bool) error {
	if !hasBasic {
		return errUnauthorized
	}
	key := sha256.Sum256([]byte(user + "\x00" + pass))
	now := a.now()

	a.mu.Lock()
	expiry, ok := a.cache[key]
	a.mu.Unlock()
	if ok && now.Before(expiry) {
		return nil
	}

	checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	err := a.rpc.CheckCredentials(checkCtx, user, pass)
	cancel()
	if err != nil {
		if errors.Is(err, errUnauthorized) {
			a.mu.Lock()
			delete(a.cache, key)
			a.mu.Unlock()
			return errUnauthorized
		}
		return err
	}

	a.mu.Lock()
	// Bound cache size by pruning expired entries opportunistically.
	if len(a.cache) > 128 {
		for k, exp := range a.cache {
			if !now.Before(exp) {
				delete(a.cache, k)
			}
		}
	}
	a.cache[key] = a.now().Add(a.ttl)
	a.mu.Unlock()
	return nil
}
