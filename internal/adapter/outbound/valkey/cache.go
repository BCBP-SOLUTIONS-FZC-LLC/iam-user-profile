package valkey

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Cache implements port.Cache backed by Valkey (Redis-compatible).
type Cache struct {
	client *redis.Client
}

var _ port.Cache = (*Cache)(nil)

// New creates a Cache from addr. addr may be a plain host:port or a full URL:
//   - "host:6379"               → plain TCP, no auth
//   - "redis://user:pass@host"  → TCP with password
//   - "rediss://user:pass@host" → TLS + password (required in production)
//
// URL parsing is delegated to go-redis; invalid URLs fall back to addr-as-hostport.
func New(addr string) *Cache {
	opts, err := redis.ParseURL(addr)
	if err != nil {
		opts = &redis.Options{Addr: addr}
	}
	// Apply safe connection timeouts when the URL omits them.
	// A stalled or partitioned Valkey node with no timeout would hold a goroutine
	// (and the DB connection it may be guarding) for up to the 30 s app timeout.
	if opts.DialTimeout == 0 {
		opts.DialTimeout = 2 * time.Second
	}
	if opts.ReadTimeout == 0 {
		opts.ReadTimeout = 1 * time.Second
	}
	if opts.WriteTimeout == 0 {
		opts.WriteTimeout = 1 * time.Second
	}
	return &Cache{client: redis.NewClient(opts)}
}

func NewFromClient(client *redis.Client) *Cache {
	return &Cache{client: client}
}

func (c *Cache) Get(ctx context.Context, key string) ([]byte, error) {
	val, err := c.client.Get(ctx, key).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, nil
		}
		return nil, err
	}
	return val, nil
}

func (c *Cache) MGet(ctx context.Context, keys []string) ([][]byte, error) {
	vals, err := c.client.MGet(ctx, keys...).Result()
	if err != nil {
		return nil, err
	}
	out := make([][]byte, len(vals))
	for i, v := range vals {
		if v == nil {
			continue
		}
		if s, ok := v.(string); ok {
			out[i] = []byte(s)
		}
	}
	return out, nil
}

func (c *Cache) Set(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return c.client.Set(ctx, key, value, ttl).Err()
}

func (c *Cache) SetNX(ctx context.Context, key string, value []byte, ttl time.Duration) (bool, error) {
	return c.client.SetNX(ctx, key, value, ttl).Result()
}

func (c *Cache) Delete(ctx context.Context, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	return c.client.Del(ctx, keys...).Err()
}

func (c *Cache) UserKey(tenantID, userID uuid.UUID) string {
	return fmt.Sprintf("up:user:%s:%s", tenantID, userID)
}

func (c *Cache) LLMContextKey(tenantID, userID uuid.UUID) string {
	return fmt.Sprintf("up:llmctx:%s:%s", tenantID, userID)
}

func (c *Cache) LLMPrefsKey(tenantID, userID uuid.UUID) string {
	return fmt.Sprintf("up:llmprefs:%s:%s", tenantID, userID)
}

func (c *Cache) SignatureKey(tenantID, userID uuid.UUID) string {
	return fmt.Sprintf("up:sig:%s:%s", tenantID, userID)
}

func (c *Cache) NotifPrefsKey(tenantID, userID uuid.UUID) string {
	return fmt.Sprintf("up:notif:%s:%s", tenantID, userID)
}

func (c *Cache) Health(ctx context.Context) error {
	return c.client.Ping(ctx).Err()
}

func (c *Cache) Close() error {
	return c.client.Close()
}
