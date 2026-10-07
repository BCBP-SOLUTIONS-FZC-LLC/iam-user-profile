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

// refreshScript replaces a key's value unless it holds the invalidation
// tombstone (ARGV[1]) — SET with neither NX nor XX semantics, but atomic with
// the tombstone check.
var refreshScript = redis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
    return 0
end
redis.call('SET', KEYS[1], ARGV[2], 'PX', ARGV[3])
return 1
`)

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
	client   *redis.Client
	observer port.CacheObserver // optional; nil is a no-op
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
	// Explicit pool size so go-redis doesn't silently grow connections under
	// load. 20 covers typical request concurrency (HPA target: 70% CPU on 3–10
	// replicas) with headroom; the tight timeouts above shed load before the
	// pool becomes a bottleneck.
	if opts.PoolSize == 0 {
		opts.PoolSize = 20
	}
	return &Cache{client: redis.NewClient(opts)}
}

func NewFromClient(client *redis.Client) *Cache {
	return &Cache{client: client}
}

// WithObserver attaches an optional port.CacheObserver that is called on every
// Get/MGet outcome. Pass nil to disable observation. The observer is called
// with the key-prefix label (e.g. "user", "llmctx", "sig") derived from the
// cache key so metrics stay low-cardinality.
func (c *Cache) WithObserver(obs port.CacheObserver) *Cache {
	c.observer = obs
	return c
}

// keyOp extracts the operation label from a cache key by taking the segment
// between the "up:" namespace prefix and the first UUID, e.g.:
//
//	"up:user:<tenant>:<user>"   → "user"
//	"up:llmctx:<tenant>:<user>" → "llmctx"
//	"up:sig:<tenant>:<user>"    → "sig"
func keyOp(key string) string {
	const prefix = "up:"
	if len(key) <= len(prefix) {
		return "other"
	}
	rest := key[len(prefix):]
	for i, r := range rest {
		if r == ':' {
			return rest[:i]
		}
	}
	return rest
}

// tombstone is the value Invalidate writes in place of an entity cache entry.
// It is never a valid JSON cache payload, so it cannot collide with one.
const tombstone = "\x00up:invalidated"

// tombstoneTTL bounds how long a just-invalidated key refuses read-through
// fills. It must exceed the longest window between a reader's first database
// read and its Fill: GetLLMContext issues three sequential reads, each its own
// transaction under a 5 s statement timeout, plus pool-acquire waits that no
// statement timeout bounds — 15 s was reachable. After it expires the next
// reader caches the post-write row. The cost is a cache miss for this long
// after each write to the key.
const tombstoneTTL = 60 * time.Second

func (c *Cache) Get(ctx context.Context, key string) ([]byte, error) {
	val, err := c.client.Get(ctx, key).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			if c.observer != nil {
				c.observer.CacheMiss(keyOp(key))
			}
			return nil, nil
		}
		return nil, err
	}
	if string(val) == tombstone {
		if c.observer != nil {
			c.observer.CacheMiss(keyOp(key))
		}
		return nil, nil
	}
	if c.observer != nil {
		c.observer.CacheHit(keyOp(key))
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
			if c.observer != nil && i < len(keys) {
				c.observer.CacheMiss(keyOp(keys[i]))
			}
			continue
		}
		if s, ok := v.(string); ok && s != tombstone {
			out[i] = []byte(s)
			if c.observer != nil && i < len(keys) {
				c.observer.CacheHit(keyOp(keys[i]))
			}
		} else if c.observer != nil && i < len(keys) {
			c.observer.CacheMiss(keyOp(keys[i]))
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

// Fill implements port.Cache: SET NX, so neither a live entry nor a tombstone
// is overwritten.
func (c *Cache) Fill(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return c.client.SetNX(ctx, key, value, ttl).Err()
}

// Refresh implements port.Cache: replace unless tombstoned, atomically.
func (c *Cache) Refresh(ctx context.Context, key string, value []byte, ttl time.Duration) error {
	return refreshScript.Run(ctx, c.client, []string{key}, tombstone, value, ttl.Milliseconds()).Err()
}

// Invalidate implements port.Cache: one pipelined SET of a tombstone per key.
func (c *Cache) Invalidate(ctx context.Context, keys ...string) error {
	if len(keys) == 0 {
		return nil
	}
	_, err := c.client.Pipelined(ctx, func(p redis.Pipeliner) error {
		for _, k := range keys {
			p.Set(ctx, k, tombstone, tombstoneTTL)
		}
		return nil
	})
	return err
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
