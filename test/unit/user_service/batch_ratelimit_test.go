package user_service_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"golang.org/x/time/rate"
)

// TestBatchRateLimiter verifies that the in-process rate limiter correctly
// rejects requests once the burst is exhausted.
func TestBatchRateLimiter_AllowsUpToBurst(t *testing.T) {
	const burst = 5
	lim := rate.NewLimiter(rate.Limit(20), burst)

	for i := 0; i < burst; i++ {
		assert.True(t, lim.Allow(), "request %d within burst should be allowed", i+1)
	}
}

func TestBatchRateLimiter_BlocksAfterBurstExhausted(t *testing.T) {
	const burst = 5
	lim := rate.NewLimiter(rate.Limit(20), burst)

	// Exhaust burst
	for i := 0; i < burst; i++ {
		lim.Allow() //nolint:errcheck
	}

	// Next request must be denied
	assert.False(t, lim.Allow(), "request beyond burst should be rate-limited (429)")
}
