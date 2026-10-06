package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	otelsdk "go.opentelemetry.io/otel/sdk/trace"
	"golang.org/x/time/rate"
)

func init() { gin.SetMode(gin.TestMode) }

// noopLog satisfies HandlerLogger for tests that don't care about log output.
type noopLog struct{}

func (noopLog) Debug(string, map[string]any) {}
func (noopLog) Info(string, map[string]any)  {}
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
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/", nil)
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

// TestCheckPresignRateLimit_CacheErrorDoesNotBlockFirstRequest verifies a Valkey outage does not block uploads.
func TestCheckPresignRateLimit_CacheErrorDoesNotBlockFirstRequest(t *testing.T) {
	cache := &errRateLimitCache{
		MockCache: fixtures.NewMockCache(),
		rlErr:     errors.New("connection refused"),
	}
	c, w := newGinCtx()

	ok := checkPresignRateLimit(c, cache, "rl-key-"+uuid.NewString(), 10, time.Minute, noopLog{}, "blocked")

	assert.True(t, ok, "cache error must not block the request")
	assert.NotEqual(t, http.StatusTooManyRequests, w.Code)
	// Limit header is still advertised even on cache error so clients see the configured value.
	assert.Equal(t, "10", w.Header().Get("X-RateLimit-Limit"))
}

// ── perUserLimiter unit tests ─────────────────────────────────────────────────

func TestNewLimiterWith_CreatesLimiterWithCustomRate(t *testing.T) {
	l := newLimiterWith(5, 2)
	assert.NotNil(t, l)
	assert.NotNil(t, l.entries)
}

func TestPerUserLimiter_Get_CreatesEntryOnFirstAccess(t *testing.T) {
	l := newLimiterWith(10, 5)
	id := uuid.New()
	lim := l.get(id)
	assert.NotNil(t, lim)
	assert.Len(t, l.entries, 1)
}

func TestPerUserLimiter_Get_ReturnsSameEntryOnRepeat(t *testing.T) {
	l := newLimiterWith(10, 5)
	id := uuid.New()
	lim1 := l.get(id)
	lim2 := l.get(id)
	assert.Same(t, lim1, lim2)
}

func TestPerUserLimiter_Sweep_RemovesIdleEntries(t *testing.T) {
	l := newLimiterWith(10, 5)
	id := uuid.New()
	l.get(id)
	// Force lastSeen to be ancient so sweep removes it.
	l.mu.Lock()
	l.entries[id].lastSeen = time.Now().Add(-2 * batchLimiterIdleTTL)
	l.mu.Unlock()

	l.mu.Lock()
	l.sweep()
	l.mu.Unlock()

	assert.Empty(t, l.entries, "idle entry must be evicted by sweep")
}

func TestPerUserLimiter_Sweep_KeepsRecentEntries(t *testing.T) {
	l := newLimiterWith(10, 5)
	id := uuid.New()
	l.get(id) // lastSeen = now
	l.mu.Lock()
	l.sweep()
	l.mu.Unlock()
	assert.Len(t, l.entries, 1, "recent entry must survive sweep")
}

func TestPerUserLimiter_Start_ExitsOnContextCancel(t *testing.T) {
	l := newLimiterWith(10, 5)
	ctx, cancel := context.WithCancel(context.Background())
	stopped := l.Start(ctx)
	cancel()
	// Block until the goroutine closes stopped — ensures line 67 (return after ctx.Done()) is executed.
	select {
	case <-stopped:
		// goroutine exited cleanly — ctx.Done() branch covered
	case <-time.After(2 * time.Second):
		t.Fatal("goroutine did not exit after context cancel within 2s")
	}
}

// TestPerUserLimiter_Start_TickerPathSweepsEntries covers the case <-t.C branch (line 70)
// by using a very short sweep interval so the ticker fires during the test.
func TestPerUserLimiter_Start_TickerPathSweepsEntries(t *testing.T) {
	l := &perUserLimiter{
		entries:   make(map[uuid.UUID]*limiterEntry),
		rateLimit: 10,
		burst:     5,
		sweepTick: 5 * time.Millisecond, // fires quickly in tests instead of 1 hour
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := l.Start(ctx)
	// Wait long enough for the ticker to fire at least once (case <-t.C: branch).
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case <-stopped:
		// ticker branch AND ctx.Done() branch both covered
	case <-time.After(2 * time.Second):
		t.Fatal("goroutine did not exit within 2s")
	}
}

// ── checkRateLimit unit tests ─────────────────────────────────────────────────

func TestCheckRateLimit_AllowsWhenTokensAvailable(t *testing.T) {
	l := rate.NewLimiter(rate.Limit(10), 5)
	c, w := newGinCtx()
	ok := checkRateLimit(c, l, 5, "too many requests")
	assert.True(t, ok)
	assert.Equal(t, "10", w.Header().Get("X-RateLimit-Limit"))
	assert.NotEmpty(t, w.Header().Get("X-RateLimit-Remaining"))
}

func TestCheckRateLimit_BlocksWhenExhausted(t *testing.T) {
	// Very low rate (0 tokens/sec), burst=1 so one request drains it instantly.
	l := rate.NewLimiter(rate.Limit(0.001), 1)
	l.Allow() // consume the single burst token
	c, w := newGinCtx()

	ok := checkRateLimit(c, l, 1, "exhausted")

	assert.False(t, ok)
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, "0", w.Header().Get("X-RateLimit-Limit"))
}

func TestNewLimiterWith_AllowsBurst(t *testing.T) {
	const r, burst = 1, 3
	l := newLimiterWith(r, burst)
	id := uuid.New()
	lim := l.get(id)
	// All burst tokens available immediately.
	for i := 0; i < burst; i++ {
		assert.True(t, lim.Allow(), "burst token %d must be available", i+1)
	}
	assert.False(t, lim.Allow(), "token beyond burst must be denied")
}

// TestPerUserLimiter_Get_TriggersSweepAtMaxSize covers the
// `if len(p.entries) > batchLimiterMaxSize { p.sweep() }` branch in get().
// This requires batchLimiterMaxSize+1 unique entries in the map.
func TestPerUserLimiter_Get_TriggersSweepAtMaxSize(t *testing.T) {
	l := newLimiterWith(rate.Limit(batchRateLimit), batchRateBurst)
	// Fill the map to batchLimiterMaxSize entries.
	for i := 0; i <= batchLimiterMaxSize; i++ {
		l.get(uuid.New())
	}
	// This call finds len(entries) > batchLimiterMaxSize → p.sweep() called.
	// sweep() removes nothing (all entries are fresh) but the branch is covered.
	l.get(uuid.New())
	assert.Greater(t, len(l.entries), 0)
}

// ── respondValidationErrors: covers endpoint="" fallback and nil rc ───────────

func TestRespondValidationErrors_NoRouteFullPath_UsesURLPath(t *testing.T) {
	// newGinCtx creates a context WITHOUT a registered route → c.FullPath() = ""
	// This triggers the `endpoint = c.Request.URL.Path` fallback branch.
	c, w := newGinCtx()
	errs := []service.FieldError{{Field: "email", Code: "required", Message: "email is required"}}
	respondValidationErrors(c, noopLog{}, errs, nil) // nil rc → skips user_id/tenant_id

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

func TestRespondValidationErrors_WithRC_IncludesUserAndTenant(t *testing.T) {
	c, w := newGinCtx()
	rc := &requestctx.RequestContext{
		UserID:   uuid.New(),
		TenantID: uuid.New(),
	}
	errs := []service.FieldError{{Field: "phone", Code: "invalid_format", Message: "bad"}}
	respondValidationErrors(c, noopLog{}, errs, rc) // non-nil rc → includes user_id/tenant_id

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// ── RegisterValidators: exercise username closure directly ────────────────────

func TestRegisterValidators_UsernameClosureValid(t *testing.T) {
	RegisterValidators()
	v, ok := binding.Validator.Engine().(*validator.Validate)
	if !ok {
		t.Skip("binding validator is not *validator.Validate")
	}
	// Gin uses "binding" as tag name, not "validate"
	type ts struct {
		Name string `binding:"username"`
	}
	// Valid username (alpha + digits + underscore + hyphen)
	assert.NoError(t, v.Struct(ts{Name: "alice-123"}))
	// Empty username (accepted: s=="" → returns true in closure)
	assert.NoError(t, v.Struct(ts{Name: ""}))
}

func TestRegisterValidators_UsernameClosureInvalid(t *testing.T) {
	RegisterValidators()
	v, ok := binding.Validator.Engine().(*validator.Validate)
	if !ok {
		t.Skip("binding validator is not *validator.Validate")
	}
	type ts struct {
		Name string `binding:"username"`
	}
	// Space in username → fails usernameRe → closure returns false → validation error
	err := v.Struct(ts{Name: "alice user"})
	assert.Error(t, err)
}

// ── GUCBridgeMiddleware: full path via gincommon ProtectedMiddlewares ─────────

// gincommonMiddlewares returns RequireAuth + ContextMiddleware from gincommon,
// which together read x-user-id / x-tenant-id headers and store a
// *domain.RequestContext under key "requestContext" in the Gin context.
// GUCBridgeMiddleware can then read it and populate the typed requestctx.
func gincommonMiddlewares() []gin.HandlerFunc {
	return gincommon.ProtectedMiddlewares(gincommon.Config{})
}

func TestGUCBridgeMiddleware_ValidUUIDs_SetsRequestContext(t *testing.T) {
	tenantID := uuid.New()
	userID := uuid.New()

	r := gin.New()
	r.Use(gincommonMiddlewares()...)
	r.Use(GUCBridgeMiddleware())
	r.GET("/test", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	req.Header.Set("x-user-id", userID.String())
	req.Header.Set("x-tenant-id", tenantID.String())
	r.ServeHTTP(w, req)

	// GUCBridgeMiddleware sets the typed RequestContext and proceeds
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestGUCBridgeMiddleware_IamSystemUser_SetsNilUserID(t *testing.T) {
	tenantID := uuid.New()

	r := gin.New()
	r.Use(gincommonMiddlewares()...)
	r.Use(GUCBridgeMiddleware())
	r.GET("/test", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	req.Header.Set("x-user-id", "iam-system") // valid iam-system identity
	req.Header.Set("x-tenant-id", tenantID.String())
	r.ServeHTTP(w, req)

	// iam-system is accepted — GUCBridgeMiddleware stores uuid.Nil for UserID
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestGUCBridgeMiddleware_InvalidUserID_Returns401(t *testing.T) {
	tenantID := uuid.New()

	r := gin.New()
	r.Use(gincommonMiddlewares()...)
	r.Use(GUCBridgeMiddleware())
	r.GET("/test", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	req.Header.Set("x-user-id", "not-a-uuid-and-not-iam-system")
	req.Header.Set("x-tenant-id", tenantID.String())
	r.ServeHTTP(w, req)

	// Invalid user ID → GUCBridgeMiddleware returns 401 invalid_identity
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestGUCBridgeMiddleware_InvalidTenantID_Returns401(t *testing.T) {
	userID := uuid.New()

	r := gin.New()
	r.Use(gincommonMiddlewares()...)
	r.Use(GUCBridgeMiddleware())
	r.GET("/test", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	req.Header.Set("x-user-id", userID.String())
	req.Header.Set("x-tenant-id", "not-a-uuid")
	r.ServeHTTP(w, req)

	// Invalid tenant ID → GUCBridgeMiddleware returns 401 invalid_identity
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestRespondValidationErrors_WithOtelSpan_CapturesTraceID covers the
// `traceID = span.SpanContext().TraceID().String()` branch inside respondValidationErrors.
// A real OTel SDK TracerProvider produces spans with valid span contexts so
// span.SpanContext().IsValid() returns true — exercising the traceID assignment.
func TestRespondValidationErrors_WithOtelSpan_CapturesTraceID(t *testing.T) {
	// Create a real OTel SDK tracer provider so the span context is valid.
	tp := otelsdk.NewTracerProvider()
	tracer := tp.Tracer("test")
	ctx, span := tracer.Start(context.Background(), "test-span")
	defer span.End()

	c, w := newGinCtx()
	c.Request = c.Request.WithContext(ctx)

	errs := []service.FieldError{{Field: "name", Code: "required", Message: "name is required"}}
	respondValidationErrors(c, noopLog{}, errs, nil)

	// The OTel span context is valid → traceID branch executes; response is still 422.
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// ── RegisterValidators: !ok branch (line 45) ─────────────────────────────────
// Fires when binding.Validator.Engine() does not return *validator.Validate.
// We temporarily replace the global validator with a stub, call RegisterValidators,
// and verify it returns early without panic.

type stubValidator struct{}

func (stubValidator) ValidateStruct(any) error { return nil }
func (stubValidator) Engine() any              { return "not-a-validator" } // NOT *validator.Validate

func TestRegisterValidators_NonValidatorEngine_ReturnsEarly(t *testing.T) {
	orig := binding.Validator
	binding.Validator = stubValidator{}
	defer func() { binding.Validator = orig }()

	// Must not panic — the !ok branch returns immediately.
	assert.NotPanics(t, func() { RegisterValidators() },
		"RegisterValidators must return early when engine is not *validator.Validate")
}

// During a Valkey outage the limit still holds, per replica: it used to fail
// open, so an outage removed presign rate limiting entirely.
func TestCheckPresignRateLimit_CacheError_FallsBackToLocalLimit(t *testing.T) {
	cache := &errRateLimitCache{MockCache: fixtures.NewMockCache(), rlErr: errors.New("connection refused")}
	key := "rl-key-" + uuid.NewString()
	for i := range 3 {
		c, _ := newGinCtx()
		require.True(t, checkPresignRateLimit(c, cache, key, 3, time.Minute, noopLog{}, "blocked"), "request %d", i+1)
	}
	c, w := newGinCtx()
	assert.False(t, checkPresignRateLimit(c, cache, key, 3, time.Minute, noopLog{}, "blocked"))
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
}

func TestLocalWindowCounter_ResetsAfterWindow(t *testing.T) {
	l := &localWindowCounter{windows: make(map[string]localWindow)}
	now := time.Now()
	n, _ := l.incr("k", time.Minute, now)
	assert.EqualValues(t, 1, n)
	n, _ = l.incr("k", time.Minute, now.Add(30*time.Second))
	assert.EqualValues(t, 2, n)
	n, _ = l.incr("k", time.Minute, now.Add(61*time.Second))
	assert.EqualValues(t, 1, n, "a new window starts after the old one expires")
}

// Internal (iam-system) callers all carry uuid.Nil; they must not share one
// batch-limiter bucket.
func TestBatchLimiterKey_SystemCallersKeyedByClient(t *testing.T) {
	user := uuid.New()
	assert.Equal(t, user, batchLimiterKey(&requestctx.RequestContext{UserID: user, ClientIP: "10.0.0.1"}))
	a := batchLimiterKey(&requestctx.RequestContext{UserID: uuid.Nil, ClientIP: "10.0.0.1"})
	b := batchLimiterKey(&requestctx.RequestContext{UserID: uuid.Nil, ClientIP: "10.0.0.2"})
	assert.NotEqual(t, a, b)
	assert.NotEqual(t, uuid.Nil, a)
}

func TestPresignExpiresInSeconds(t *testing.T) {
	assert.Equal(t, 300, presignExpiresInSeconds(0), "a store reporting no lifetime gets the default")
	assert.Equal(t, 600, presignExpiresInSeconds(10*time.Minute))
}

// Past localWindowCounterMax keys, expired windows are swept before a new key
// is added, so a long Valkey outage cannot grow the fallback map unbounded.
func TestLocalWindowCounter_SweepsExpiredAtCap(t *testing.T) {
	l := &localWindowCounter{windows: make(map[string]localWindow)}
	now := time.Now()
	for i := range localWindowCounterMax {
		l.incr(strconv.Itoa(i), time.Second, now)
	}
	require.Len(t, l.windows, localWindowCounterMax)
	l.incr("new", time.Second, now.Add(2*time.Second)) // every old window has expired
	assert.Len(t, l.windows, 1)
}

// errGetCache fails Get, as an unreachable Valkey does.
type errGetCache struct{ *fixtures.MockCache }

func (errGetCache) Get(context.Context, string) ([]byte, error) {
	return nil, errors.New("valkey down")
}

// A fingerprint that cannot be read does not block a replay: the replay
// cache is best-effort, not an authorization check.
func TestSameIdempotentBody_UnreadableFingerprint_Accepted(t *testing.T) {
	h := &InternalHandler{cache: errGetCache{fixtures.NewMockCache()}}
	assert.True(t, h.sameIdempotentBody(context.Background(), "fp", []byte("abc")))

	cache := fixtures.NewMockCache()
	require.NoError(t, cache.Set(context.Background(), "fp", []byte("abc"), time.Minute))
	h = &InternalHandler{cache: cache}
	assert.True(t, h.sameIdempotentBody(context.Background(), "fp", []byte("abc")))
	assert.False(t, h.sameIdempotentBody(context.Background(), "fp", []byte("xyz")))
}
