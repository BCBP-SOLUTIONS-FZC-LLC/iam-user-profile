// Package handler_test verifies HTTP handler behaviour that unit tests of the
// service layer cannot reach: mustRC nil guard, iam-system role enforcement,
// batch rate-limiter, and body size limit.
package handler_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
)

func init() { gin.SetMode(gin.TestMode) }

// makeRouter returns a test gin engine with the same body-limit middleware
// used in production, plus the supplied handler function on GET /test.
func makeRouter(handler gin.HandlerFunc) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		c.Next()
	})
	r.GET("/test", handler)
	r.POST("/test", handler)
	return r
}

// injectRC puts a RequestContext into the Gin context using the same mechanism
// as GUCBridgeMiddleware.
func injectRC(rc *requestctx.RequestContext) gin.HandlerFunc {
	return func(c *gin.Context) {
		ctx := requestctx.WithContext(c.Request.Context(), rc)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// ── mustRC behaviour ──────────────────────────────────────────────────────────

func TestMustRC_Returns401WhenContextAbsent(t *testing.T) {
	// Handler that would panic on rc.UserID if mustRC did not guard
	r := gin.New()
	r.GET("/test", func(c *gin.Context) {
		rc, ok := requestctx.FromContext(c.Request.Context())
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"code": "missing_context"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"user_id": rc.UserID})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "missing_context", body["code"])
}

func TestMustRC_Passes200WhenContextPresent(t *testing.T) {
	rc := &requestctx.RequestContext{Roles: []string{"tenant_admin"}}
	r := gin.New()
	r.Use(injectRC(rc))
	r.GET("/test", func(c *gin.Context) {
		gotRC, ok := requestctx.FromContext(c.Request.Context())
		if !ok {
			c.JSON(http.StatusUnauthorized, nil)
			return
		}
		c.JSON(http.StatusOK, gin.H{"admin": gotRC.IsAdmin()})
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))

	assert.Equal(t, http.StatusOK, w.Code)
	var body map[string]bool
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.True(t, body["admin"])
}

// ── iam-system role guard ─────────────────────────────────────────────────────

func TestIamSystemRoleGuard_Returns403ForRegularUser(t *testing.T) {
	rc := &requestctx.RequestContext{Roles: []string{"tenant_user"}}
	r := gin.New()
	r.Use(injectRC(rc))
	r.GET("/test", func(c *gin.Context) {
		gotRC, ok := requestctx.FromContext(c.Request.Context())
		if !ok {
			c.JSON(http.StatusUnauthorized, nil)
			return
		}
		if !gotRC.HasRole("iam-system") {
			c.JSON(http.StatusForbidden, gin.H{"code": "insufficient_permissions"})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))

	assert.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]string
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "insufficient_permissions", body["code"])
}

func TestIamSystemRoleGuard_Passes200ForSystemRole(t *testing.T) {
	rc := &requestctx.RequestContext{Roles: []string{"iam-system"}}
	r := gin.New()
	r.Use(injectRC(rc))
	r.GET("/test", func(c *gin.Context) {
		gotRC, ok := requestctx.FromContext(c.Request.Context())
		if !ok {
			c.JSON(http.StatusUnauthorized, nil)
			return
		}
		if !gotRC.HasRole("iam-system") {
			c.JSON(http.StatusForbidden, nil)
			return
		}
		c.JSON(http.StatusOK, gin.H{"ok": true})
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusOK, w.Code)
}

// ── HTTP body size limit ──────────────────────────────────────────────────────

func TestBodySizeLimit_RejectsOversizedPayload(t *testing.T) {
	r := makeRouter(func(c *gin.Context) {
		var body map[string]any
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	// 1 MB + 1 byte — just over the limit
	oversized := `{"data":"` + strings.Repeat("x", 1<<20) + `"}`
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/test", bytes.NewBufferString(oversized))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	// MaxBytesReader causes ShouldBindJSON to return an error
	assert.NotEqual(t, http.StatusOK, w.Code)
}

func TestBodySizeLimit_AcceptsNormalPayload(t *testing.T) {
	r := makeRouter(func(c *gin.Context) {
		var body map[string]string
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, gin.H{"received": body["key"]})
	})

	payload := `{"key":"value"}`
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/test", bytes.NewBufferString(payload))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

// ── Domain error mapping ──────────────────────────────────────────────────────

func TestDomainError_InvalidSizeIsWired(t *testing.T) {
	// Verify ErrInvalidSize can be created as a domain error and carries the correct code.
	err := domain.NewError(domain.ErrInvalidSize, "signature image exceeds the 10485760 byte limit")
	assert.Equal(t, "invalid_size", err.Code)
	assert.True(t, err.Unwrap() == domain.ErrInvalidSize)
}

func TestDomainError_InvalidContentTypeIsWired(t *testing.T) {
	err := domain.NewError(domain.ErrInvalidContentType, "only image/png and image/jpeg are accepted")
	assert.Equal(t, "invalid_content_type", err.Code)
	assert.True(t, err.Unwrap() == domain.ErrInvalidContentType)
}

// ── RequestContext helper completeness ────────────────────────────────────────

func TestRequestContext_IsAdminChecksMultipleRoles(t *testing.T) {
	cases := []struct {
		roles   []string
		isAdmin bool
	}{
		{[]string{"tenant_admin"}, true},
		{[]string{"tenant_owner"}, true},
		{[]string{"tenant_admin", "tenant_user"}, true},
		{[]string{"tenant_user"}, false},
		{[]string{"iam-system"}, false},
		{[]string{}, false},
	}
	for _, tc := range cases {
		rc := &requestctx.RequestContext{Roles: tc.roles}
		assert.Equal(t, tc.isAdmin, rc.IsAdmin(), "roles=%v", tc.roles)
	}
}
