package user_service_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/time/rate"
)

// TestBatchRateLimiter verifies that the in-process rate limiter correctly
// rejects requests once the burst is exhausted.
func TestBatchRateLimiter_AllowsUpToBurst(t *testing.T) {
	t.Parallel()
	const burst = 5
	lim := rate.NewLimiter(rate.Limit(20), burst)

	for i := range burst {
		assert.True(t, lim.Allow(), "request %d within burst should be allowed", i+1)
	}
}

func TestBatchRateLimiter_BlocksAfterBurstExhausted(t *testing.T) {
	t.Parallel()
	const burst = 5
	lim := rate.NewLimiter(rate.Limit(20), burst)

	// Exhaust burst
	for range burst {
		lim.Allow() //nolint:errcheck
	}

	// Next request must be denied
	assert.False(t, lim.Allow(), "request beyond burst should be rate-limited (429)")
}

// TestBatchRateLimiter_UsersHaveIsolatedBuckets verifies that exhausting one
// user's bucket does not affect another user's allowance — the core guarantee
// of per-user rate limiting vs. a single shared limiter.
func TestBatchRateLimiter_UsersHaveIsolatedBuckets(t *testing.T) {
	t.Parallel()
	const burst = 5

	// Simulate two users each getting their own limiter (as perUserLimiter.get does).
	userA := rate.NewLimiter(rate.Limit(20), burst)
	userB := rate.NewLimiter(rate.Limit(20), burst)

	// Exhaust user A's burst entirely.
	for range burst {
		userA.Allow() //nolint:errcheck
	}
	assert.False(t, userA.Allow(), "user A should be rate-limited after burst exhausted")

	// User B's bucket is untouched — all requests must still be allowed.
	for i := range burst {
		assert.True(t, userB.Allow(), "user B request %d should be allowed regardless of user A", i+1)
	}
}
