//go:build integration

package integration_test

import (
	"context"
	"flag"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	valkeyadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/valkey"
)

// sharedValkeyAddr holds the host:port of the single Valkey container started
// by TestMain and reused across all tests in this package. Using one container
// instead of six cuts startup overhead from ~180 s to ~30 s, keeping the suite
// well within the 300 s integration test budget.
var sharedValkeyAddr string

// TestMain starts one Valkey container for the entire integration_test package
// and tears it down after all tests complete.
func TestMain(m *testing.M) {
	// flag.Parse must be called before testing.Short() or any flag access.
	// The test binary does not parse flags before calling TestMain.
	flag.Parse()
	if testing.Short() {
		os.Exit(m.Run()) // short mode: startValkey() will skip each test
	}
	ctx := context.Background()
	c, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "valkey/valkey:9.2.1-alpine",
			ExposedPorts: []string{"6379/tcp"},
			WaitingFor:   wait.ForLog("Ready to accept connections"),
		},
		Started: true,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "valkey_cache_test: start shared container: %v\n", err)
		os.Exit(1)
	}
	host, err := c.Host(ctx)
	if err != nil {
		_ = c.Terminate(ctx)
		fmt.Fprintf(os.Stderr, "valkey_cache_test: container host: %v\n", err)
		os.Exit(1)
	}
	port, err := c.MappedPort(ctx, "6379")
	if err != nil {
		_ = c.Terminate(ctx)
		fmt.Fprintf(os.Stderr, "valkey_cache_test: container port: %v\n", err)
		os.Exit(1)
	}
	sharedValkeyAddr = host + ":" + port.Port()

	code := m.Run()
	_ = c.Terminate(ctx)
	os.Exit(code)
}

// startValkey returns a Cache backed by the shared Valkey container.
// Each test gets its own Cache client (separate connection pool) but shares
// the same Valkey instance; use key prefixes unique per test to avoid
// cross-test interference.
func startValkey(t *testing.T) *valkeyadapter.Cache {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping Valkey integration test in short mode")
	}
	cache := valkeyadapter.New(sharedValkeyAddr)
	t.Cleanup(func() { _ = cache.Close() })
	return cache
}

// The read-through race: a reader loads a row, a write commits and
// invalidates the key, then the reader fills the cache with its pre-write
// snapshot (e.g. a user's PII after a GDPR delete). The tombstone written by
// Invalidate must make that fill a no-op and read as a miss.
func TestValkeyCache_InvalidateBlocksStaleFill(t *testing.T) {
	cache := startValkey(t)
	ctx := context.Background()
	const key = "up:user:tenant:user"

	require.NoError(t, cache.Fill(ctx, key, []byte(`{"v":1}`), time.Minute))
	got, err := cache.Get(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, `{"v":1}`, string(got), "a fill into an empty key is cached")

	require.NoError(t, cache.Invalidate(ctx, key))
	got, err = cache.Get(ctx, key)
	require.NoError(t, err)
	assert.Nil(t, got, "a tombstone reads as a miss")

	require.NoError(t, cache.Fill(ctx, key, []byte(`{"v":"stale"}`), time.Minute))
	got, err = cache.Get(ctx, key)
	require.NoError(t, err)
	assert.Nil(t, got, "a fill must not overwrite the tombstone")

	vals, err := cache.MGet(ctx, []string{key})
	require.NoError(t, err)
	assert.Nil(t, vals[0], "MGet reports a tombstone as a miss too")
}

// Fill never overwrites a live entry either (set-if-absent).
func TestValkeyCache_FillDoesNotOverwrite(t *testing.T) {
	cache := startValkey(t)
	ctx := context.Background()
	const key = "up:llmctx:tenant:user"

	require.NoError(t, cache.Fill(ctx, key, []byte("first"), time.Minute))
	require.NoError(t, cache.Fill(ctx, key, []byte("second"), time.Minute))
	got, err := cache.Get(ctx, key)
	require.NoError(t, err)
	assert.Equal(t, "first", string(got))
}

// Delete (locks, corrupt-entry eviction) removes a key outright, tombstone
// included, so a lock key can be re-acquired immediately.
func TestValkeyCache_DeleteClearsTombstone(t *testing.T) {
	cache := startValkey(t)
	ctx := context.Background()
	const key = "provision:lock:x"

	require.NoError(t, cache.Invalidate(ctx, key))
	require.NoError(t, cache.Delete(ctx, key))
	ok, err := cache.SetNX(ctx, key, []byte("1"), time.Minute)
	require.NoError(t, err)
	assert.True(t, ok)
}

// Refresh replaces a live entry (the availability-less batch projection) but
// never a tombstone, atomically.
func TestValkeyCache_RefreshReplacesValueButNotTombstone(t *testing.T) {
	cache := startValkey(t)
	ctx := context.Background()

	require.NoError(t, cache.Fill(ctx, "k", []byte("partial"), time.Minute))
	require.NoError(t, cache.Refresh(ctx, "k", []byte("full"), time.Minute))
	got, err := cache.Get(ctx, "k")
	require.NoError(t, err)
	assert.Equal(t, "full", string(got))

	require.NoError(t, cache.Invalidate(ctx, "k"))
	require.NoError(t, cache.Refresh(ctx, "k", []byte("stale"), time.Minute))
	got, err = cache.Get(ctx, "k")
	require.NoError(t, err)
	assert.Nil(t, got, "a tombstone blocks Refresh")

	require.NoError(t, cache.Refresh(ctx, "absent", []byte("v"), time.Minute))
	got, err = cache.Get(ctx, "absent")
	require.NoError(t, err)
	assert.Equal(t, "v", string(got))
}

// The rest of the adapter's contract against a real Valkey: plain Set/Get,
// multi-key Delete and MGet, the key layout, the presign rate-limit script,
// Health, and how a dead connection surfaces.
func TestValkeyCache_AdapterContract(t *testing.T) {
	cache := startValkey(t)
	ctx := context.Background()
	tenantID, userID := uuid.New(), uuid.New()

	t.Run("Set overwrites and clears a tombstone", func(t *testing.T) {
		require.NoError(t, cache.Invalidate(ctx, "set-k"))
		require.NoError(t, cache.Set(ctx, "set-k", []byte("v1"), time.Minute))
		require.NoError(t, cache.Set(ctx, "set-k", []byte("v2"), time.Minute))
		got, err := cache.Get(ctx, "set-k")
		require.NoError(t, err)
		assert.Equal(t, "v2", string(got))
	})

	t.Run("Get of a missing key is a miss, not an error", func(t *testing.T) {
		got, err := cache.Get(ctx, "missing-"+uuid.NewString())
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("MGet keeps order and length; misses and tombstones are nil", func(t *testing.T) {
		require.NoError(t, cache.Set(ctx, "m1", []byte("a"), time.Minute))
		require.NoError(t, cache.Set(ctx, "m3", []byte("c"), time.Minute))
		require.NoError(t, cache.Invalidate(ctx, "m2"))
		got, err := cache.MGet(ctx, []string{"m1", "m2", "m3", "m4"})
		require.NoError(t, err)
		require.Len(t, got, 4)
		assert.Equal(t, "a", string(got[0]))
		assert.Nil(t, got[1], "tombstone")
		assert.Equal(t, "c", string(got[2]))
		assert.Nil(t, got[3], "missing")
	})

	t.Run("Delete removes several keys; no keys is a no-op", func(t *testing.T) {
		require.NoError(t, cache.Set(ctx, "d1", []byte("x"), time.Minute))
		require.NoError(t, cache.Set(ctx, "d2", []byte("y"), time.Minute))
		require.NoError(t, cache.Delete(ctx, "d1", "d2"))
		require.NoError(t, cache.Delete(ctx))
		got, err := cache.MGet(ctx, []string{"d1", "d2"})
		require.NoError(t, err)
		assert.Equal(t, [][]byte{nil, nil}, got)
	})

	t.Run("keys are tenant-scoped and namespaced", func(t *testing.T) {
		suffix := tenantID.String() + ":" + userID.String()
		assert.Equal(t, "up:user:"+suffix, cache.UserKey(tenantID, userID))
		assert.Equal(t, "up:llmctx:"+suffix, cache.LLMContextKey(tenantID, userID))
		assert.Equal(t, "up:llmprefs:"+suffix, cache.LLMPrefsKey(tenantID, userID))
		assert.Equal(t, "up:sig:"+suffix, cache.SignatureKey(tenantID, userID))
		assert.Equal(t, "up:notif:"+suffix, cache.NotifPrefsKey(tenantID, userID))
		assert.Equal(t, "up:rl:sig:"+suffix, cache.PresignRateLimitKey(tenantID, userID))
		assert.NotEqual(t, cache.UserKey(tenantID, userID), cache.UserKey(uuid.New(), userID))
	})

	t.Run("RateLimitIncr counts within a window and resets after it", func(t *testing.T) {
		key := cache.PresignRateLimitKey(tenantID, userID)
		before := time.Now()
		for want := int64(1); want <= 3; want++ {
			n, resetAt, err := cache.RateLimitIncr(ctx, key, 2*time.Second)
			require.NoError(t, err)
			assert.Equal(t, want, n)
			assert.True(t, resetAt.After(before), "reset is in the future")
			assert.True(t, resetAt.Before(before.Add(3*time.Second)), "window is anchored to the first hit")
		}
		time.Sleep(2100 * time.Millisecond)
		n, _, err := cache.RateLimitIncr(ctx, key, 2*time.Second)
		require.NoError(t, err)
		assert.EqualValues(t, 1, n, "a new window starts after expiry")
	})

	t.Run("Health", func(t *testing.T) {
		assert.NoError(t, cache.Health(ctx))
	})
}

// A closed or unreachable client surfaces errors (callers then fall back to
// Postgres) instead of reporting misses.
func TestValkeyCache_ClosedClient_ReturnsErrors(t *testing.T) {
	cache := startValkey(t)
	ctx := context.Background()
	dead := valkeyadapter.NewFromClient(redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", DialTimeout: 100 * time.Millisecond, MaxRetries: -1}))
	t.Cleanup(func() { _ = dead.Close() })

	_, err := dead.Get(ctx, "k")
	assert.Error(t, err)
	_, err = dead.MGet(ctx, []string{"k"})
	assert.Error(t, err)
	_, _, err = dead.RateLimitIncr(ctx, "k", time.Minute)
	assert.Error(t, err)
	assert.Error(t, dead.Health(ctx))
	assert.NoError(t, cache.Health(ctx), "the live one still answers")
}
