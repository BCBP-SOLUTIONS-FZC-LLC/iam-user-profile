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

// rateLimitScript atomically increments a counter and sets its expiry on first
// write. Returns {count, remaining_pttl_ms} so callers can compute X-RateLimit-Reset
// without a second round-trip.
var rateLimitScript = redis.NewScript(`
local count = redis.call('INCR', KEYS[1])
if count == 1 then
    redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
local pttl = redis.call('PTTL', KEYS[1])
return {count, pttl}
`)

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
	// Apply tight timeouts when the URL omits them. Cache is a soft dependency:
	// a slow Valkey must degrade to a fast miss, not stall the request until the
	// DB-backed path is no longer within SLO. 50 ms read/write ensures the fallback
	// costs less than one DB round-trip. Dial is slightly looser (100 ms) because
	// new connections are rare in a healthy pool.
	if opts.DialTimeout == 0 {
		opts.DialTimeout = 100 * time.Millisecond
	}
	if opts.ReadTimeout == 0 {
		opts.ReadTimeout = 50 * time.Millisecond
	}
	if opts.WriteTimeout == 0 {
		opts.WriteTimeout = 50 * time.Millisecond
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

func (c *Cache) PresignRateLimitKey(tenantID, userID uuid.UUID) string {
	return fmt.Sprintf("up:rl:sig:%s:%s", tenantID, userID)
}

func (c *Cache) RateLimitIncr(ctx context.Context, key string, window time.Duration) (int64, time.Time, error) {
	res, err := rateLimitScript.Run(ctx, c.client, []string{key}, window.Milliseconds()).Result()
	if err != nil {
		return 0, time.Time{}, err
	}
	vals, ok := res.([]interface{})
	if !ok || len(vals) < 2 {
		return 0, time.Time{}, fmt.Errorf("rate_limit_incr: unexpected result type %T", res)
	}
	count, _ := vals[0].(int64)
	pttlMs, _ := vals[1].(int64)
	if pttlMs <= 0 {
		pttlMs = window.Milliseconds()
	}
	return count, time.Now().Add(time.Duration(pttlMs) * time.Millisecond), nil
}

func (c *Cache) Health(ctx context.Context) error {
	return c.client.Ping(ctx).Err()
}

func (c *Cache) Close() error {
	return c.client.Close()
}
