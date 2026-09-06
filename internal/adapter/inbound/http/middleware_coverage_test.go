package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Covers the GET / DELETE branch of RequireJSONContentType — the method
// switch falls through to `default: c.Next(); return` and no Content-Type
// check runs.
func TestRequireJSONContentType_GET_PassesThrough(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequireJSONContentType())
	r.GET("/ping", func(c *gin.Context) { c.String(http.StatusOK, "pong") })

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/ping", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "pong", w.Body.String())
}

// Covers the ContentLength==0 early-return: an empty POST body is treated as
// a no-payload request and the Content-Type is not enforced.
func TestRequireJSONContentType_EmptyBody_PassesThrough(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequireJSONContentType())
	r.POST("/noop", func(c *gin.Context) { c.Status(http.StatusOK) })

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/noop", nil)
	// ContentLength defaults to 0 with a nil body — the branch we need.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
}

// Covers the JSON happy-path — Content-Type matches, request proceeds.
func TestRequireJSONContentType_ValidJSON_PassesThrough(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequireJSONContentType())
	r.POST("/echo", func(c *gin.Context) { c.Status(http.StatusOK) })

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/echo", bytes.NewReader([]byte(`{}`)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
}

// Covers errorLogFields with a Gin context that has NO RequestContext — the
// user_id / tenant_id branch is skipped. Also exercises the no-valid-span
// branch (no OTel exporter wired in the test).
func TestErrorLogFields_NoRequestContext_SkipsUserAndTenant(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", nil)

	fields := errorLogFields(c, errors.New("boom"), "internal_error", http.StatusInternalServerError)

	assert.Equal(t, "boom", fields["error"])
	assert.Equal(t, "internal_error", fields["code"])
	assert.Equal(t, http.StatusInternalServerError, fields["status"])
	_, hasUser := fields["user_id"]
	_, hasTenant := fields["tenant_id"]
	assert.False(t, hasUser, "no RC → no user_id field")
	assert.False(t, hasTenant, "no RC → no tenant_id field")
}

// Covers errorLogFields WITH a RequestContext so the user_id + tenant_id
// branch of the if-ok block is exercised.
func TestErrorLogFields_WithRequestContext_IncludesIDs(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	tenantID, userID := uuid.New(), uuid.New()
	rc := &requestctx.RequestContext{UserID: userID, TenantID: tenantID}
	ctx := requestctx.WithContext(context.Background(), rc)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(ctx, http.MethodPost, "/x", nil)

	fields := errorLogFields(c, errors.New("boom"), "user_not_found", http.StatusNotFound)
	assert.Equal(t, userID.String(), fields["user_id"])
	assert.Equal(t, tenantID.String(), fields["tenant_id"])
}

// ── NormalizeAuthErrors ───────────────────────────────────────────────────────

// 401 from gincommon carries {error, status, trace_id, request_id} with no
// "code" field. NormalizeAuthErrors injects code=missing_identity_headers so
// the response shape matches every other error path in this service.
func TestNormalizeAuthErrors_InjectsCodeField_On401(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(NormalizeAuthErrors())
	r.GET("/protected", func(c *gin.Context) {
		c.JSON(http.StatusUnauthorized, map[string]any{
			"error":      "missing X-User-ID",
			"status":     401,
			"trace_id":   "abc",
			"request_id": "req-1",
		})
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/protected", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusUnauthorized, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "missing_identity_headers", body["code"], "NormalizeAuthErrors must inject code field on 401")
	assert.Equal(t, "missing_identity_headers", body["error"])
}

// Non-401 responses pass through unchanged.
func TestNormalizeAuthErrors_PassesThrough_Non401(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(NormalizeAuthErrors())
	r.GET("/ok", func(c *gin.Context) {
		c.JSON(http.StatusOK, map[string]any{"result": "ok"})
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/ok", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "ok", body["result"])
	_, hasCode := body["code"]
	assert.False(t, hasCode, "must not inject code on non-401")
}

// If the 401 body already has a "code" field (e.g. from RequireSystemRole),
// NormalizeAuthErrors must leave it untouched.
func TestNormalizeAuthErrors_PassesThrough_AlreadyHasCode(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(NormalizeAuthErrors())
	r.GET("/forbidden", func(c *gin.Context) {
		c.JSON(http.StatusUnauthorized, map[string]any{
			"code":    "insufficient_permissions",
			"message": "iam-system role required",
		})
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/forbidden", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusUnauthorized, w.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.Equal(t, "insufficient_permissions", body["code"], "existing code must not be overwritten")
}
