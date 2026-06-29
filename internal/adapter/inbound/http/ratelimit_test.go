package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func init() { gin.SetMode(gin.TestMode) }

// noopLog satisfies HandlerLogger for tests that don't care about log output.
type noopLog struct{}

func (noopLog) Warn(string, map[string]any)  {}
func (noopLog) Error(string, map[string]any) {}

// errRateLimitCache wraps MockCache but always fails RateLimitIncr.
type errRateLimitCache struct {
	*fixtures.MockCache
	rlErr error
}

func (c *errRateLimitCache) RateLimitIncr(_ context.Context, _ string, _ time.Duration) (int64, time.Time, error) {
	return 0, time.Time{}, c.rlErr
}

func newGinCtx() (*gin.Context, *httptest.ResponseRecorder) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil).WithContext(context.Background())
	return c, w
}

// TestCheckPresignRateLimit_AllowsFirstRequest verifies a fresh key passes and sets headers.
func TestCheckPresignRateLimit_AllowsFirstRequest(t *testing.T) {
	cache := fixtures.NewMockCache()
	c, w := newGinCtx()

	ok := checkPresignRateLimit(c, cache, "rl-key", 10, time.Minute, noopLog{}, "blocked")

	assert.True(t, ok)
	assert.Equal(t, "10", w.Header().Get("X-RateLimit-Limit"))
	assert.Equal(t, "9", w.Header().Get("X-RateLimit-Remaining"))
	require.NotEmpty(t, w.Header().Get("X-RateLimit-Reset"))
}

// TestCheckPresignRateLimit_AllowsUpToLimit verifies all requests at exactly the limit pass.
func TestCheckPresignRateLimit_AllowsUpToLimit(t *testing.T) {
	const limit = 5
	cache := fixtures.NewMockCache()

	for i := 1; i <= limit; i++ {
		c, w := newGinCtx()
		ok := checkPresignRateLimit(c, cache, "rl-key", limit, time.Minute, noopLog{}, "blocked")
		assert.True(t, ok, "request %d/%d should be allowed", i, limit)
		remaining, _ := strconv.Atoi(w.Header().Get("X-RateLimit-Remaining"))
		assert.Equal(t, limit-i, remaining, "remaining after request %d", i)
	}
}

// TestCheckPresignRateLimit_BlocksOnExceedance verifies the (limit+1)th request returns 429.
func TestCheckPresignRateLimit_BlocksOnExceedance(t *testing.T) {
	const limit = 3
	cache := fixtures.NewMockCache()

	for i := 0; i < limit; i++ {
		c, _ := newGinCtx()
		checkPresignRateLimit(c, cache, "rl-key", limit, time.Minute, noopLog{}, "blocked")
	}

	c, w := newGinCtx()
	ok := checkPresignRateLimit(c, cache, "rl-key", limit, time.Minute, noopLog{}, "too many presign requests")

	assert.False(t, ok)
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, "0", w.Header().Get("X-RateLimit-Remaining"))
}

// TestCheckPresignRateLimit_FailsOpenOnCacheError verifies a Valkey outage does not block uploads.
func TestCheckPresignRateLimit_FailsOpenOnCacheError(t *testing.T) {
	cache := &errRateLimitCache{
		MockCache: fixtures.NewMockCache(),
		rlErr:     errors.New("connection refused"),
	}
	c, w := newGinCtx()

	ok := checkPresignRateLimit(c, cache, "rl-key", 10, time.Minute, noopLog{}, "blocked")

	assert.True(t, ok, "cache error must not block the request (fail-open)")
	assert.NotEqual(t, http.StatusTooManyRequests, w.Code)
	// Limit header is still advertised even on cache error so clients see the configured value.
	assert.Equal(t, "10", w.Header().Get("X-RateLimit-Limit"))
}
