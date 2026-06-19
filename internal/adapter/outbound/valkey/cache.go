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

func New(addr string) *Cache {
	client := redis.NewClient(&redis.Options{
		Addr: addr,
	})
	return &Cache{client: client}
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
