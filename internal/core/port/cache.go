package port

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type Cache interface {
	Get(ctx context.Context, key string) ([]byte, error)
	MGet(ctx context.Context, keys []string) ([][]byte, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
	// SetNX sets key to value with ttl only if the key does not already exist
	// (atomic set-if-not-exists). Returns true when the key was set (first caller),
	// false when the key already existed (concurrent caller).
	SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error)
	Delete(ctx context.Context, keys ...string) error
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
