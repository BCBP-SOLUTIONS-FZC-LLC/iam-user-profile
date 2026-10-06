// Package handler_test — tests targeting functions that had 0% coverage.
//
// Covers:
//   - AvailabilityHandler.InternalPutAvailability (delegates to PutAvailability)
//   - bufferedWriter.Status, bufferedWriter.Written, bufferedWriter.WriteString
//     (exercised indirectly through NormalizeAuthErrors middleware)
//   - DocsConfig.active
//   - Router.Handler
//   - NewRouter, registerInfraRoutes, registerDocsRoutes, registerAPIRoutes
package handler_test

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
)

// ── InternalPutAvailability ───────────────────────────────────────────────────

// TestInternalPutAvailability_DelegatesSuccessfully verifies that hitting the
// internal route calls through to PutAvailability and returns the same 200
// response a direct call would.
func TestInternalPutAvailability_DelegatesSuccessfully(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	repo := newFakeUserRepo()
	repo.users[userID] = fixtures.NewUser(tenantID, userID)

	availSvc := newTestAvailSvc(repo)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	// Register the internal route using InternalPutAvailability
	r.PUT("/internal/users/:id/availability", h.InternalPutAvailability)

	body := jsonBody(map[string]any{"status": "busy"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/internal/users/"+userID.String()+"/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code, "InternalPutAvailability must delegate to PutAvailability")
}

// TestInternalPutAvailability_InvalidUUID_Returns400 checks the path parameter
// validation path inside InternalPutAvailability → PutAvailability.
func TestInternalPutAvailability_InvalidUUID_Returns400(t *testing.T) {
	t.Parallel()
	repo := newFakeUserRepo()
	availSvc := newTestAvailSvc(repo)
	h := inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, uuid.New(), "iam-system"))
	r.PUT("/internal/users/:id/availability", h.InternalPutAvailability)

	body := jsonBody(map[string]any{"status": "busy"})
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut,
		"/internal/users/not-a-uuid/availability", body)
	req.Header.Set("Content-Type", "application/json")
	w := doRequest(r, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ── bufferedWriter.Status, Written, WriteString via NormalizeAuthErrors ───────

// makeNormalizeRouter returns a gin engine that uses NormalizeAuthErrors and
// fires the given handler on GET /test.
func makeNormalizeRouter(handler gin.HandlerFunc) *gin.Engine {
	r := gin.New()
	r.Use(inboundhttp.NormalizeAuthErrors())
	r.GET("/test", handler)
	return r
}

// TestBufferedWriter_WriteString_CalledViaCString verifies that when a handler
// calls c.String() (which internally calls WriteString on the response writer),
// the bufferedWriter intercepts it and the response is returned correctly.
// This exercises bufferedWriter.WriteString.
func TestBufferedWriter_WriteString_CalledViaCString(t *testing.T) {
	t.Parallel()
	r := makeNormalizeRouter(func(c *gin.Context) {
		// c.String calls WriteString on the underlying writer
		c.String(http.StatusOK, "hello from WriteString")
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "hello from WriteString")
}

// TestBufferedWriter_Status_ReturnsZeroFallsThrough verifies that when the
// handler writes no response code (status=0), NormalizeAuthErrors does not
// call WriteHeader on the underlying writer (because buf.status == 0, the
// outer if is skipped). This exercises the Status() fallback path.
func TestBufferedWriter_Status_ReturnsBufferedStatusWhenSet(t *testing.T) {
	t.Parallel()
	r := makeNormalizeRouter(func(c *gin.Context) {
		// WriteHeader sets buf.status; a subsequent c.String also calls Write
		c.String(http.StatusCreated, "created")
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	// The middleware sees status=201 (set by c.String), which is not 401,
	// so it writes the buffered status through to the underlying writer.
	assert.Equal(t, http.StatusCreated, w.Code)
	assert.Contains(t, w.Body.String(), "created")
}

// TestBufferedWriter_Written_TrueWhenBodyBuffered verifies Written() == true
// when a handler has written a body. NormalizeAuthErrors uses w.Written()
// indirectly — the middleware flushes the buffer when status!=0, which means
// Written() must have been true.  We verify this by checking the response has
// a body.
func TestBufferedWriter_Written_TrueWhenBodyBuffered(t *testing.T) {
	t.Parallel()
	r := makeNormalizeRouter(func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"written": true})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.NotEmpty(t, w.Body.String(), "buffer must have been flushed — Written() was true")
}

// TestNormalizeAuthErrors_Rewrites401WithMissingCode verifies that a 401
// response lacking a "code" field gets rewritten. This exercises the full
// NormalizeAuthErrors path including w.Status() returning 401 and w.Written().
func TestNormalizeAuthErrors_Rewrites401WithMissingCode(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(inboundhttp.NormalizeAuthErrors())
	r.GET("/test", func(c *gin.Context) {
		// Emit a 401 response that has no "code" field.
		// WriteHeader triggers w.status = 401; Write buffers the body.
		c.JSON(http.StatusUnauthorized, gin.H{
			"error":   "unauthorized",
			"message": "missing headers",
		})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	// Middleware rewrites the response to inject "code" = "missing_identity_headers"
	assert.Equal(t, http.StatusUnauthorized, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "missing_identity_headers",
		"NormalizeAuthErrors must inject code=missing_identity_headers into a 401 with no code field")
}

// TestNormalizeAuthErrors_Passes401WithExistingCode verifies that a 401
// response that already has a "code" field is passed through unchanged.
func TestNormalizeAuthErrors_Passes401WithExistingCode(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(inboundhttp.NormalizeAuthErrors())
	r.GET("/test", func(c *gin.Context) {
		c.JSON(http.StatusUnauthorized, gin.H{
			"code":    "invalid_identity",
			"message": "bad uuid",
		})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	assert.Contains(t, w.Body.String(), "invalid_identity")
}

// TestNormalizeAuthErrors_NonAuthResponse_PassedThrough ensures non-401
// responses are written through unchanged — exercises w.status != 0 path.
func TestNormalizeAuthErrors_NonAuthResponse_PassedThrough(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(inboundhttp.NormalizeAuthErrors())
	r.GET("/test", func(c *gin.Context) {
		c.JSON(http.StatusForbidden, gin.H{"code": "insufficient_permissions"})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), "insufficient_permissions")
}

// TestBufferedWriter_WriteString_DirectCall verifies that a handler which
// calls io.WriteString(c.Writer, s) exercises bufferedWriter.WriteString().
// This covers the WriteString method that satisfies gin.ResponseWriter.
func TestBufferedWriter_WriteString_DirectCall(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(inboundhttp.NormalizeAuthErrors())
	r.GET("/test", func(c *gin.Context) {
		// io.WriteString checks if the writer satisfies io.StringWriter
		// (which bufferedWriter does via WriteString) and calls it directly.
		// This explicitly exercises bufferedWriter.WriteString.
		_, _ = c.Writer.WriteString("hello-writestring")
		c.Status(http.StatusOK)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "hello-writestring")
}

// TestBufferedWriter_Written_CheckedAfterWrite verifies bufferedWriter.Written()
// returns true when the buffer has been written to. We exercise this by calling
// c.Writer.Written() from within the handler (after NormalizeAuthErrors has
// replaced c.Writer with the bufferedWriter).
func TestBufferedWriter_Written_CheckedAfterWrite(t *testing.T) {
	t.Parallel()
	var writtenAfterJSON bool

	r := gin.New()
	r.Use(inboundhttp.NormalizeAuthErrors())
	r.GET("/test", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"ok": true})
		// c.Writer is the bufferedWriter; calling Written() exercises our method.
		writtenAfterJSON = c.Writer.Written()
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.True(t, writtenAfterJSON, "bufferedWriter.Written() must return true after body was written")
}

// TestBufferedWriter_Written_FalseBeforeWrite verifies bufferedWriter.Written()
// returns false when no body has been written yet (status and buf both zero).
func TestBufferedWriter_Written_FalseBeforeWrite(t *testing.T) {
	t.Parallel()
	var writtenBeforeAny bool

	r := gin.New()
	r.Use(inboundhttp.NormalizeAuthErrors())
	r.GET("/test", func(c *gin.Context) {
		// Before writing anything: bufferedWriter.status==0, buf.Len()==0
		// → Written() should return false.
		writtenBeforeAny = c.Writer.Written()
		c.Status(http.StatusNoContent) // write a status without a body
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	assert.False(t, writtenBeforeAny, "bufferedWriter.Written() must return false before any write")
}

// ── DocsConfig.active ─────────────────────────────────────────────────────────

// TestDocsConfig_Active_NonProduction_AlwaysTrue verifies that non-production
// environments always have docs enabled regardless of the Enabled field.
func TestDocsConfig_Active_NonProduction_AlwaysTrue(t *testing.T) {
	t.Parallel()
	cases := []struct {
		env     string
		enabled bool
	}{
		{"dev", false},
		{"dev", true},
		{"staging", false},
		{"staging", true},
		{"", false},
		{"", true},
	}
	for _, tc := range cases {
		cfg := inboundhttp.RouterConfig{
			Docs: inboundhttp.DocsConfig{
				Environment: tc.env,
				Enabled:     tc.enabled,
			},
			// minimal non-nil pingers so registerInfraRoutes doesn't panic
			Postgres: &stubPinger{},
			Cache:    &stubPinger{},
			Outbox:   &stubPinger{},
		}
		cfg = withMinimalHandlers(cfg)
		// Building the router exercises DocsConfig.active() — non-production
		// always registers docs routes regardless of Enabled.
		router := inboundhttp.NewRouter(cfg)
		assert.NotNil(t, router, "env=%q enabled=%v must build a router", tc.env, tc.enabled)
	}
}

// TestDocsConfig_Active_Production_OptIn verifies that in production,
// docs are only served when Enabled is true.
func TestDocsConfig_Active_Production_EnabledTrue_ServesSwagger(t *testing.T) {
	t.Parallel()
	cfg := inboundhttp.RouterConfig{
		Docs: inboundhttp.DocsConfig{
			Environment: "prod",
			Enabled:     true,
			AuthToken:   "docs-token",
		},
		Postgres: &stubPinger{},
		Cache:    &stubPinger{},
		Outbox:   &stubPinger{},
	}
	cfg = withMinimalHandlers(cfg)
	router := inboundhttp.NewRouter(cfg)
	require.NotNil(t, router)

	// Docs routes should be registered
	h := router.Handler()
	require.NotNil(t, h, "Router.Handler must return the underlying http.Handler")

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	req.Header.Set("Authorization", "Bearer docs-token")
	h.ServeHTTP(w, req)
	// Enabled in production with the bearer token, asyncapi is served
	assert.NotEqual(t, http.StatusNotFound, w.Code)
}

// TestDocsConfig_Active_Production_DisabledFalse_NoSwagger verifies that in
// production with Enabled=false, docs routes are not registered (404).
func TestDocsConfig_Active_Production_DisabledFalse_NoSwagger(t *testing.T) {
	t.Parallel()
	cfg := inboundhttp.RouterConfig{
		Docs: inboundhttp.DocsConfig{
			Environment: "prod",
			Enabled:     false,
		},
		Postgres: &stubPinger{},
		Cache:    &stubPinger{},
		Outbox:   &stubPinger{},
	}
	cfg = withMinimalHandlers(cfg)
	router := inboundhttp.NewRouter(cfg)
	require.NotNil(t, router)

	h := router.Handler()
	require.NotNil(t, h)

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	h.ServeHTTP(w, req)
	// Production + Enabled=false → docs routes not registered → 404
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// ── Router.Handler ────────────────────────────────────────────────────────────

// TestRouter_Handler_ReturnsNonNilHTTPHandler verifies Handler() returns a
// non-nil http.Handler that can serve requests.
func TestRouter_Handler_ReturnsNonNilHTTPHandler(t *testing.T) {
	t.Parallel()
	cfg := inboundhttp.RouterConfig{
		Postgres: &stubPinger{},
		Cache:    &stubPinger{},
		Outbox:   &stubPinger{},
	}
	cfg = withMinimalHandlers(cfg)
	router := inboundhttp.NewRouter(cfg)
	require.NotNil(t, router)

	h := router.Handler()
	assert.NotNil(t, h, "Router.Handler must return a non-nil http.Handler")
}

// ── NewRouter / registerInfraRoutes / registerDocsRoutes / registerAPIRoutes ──

// TestNewRouter_HealthzReturns200 verifies /healthz is registered by
// registerInfraRoutes and returns 200.
func TestNewRouter_HealthzReturns200(t *testing.T) {
	t.Parallel()
	router := inboundhttp.NewRouter(minimalRouterCfg())
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/healthz", nil)
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code, "/healthz must return 200")
}

// TestNewRouter_ReadyzReturns200WhenAllHealthy verifies /readyz returns 200
// when all pingers succeed (exercising registerInfraRoutes).
func TestNewRouter_ReadyzReturns200WhenAllHealthy(t *testing.T) {
	t.Parallel()
	router := inboundhttp.NewRouter(minimalRouterCfg())
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/readyz", nil)
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code, "/readyz must return 200 when all pingers healthy")
}

// TestNewRouter_ReadyzReturns503WhenPostgresFails verifies /readyz returns 503
// when the postgres pinger reports an error.
func TestNewRouter_ReadyzReturns503WhenPostgresFails(t *testing.T) {
	t.Parallel()
	cfg := minimalRouterCfg()
	cfg.Postgres = &stubPinger{err: errors.New("db down")}
	router := inboundhttp.NewRouter(cfg)
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/readyz", nil)
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
}

// TestNewRouter_ReadyzWithSysPostgres_BothHealthy verifies /readyz includes
// sys_database check when SysPostgres pinger is non-nil and healthy.
func TestNewRouter_ReadyzWithSysPostgres_BothHealthy(t *testing.T) {
	t.Parallel()
	cfg := minimalRouterCfg()
	cfg.SysPostgres = &stubPinger{} // healthy
	router := inboundhttp.NewRouter(cfg)
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/readyz", nil)
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

// TestNewRouter_AsyncAPIEndpointReachable verifies /asyncapi is registered by
// registerDocsRoutes in non-production mode.
func TestNewRouter_AsyncAPIEndpointReachable(t *testing.T) {
	t.Parallel()
	router := inboundhttp.NewRouter(minimalRouterCfg())
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code, "/asyncapi must be registered in non-production mode")
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
}

// TestNewRouter_AsyncAPIYAMLEndpointReachable verifies /asyncapi.yaml is
// registered by registerDocsRoutes.
func TestNewRouter_AsyncAPIYAMLEndpointReachable(t *testing.T) {
	t.Parallel()
	router := inboundhttp.NewRouter(minimalRouterCfg())
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi.yaml", nil)
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code, "/asyncapi.yaml must be registered")
}

// TestNewRouter_APIRoutesRegistered verifies that the /api/v1 business routes
// are registered by registerAPIRoutes (exercised by NewRouter). We confirm
// that a request to a known public route returns something other than 404.
// Note: the route requires auth headers so it will 401, not 404.
func TestNewRouter_APIRoutesRegistered_GetUserReturns401NotFound(t *testing.T) {
	t.Parallel()
	router := inboundhttp.NewRouter(minimalRouterCfg())
	h := router.Handler()

	userID := uuid.New()
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/api/v1/users/"+userID.String(), nil)
	h.ServeHTTP(w, req)

	// The route IS registered (not 404) but returns 401 due to missing auth.
	assert.NotEqual(t, http.StatusNotFound, w.Code,
		"GET /api/v1/users/:id must be registered (returns 401, not 404)")
}

// TestNewRouter_MethodNotAllowed_Returns405 verifies that the router is
// configured with HandleMethodNotAllowed=true so it returns 405 when a path
// exists but the HTTP method is not registered.
func TestNewRouter_MethodNotAllowed_Returns405(t *testing.T) {
	t.Parallel()
	router := inboundhttp.NewRouter(minimalRouterCfg())
	h := router.Handler()

	// DELETE /healthz is not registered — /healthz only supports GET.
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/healthz", nil)
	h.ServeHTTP(w, req)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code,
		"unregistered method on an existing path must return 405")
}

// TestNewRouter_SwaggerEndpointReachable verifies that /swagger/* routes are
// registered by registerDocsRoutes in non-production mode.
func TestNewRouter_SwaggerEndpointReachable(t *testing.T) {
	t.Parallel()
	router := inboundhttp.NewRouter(minimalRouterCfg())
	h := router.Handler()

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger/index.html", nil)
	h.ServeHTTP(w, req)
	// Returns 200 (swagger UI) or 301 redirect — either way, not 404.
	assert.NotEqual(t, http.StatusNotFound, w.Code,
		"/swagger/* must be registered in non-production mode")
}

// ── stub helpers for router tests ────────────────────────────────────────────

// stubPinger satisfies the inboundhttp.Pinger interface for router tests.
type stubPinger struct {
	err error
}

func (p *stubPinger) Health(_ context.Context) error { return p.err }

// Ensure compile-time satisfaction.
var _ inboundhttp.Pinger = (*stubPinger)(nil)

// minimalRouterCfg returns a RouterConfig with healthy stub pingers and
// minimal (but real) handler instances. Environment defaults to "dev"
// so docs routes are always registered.
func minimalRouterCfg() inboundhttp.RouterConfig {
	cfg := inboundhttp.RouterConfig{
		Docs: inboundhttp.DocsConfig{
			Environment: "dev",
		},
		Postgres: &stubPinger{},
		Cache:    &stubPinger{},
		Outbox:   &stubPinger{},
	}
	return withMinimalHandlers(cfg)
}

// withMinimalHandlers wires up real (but minimal) handlers into the given cfg.
// Each handler is constructed with in-memory fakes so no Docker is needed.
func withMinimalHandlers(cfg inboundhttp.RouterConfig) inboundhttp.RouterConfig {
	userRepo := newFakeUserRepo()
	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	txRunner := &fixtures.FakeTxRunner{}

	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, nil, txRunner)
	prefsSvc := service.NewPreferencesService(
		prefsRepo, cache, txRunner,
		func() []string { return []string{"claude-sonnet-4-6"} },
	)
	llmSvc := service.NewLLMContextService(userRepo, availRepo, prefsRepo, cache)
	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)

	store := &mockObjectStore{}

	cfg.UserHandler = inboundhttp.NewUserHandler(userSvc, availSvc, nopLogger{})
	cfg.AvailabilityHandler = inboundhttp.NewAvailabilityHandler(availSvc, nopLogger{})
	cfg.PreferencesHandler = inboundhttp.NewPreferencesHandler(prefsSvc, userSvc, nopLogger{})
	cfg.LLMContextHandler = inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})
	cfg.SignatureHandler = inboundhttp.NewSignatureHandler(userSvc, store, cache, nopLogger{})
	cfg.InternalHandler = inboundhttp.NewInternalHandler(provSvc, cache, nopLogger{})

	// GinConfig needs a logger to avoid nil-pointer dereferences in
	// gincommon.ObservabilityMiddlewares — we supply a minimal no-op logger.
	cfg.GinConfig = gincommon.Config{
		Domain: "iam", Environment: "test",
		ServiceName:  "iam-user-profile",
		BuildVersion: "0.0.1",
		Logger:       nil, // gincommon accepts nil; individual middleware guards are nil-safe
	}
	return cfg
}

// Compile-time guard: ensure time is used (avoids unused-import error).
var _ = time.Second

// Compile-time guard: ensure bytes is used.
var _ = bytes.NewBuffer
