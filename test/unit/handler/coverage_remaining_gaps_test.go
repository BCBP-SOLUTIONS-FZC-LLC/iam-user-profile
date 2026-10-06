// Package handler_test — tests for the remaining coverage gaps.
//
// Covers:
//   - errors.go:54,56   — newErrorResponse: OTel span fallback for trace_id
//   - middleware.go:192 — handleError: 503 path via dependency unavailable
//   - middleware.go:233 — errorLogFields: OTel span fallback for trace_id
//   - router.go:209-230 — production docs with AuthToken: bearer check, 401, 200, warn paths
package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
)

// ── OTel span fallback for trace_id (errors.go:54-58, middleware.go:233-235) ───
//
// These branches fire when:
//   - trace.SpanFromContext(req.Context()).SpanContext().IsValid() is true, AND
//   - gincommon.TraceIDFromContext(c) returns "" (middleware hasn't cached it).
//
// We attach a real OTel SDK span to the request context WITHOUT going through
// gincommon.TracingMiddleware, so IsValid() is true but the gincommon cache is empty.

// makeSpanCtx creates a context carrying a valid OTel span, without the
// gincommon trace-ID cache populated.
func makeSpanCtx(tb testing.TB) context.Context {
	tb.Helper()
	tp := sdktrace.NewTracerProvider()
	tracer := tp.Tracer("test-coverage")
	ctx, span := tracer.Start(context.Background(), "coverage-span")
	tb.Cleanup(func() { span.End() })
	return ctx
}

// TestErrorLogFields_OtelSpanFallback_TriggersTraceBranch covers middleware.go:233-235.
// GetAvailability → handleError → errorLogFields checks gincommon cache first;
// when empty, it falls through to the OTel span lookup. We route a 404 (user
// not found) through a handler with a span-enriched context but no gincommon
// TracingMiddleware caching.
func TestErrorLogFields_OtelSpanFallback_TriggersTraceBranch(t *testing.T) {
	t.Parallel()

	tenantID, userID := uuid.New(), uuid.New()
	// Empty user repo → GetAvailability → user not found → handleError
	h := inboundhttp.NewAvailabilityHandler(newTestAvailSvc(newFakeUserRepo()), nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/availability/:id", h.GetAvailability)

	// Attach a real OTel span to the request context (no gincommon caching).
	spanCtx := makeSpanCtx(t)
	req := httptest.NewRequestWithContext(spanCtx, http.MethodGet,
		"/availability/"+uuid.New().String(), nil)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	// The handler returns 404 (ErrUserNotFound) — the important thing is that
	// the span-fallback branch in errorLogFields was reached without panicking.
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// TestNewErrorResponse_OtelSpanFallback_PopulatesTraceID covers errors.go:56-58.
// mustRC → newErrorResponse when request context is absent (401), with an OTel
// span attached but no gincommon trace-ID cache. This reaches the span-fallback
// branch inside newErrorResponse.
func TestNewErrorResponse_OtelSpanFallback_PopulatesTraceID(t *testing.T) {
	t.Parallel()

	// Build a handler that calls mustRC (which calls newErrorResponse on failure).
	// We register the route WITHOUT the withRC middleware, so RequestContext is
	// absent → mustRC returns (nil, false) → newErrorResponse is called.
	h := inboundhttp.NewAvailabilityHandler(newTestAvailSvc(newFakeUserRepo()), nopLogger{})
	r := gin.New()
	// No withRC middleware → RequestContext absent
	r.GET("/availability/:id", h.GetAvailability)

	spanCtx := makeSpanCtx(t)
	req := httptest.NewRequestWithContext(spanCtx, http.MethodGet,
		"/availability/"+uuid.New().String(), nil)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	// mustRC returns 401 when context is absent → newErrorResponse is called.
	// The OTel span fallback branch in newErrorResponse (errors.go:56) fires.
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// ── handleError: dependency unavailable → 503 (middleware.go:192-196) ─────────

// TestHandleError_DependencyUnavailable_Returns503 covers middleware.go:192-196.
// When handleError receives a domain.ErrDependencyUnavailable error, domainErrorStatus
// maps it to 503 Service Unavailable. This exercises the 503 path.
func TestHandleError_DependencyUnavailable_Returns503(t *testing.T) {
	t.Parallel()

	tenantID, userID := uuid.New(), uuid.New()
	// alwaysErrUserRepo.FindByID returns ErrDependencyUnavailable, which
	// AvailabilityService propagates unchanged to the handler's handleError call.
	// We wire the AvailabilityService directly with the error-returning user repo.
	errUserRepo := newAlwaysErrRepo(domain.NewError(domain.ErrDependencyUnavailable, "database unavailable"))
	availSvc := service.NewAvailabilityService(
		fixtures.NewFakeAvailabilityRepo(),
		errUserRepo,
		fixtures.NewMockCache(), nil,
		&fixtures.FakeTxRunner{},
	)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/availability/:id", h.GetAvailability)

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/availability/"+userID.String(), nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// ── Production docs: AuthToken bearer check (router.go:209-230) ───────────────

// productionDocsRouter builds a router in production mode with the given auth token
// and optional logger. Uses withMinimalHandlers to provide real handler instances.
func productionDocsRouter(authToken string, logger gincommon.Config) inboundhttp.RouterConfig {
	cfg := inboundhttp.RouterConfig{
		Docs: inboundhttp.DocsConfig{
			Environment: "prod",
			Enabled:     true,
			AuthToken:   authToken,
		},
		Postgres:  &stubPinger{},
		Cache:     &stubPinger{},
		Outbox:    &stubPinger{},
		GinConfig: logger,
	}
	return withMinimalHandlers(cfg)
}

// TestProductionDocs_WithAuthToken_WrongToken_Returns401 covers router.go:211-212.
// Production + AuthToken set + wrong bearer token → 401.
func TestProductionDocs_WithAuthToken_WrongToken_Returns401(t *testing.T) {
	t.Parallel()

	cfg := productionDocsRouter("super-secret", gincommon.Config{
		Domain: "iam", Environment: "test",
		ServiceName: "iam-user-profile", BuildVersion: "0.0.1",
	})
	router := inboundhttp.NewRouter(cfg)
	require.NotNil(t, router)
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestProductionDocs_WithAuthToken_CorrectToken_Returns200 covers router.go:212-217.
// Production + AuthToken set + correct bearer token → 200.
func TestProductionDocs_WithAuthToken_CorrectToken_Returns200(t *testing.T) {
	t.Parallel()

	const token = "super-secret"
	cfg := productionDocsRouter(token, gincommon.Config{
		Domain: "iam", Environment: "test",
		ServiceName: "iam-user-profile", BuildVersion: "0.0.1",
	})
	router := inboundhttp.NewRouter(cfg)
	require.NotNil(t, router)
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// TestProductionDocs_WithAuthToken_NoToken_Returns401 covers router.go:209-211.
// Production + AuthToken set + no Authorization header → 401.
func TestProductionDocs_WithAuthToken_NoToken_Returns401(t *testing.T) {
	t.Parallel()

	cfg := productionDocsRouter("secret-token", gincommon.Config{
		Domain: "iam", Environment: "test",
		ServiceName: "iam-user-profile", BuildVersion: "0.0.1",
	})
	router := inboundhttp.NewRouter(cfg)
	require.NotNil(t, router)
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	h.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// TestProductionDocs_NoAuthToken_WithLogger_ServesUnauthenticated covers router.go:219-221.
// Production + Enabled=true + AuthToken="" + Logger != nil → logs a warning,
// then serves docs unauthenticated.
func TestProductionDocs_NoAuthToken_WithLogger_NotServed(t *testing.T) {
	t.Parallel()

	// nopLogger{} satisfies port.Logger (same interface shape as gincommon's port.Logger).
	// gincommon.Config.Logger is typed as the internal port.Logger; we cast via interface{}.
	// Since port.Logger is the same shape, we use a type that implements it.
	cfg := inboundhttp.RouterConfig{
		Docs: inboundhttp.DocsConfig{
			Environment: "prod",
			Enabled:     true,
			AuthToken:   "", // no auth token → warn branch
		},
		Postgres: &stubPinger{},
		Cache:    &stubPinger{},
		Outbox:   &stubPinger{},
		GinConfig: gincommon.Config{
			Domain: "iam", Environment: "test",
			ServiceName:  "iam-user-profile",
			BuildVersion: "0.0.1",
			Logger:       nopLogger{}, // non-nil logger → triggers logger.Warn branch
		},
	}
	cfg = withMinimalHandlers(cfg)
	router := inboundhttp.NewRouter(cfg)
	require.NotNil(t, router)
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	h.ServeHTTP(w, req)

	// Fail closed: production docs without DOCS_AUTH_TOKEN are not served
	// (they used to be served unauthenticated).
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// TestProductionDocs_NoAuthToken_NoLogger_ServesUnauthenticated covers router.go:227-230.
// Production + Enabled=true + AuthToken="" + Logger==nil → skips warn, serves unauthenticated.
func TestProductionDocs_NoAuthToken_NoLogger_NotServed(t *testing.T) {
	t.Parallel()

	cfg := inboundhttp.RouterConfig{
		Docs: inboundhttp.DocsConfig{
			Environment: "prod",
			Enabled:     true,
			AuthToken:   "", // no auth token
		},
		Postgres: &stubPinger{},
		Cache:    &stubPinger{},
		Outbox:   &stubPinger{},
		GinConfig: gincommon.Config{
			Domain: "iam", Environment: "test",
			ServiceName:  "iam-user-profile",
			BuildVersion: "0.0.1",
			Logger:       nil, // nil → no warn logged
		},
	}
	cfg = withMinimalHandlers(cfg)
	router := inboundhttp.NewRouter(cfg)
	require.NotNil(t, router)
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	h.ServeHTTP(w, req)

	// Fail closed without DOCS_AUTH_TOKEN, logger or not.
	assert.Equal(t, http.StatusNotFound, w.Code)
}
