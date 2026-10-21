// Package handler_test — tests for the remaining coverage gaps.
//
// Covers:
//   - errors.go — handleError: 503 path via dependency unavailable
//   - router.go:209-230 — production docs with AuthToken: bearer check, 401, 200, warn paths
package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
)

// ── handleError: dependency unavailable → 503 ────────────────────────────────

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

// assertDocsProblem asserts the /asyncapi response w is an RFC 9457 problem
// rendered by platform-gincommon behind ObservabilityMiddlewares:
// application/problem+json, the given status and errorCode, /asyncapi as
// instance, a traceId, and no legacy "error"/"code" keys.
func assertDocsProblem(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	require.True(t, problem.IsProblemContentType(w.Header().Get("Content-Type")), "Content-Type = %q", w.Header().Get("Content-Type"))
	var raw map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &raw), w.Body.String())
	assert.NotContains(t, raw, "error")
	assert.NotContains(t, raw, "code")
	p, err := problem.Decode(bytes.NewReader(w.Body.Bytes()))
	require.NoError(t, err)
	assert.Equal(t, status, p.Status)
	assert.Equal(t, code, p.ErrorCode)
	assert.Equal(t, "/asyncapi", p.Instance)
	assert.NotEmpty(t, p.TraceID)
}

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
	assertDocsProblem(t, w, http.StatusUnauthorized, problem.TypeUnauthorized.Code)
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
	assertDocsProblem(t, w, http.StatusUnauthorized, problem.TypeUnauthorized.Code)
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
	assertDocsProblem(t, w, http.StatusNotFound, problem.TypeNotFound.Code)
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
	assertDocsProblem(t, w, http.StatusNotFound, problem.TypeNotFound.Code)
}
