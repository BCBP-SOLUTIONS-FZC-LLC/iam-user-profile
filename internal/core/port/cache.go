package port

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// CacheObserver is an optional hook the Valkey adapter calls on every Get and
// MGet outcome. Define it in port so the Valkey adapter can accept it without
// importing the metrics adapter (which would violate Clean Architecture layer
// rules). main.go wires the concrete implementation from metrics.CacheObserver.
type CacheObserver interface {
	// CacheHit records one cache read that found a live entry.
	// op is the key-prefix/operation name (e.g. "user", "llmctx", "sig").
	CacheHit(op string)
	// CacheMiss records one cache read that found nothing (miss or tombstone).
	CacheMiss(op string)
}

type Cache interface {
	Get(ctx context.Context, key string) ([]byte, error)
	MGet(ctx context.Context, keys []string) ([][]byte, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	// SetNX sets key to value with ttl only if the key does not already exist
	// (atomic set-if-not-exists). Returns true when the key was set (first caller),
	// false when the key already existed (concurrent caller).
	SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error)
	Delete(ctx context.Context, keys ...string) error
	// Fill stores value under key for a read-through cache miss, only if the
	// key is absent — neither a live entry nor an Invalidate tombstone. A
	// reader that loaded a row just before a write committed therefore cannot
	// put that pre-write snapshot back after the write's invalidation (the
	// tombstone blocks it), e.g. serving a user's PII after a GDPR delete.
	// A blocked fill is not an error.
	Fill(ctx context.Context, key string, value []byte, ttl time.Duration) error
	// Refresh stores value under key, replacing a live entry, unless the key
	// holds an Invalidate tombstone. Use it where a read produced a strictly
	// richer projection than the one cached (GetAvailability's user+availability
	// over BatchGetUsers's user-only entry): Fill could never upgrade that
	// entry, while a plain Set would reopen the stale-fill race Fill closes.
	// A blocked refresh is not an error.
	Refresh(ctx context.Context, key string, value []byte, ttl time.Duration) error
	// Invalidate is the post-commit invalidation of entity cache keys: each
	// key is replaced by a short-lived tombstone (not deleted), which Get and
	// MGet report as a miss and which makes concurrent Fills of stale data
	// no-ops until it expires. Use Delete only for keys that are not
	// read-through entity caches (locks, evicting a corrupt entry).
	Invalidate(ctx context.Context, keys ...string) error
	// RateLimitIncr atomically increments a fixed-window counter. The TTL is set
	// only on the first increment so the window is anchored to the first request.
	// Returns the count after increment and the time at which the window resets.
	// Callers should fail open when this returns an error.
	RateLimitIncr(ctx context.Context, key string, window time.Duration) (count int64, resetAt time.Time, err error)
	// Health returns a non-nil error when the cache is unreachable.
	// Used by the /readyz readiness probe.
	Health(ctx context.Context) error
	UserKey(tenantID, userID uuid.UUID) string
	LLMContextKey(tenantID, userID uuid.UUID) string
	LLMPrefsKey(tenantID, userID uuid.UUID) string
	SignatureKey(tenantID, userID uuid.UUID) string
	NotifPrefsKey(tenantID, userID uuid.UUID) string
	PresignRateLimitKey(tenantID, userID uuid.UUID) string
}
