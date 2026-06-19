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
	Delete(ctx context.Context, keys ...string) error
	// Health returns a non-nil error when the cache is unreachable.
	// Used by the /readyz readiness probe.
	Health(ctx context.Context) error
	UserKey(tenantID, userID uuid.UUID) string
	LLMContextKey(tenantID, userID uuid.UUID) string
	LLMPrefsKey(tenantID, userID uuid.UUID) string
	SignatureKey(tenantID, userID uuid.UUID) string
	NotifPrefsKey(tenantID, userID uuid.UUID) string
}
