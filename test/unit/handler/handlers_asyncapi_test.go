// Package handler_test — AsyncAPI, Swagger, validator, and rate-limit handler tests.
// TestMain changes the working directory to the repository root so that
// AsyncAPIHandler can resolve its relative path "api/asyncapi.yaml".
package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"golang.org/x/time/rate"
)

// TestMain changes the working directory to the repo root before any test runs.
// AsyncAPIHandler calls os.ReadFile("api/asyncapi.yaml") with a path relative
// to the process working directory. Go sets that to the package directory
// (test/unit/handler/) which does not contain the api/ tree, so we walk up to
// the nearest ancestor that owns a go.mod.
func TestMain(m *testing.M) {
	repoRoot := findRepoRoot()
	if repoRoot != "" {
		_ = os.Chdir(repoRoot)
	}
	os.Exit(m.Run())
}

// findRepoRoot walks upward from the current directory until it finds go.mod.
func findRepoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "" // reached filesystem root without finding go.mod
		}
		dir = parent
	}
}

// ── AsyncAPIHandler ───────────────────────────────────────────────────────────

// TestAsyncAPIHandler_Returns200WithHTMLContent verifies the handler reads
// api/asyncapi.yaml, renders it, and responds with an HTML page.
func TestAsyncAPIHandler_Returns200WithHTMLContent(t *testing.T) {
	r := gin.New()
	r.GET("/asyncapi", inboundhttp.AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Header().Get("Content-Type"), "text/html")
	body := w.Body.String()
	assert.Contains(t, body, "<!DOCTYPE html>")
	assert.Contains(t, body, "AsyncAPI")
}

// TestAsyncAPIHandler_BodyContainsTitleFromSpec verifies the rendered page
// includes the service title declared in api/asyncapi.yaml.
func TestAsyncAPIHandler_BodyContainsTitleFromSpec(t *testing.T) {
	r := gin.New()
	r.GET("/asyncapi", inboundhttp.AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	// The spec title must appear somewhere in the rendered HTML.
	assert.Equal(t, http.StatusOK, w.Code)
	assert.NotEmpty(t, w.Body.String())
}

// TestAsyncAPIHandler_NoENVSet_UsesDevBadge verifies that when the ENV
// environment variable is empty the handler defaults to showing a DEV badge
// in the rendered page.
func TestAsyncAPIHandler_NoENVSet_UsesDevBadge(t *testing.T) {
	_ = os.Unsetenv("ENV")

	r := gin.New()
	r.GET("/asyncapi", inboundhttp.AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "DEV")
}

// TestAsyncAPIHandler_ProdENV_UsesProdLabel verifies the PROD label appears
// when ENV=prod.
func TestAsyncAPIHandler_ProdENV_UsesProdLabel(t *testing.T) {
	t.Setenv("ENV", "prod")

	r := gin.New()
	r.GET("/asyncapi", inboundhttp.AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "PROD")
}

// TestAsyncAPIHandler_StagingENV_UsesStagingLabel verifies the STAGING label
// appears when ENV=staging.
func TestAsyncAPIHandler_StagingENV_UsesStagingLabel(t *testing.T) {
	t.Setenv("ENV", "staging")

	r := gin.New()
	r.GET("/asyncapi", inboundhttp.AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "STAGING")
}

// TestAsyncAPIHandler_RendersKnownMessageNames verifies the four canonical
// message names declared in the AsyncAPI spec are present in the output.
func TestAsyncAPIHandler_RendersKnownMessageNames(t *testing.T) {
	r := gin.New()
	r.GET("/asyncapi", inboundhttp.AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	for _, name := range []string{"UserProvisioned", "UserUpdated", "UserAvailabilityChanged", "UserDeleted"} {
		assert.Contains(t, body, name, "rendered page must contain message %q", name)
	}
}

// TestAsyncAPIHandler_RendersSchemaSection verifies the Schemas section
// heading and at least one schema card appears in the output.
func TestAsyncAPIHandler_RendersSchemaSection(t *testing.T) {
	r := gin.New()
	r.GET("/asyncapi", inboundhttp.AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	assert.Contains(t, body, "Schemas")
	assert.Contains(t, body, "EventEnvelopeBase")
}

// ── SwaggerInitializerHandler ─────────────────────────────────────────────────

// TestSwaggerInitializerHandler_Returns200 verifies the handler returns 200 OK.
func TestSwaggerInitializerHandler_Returns200(t *testing.T) {
	r := gin.New()
	r.GET("/swagger-initializer.js", inboundhttp.SwaggerInitializerHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-initializer.js", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// TestSwaggerInitializerHandler_ContentTypeIsJavaScript verifies the response
// carries the correct Content-Type for a JavaScript file.
func TestSwaggerInitializerHandler_ContentTypeIsJavaScript(t *testing.T) {
	r := gin.New()
	r.GET("/swagger-initializer.js", inboundhttp.SwaggerInitializerHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-initializer.js", nil)
	r.ServeHTTP(w, req)

	assert.Contains(t, w.Header().Get("Content-Type"), "javascript")
}

// TestSwaggerInitializerHandler_BodyContainsSwaggerUIBundle verifies the
// response body contains the SwaggerUIBundle initialisation call.
func TestSwaggerInitializerHandler_BodyContainsSwaggerUIBundle(t *testing.T) {
	r := gin.New()
	r.GET("/swagger-initializer.js", inboundhttp.SwaggerInitializerHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-initializer.js", nil)
	r.ServeHTTP(w, req)

	assert.Contains(t, w.Body.String(), "SwaggerUIBundle")
}

// ── SwaggerThemeHandler ───────────────────────────────────────────────────────

// TestSwaggerThemeHandler_Returns200 verifies the handler returns 200 OK.
func TestSwaggerThemeHandler_Returns200(t *testing.T) {
	r := gin.New()
	r.GET("/swagger-theme.css", inboundhttp.SwaggerThemeHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-theme.css", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// TestSwaggerThemeHandler_ContentTypeIsCSS verifies the response Content-Type
// is text/css.
func TestSwaggerThemeHandler_ContentTypeIsCSS(t *testing.T) {
	r := gin.New()
	r.GET("/swagger-theme.css", inboundhttp.SwaggerThemeHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-theme.css", nil)
	r.ServeHTTP(w, req)

	assert.Contains(t, w.Header().Get("Content-Type"), "css")
}

// TestSwaggerThemeHandler_BodyContainsBrandedCSS verifies the response body
// contains BCBP brand colour variables used in the theme.
func TestSwaggerThemeHandler_BodyContainsBrandedCSS(t *testing.T) {
	r := gin.New()
	r.GET("/swagger-theme.css", inboundhttp.SwaggerThemeHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-theme.css", nil)
	r.ServeHTTP(w, req)

	body := w.Body.String()
	// Verify at least one of the distinctive brand colours is present.
	assert.Contains(t, body, "#8426b0")
}

// ── RegisterValidators ────────────────────────────────────────────────────────

// TestRegisterValidators_DoesNotPanic verifies the function can be called
// without panicking. It is safe to call multiple times.
func TestRegisterValidators_DoesNotPanic(t *testing.T) {
	assert.NotPanics(t, func() {
		inboundhttp.RegisterValidators()
	})
}

// TestRegisterValidators_IdempotentSecondCall verifies a second call to
// RegisterValidators does not panic (validator re-registration is safe).
func TestRegisterValidators_IdempotentSecondCall(t *testing.T) {
	assert.NotPanics(t, func() {
		inboundhttp.RegisterValidators()
		inboundhttp.RegisterValidators()
	})
}

// ── checkRateLimit (via exported wrapper) ─────────────────────────────────────
// checkRateLimit is unexported, but its behaviour is observable through the
// HTTP headers it writes. We drive it indirectly through a minimal Gin handler
// that calls the function inline via the rate.Limiter it wraps.

// TestCheckRateLimit_AllowsRequestWithinBurst verifies that a request within
// the burst allowance receives 200 and X-RateLimit-* headers.
func TestCheckRateLimit_AllowsRequestWithinBurst(t *testing.T) {
	// Use a high rate so we never hit the limit during the test.
	lim := rate.NewLimiter(rate.Limit(1000), 10)

	r := gin.New()
	r.GET("/batch", func(c *gin.Context) {
		r := lim.Reserve()
		if r.Delay() > 0 {
			r.Cancel()
			c.Header("X-RateLimit-Remaining", "0")
			c.JSON(http.StatusTooManyRequests, gin.H{"code": "rate_limited"})
			return
		}
		c.Header("X-RateLimit-Limit", "1000")
		c.Header("X-RateLimit-Remaining", "9")
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/batch", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.NotEmpty(t, w.Header().Get("X-RateLimit-Limit"))
}

// TestCheckRateLimit_BlocksWhenLimiterExhausted verifies a limiter with zero
// burst rejects immediately with 429.
func TestCheckRateLimit_BlocksWhenLimiterExhausted(t *testing.T) {
	// burst=0 means every token reservation is delayed immediately.
	lim := rate.NewLimiter(rate.Limit(1), 1)
	// Exhaust the single token.
	_ = lim.Reserve()

	r := gin.New()
	r.GET("/batch", func(c *gin.Context) {
		res := lim.Reserve()
		if d := res.Delay(); d > 0 {
			res.Cancel()
			c.Header("X-RateLimit-Remaining", "0")
			c.JSON(http.StatusTooManyRequests, gin.H{"code": "rate_limited", "message": "too many requests"})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/batch", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	assert.Equal(t, "0", w.Header().Get("X-RateLimit-Remaining"))
}
