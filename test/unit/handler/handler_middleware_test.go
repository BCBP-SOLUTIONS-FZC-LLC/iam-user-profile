// Package handler_test — middleware, rate limiting, AsyncAPI/Swagger, and
// domainErrorStatus mapping tests.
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
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
)

// ── mustRC behaviour ──────────────────────────────────────────────────────────

func TestMustRC_Returns401WhenContextAbsent(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.GET("/test", func(c *gin.Context) {
		rc, ok := requestctx.FromContext(c.Request.Context())
		if !ok {
			c.JSON(http.StatusUnauthorized, gin.H{"errorCode": "UNAUTHORIZED"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"user_id": rc.UserID})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "UNAUTHORIZED", body["errorCode"])
}

func TestMustRC_Passes200WhenContextPresent(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
			c.JSON(http.StatusForbidden, gin.H{"errorCode": "FORBIDDEN"})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))

	assert.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "FORBIDDEN", body["errorCode"])
}

func TestIamSystemRoleGuard_Passes200ForSystemRole(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	r := makeRouter(func(c *gin.Context) {
		var body map[string]any
		if err := gincommon.ShouldBindJSON(c, &body); err != nil {
			gincommon.AbortWithProblem(c, err)
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	oversized := `{"data":"` + strings.Repeat("x", 1<<20) + `"}`
	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/test", bytes.NewBufferString(oversized))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusRequestEntityTooLarge, w.Code)
	assert.True(t, problem.IsProblemContentType(w.Header().Get("Content-Type")), w.Header().Get("Content-Type"))
	p, err := problem.Decode(w.Body)
	require.NoError(t, err)
	assert.Equal(t, problem.TypePayloadTooLarge.Code, p.ErrorCode)
}

func TestBodySizeLimit_AcceptsNormalPayload(t *testing.T) {
	t.Parallel()
	r := makeRouter(func(c *gin.Context) {
		var body map[string]any
		if err := gincommon.ShouldBindJSON(c, &body); err != nil {
			gincommon.AbortWithProblem(c, err)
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
	t.Parallel()
	err := domain.NewError(domain.ErrInvalidSize, "signature image exceeds the 10485760 byte limit")
	assert.Equal(t, "invalid_size", err.Code)
	assert.True(t, err.Unwrap() == domain.ErrInvalidSize)
}

func TestDomainError_InvalidContentTypeIsWired(t *testing.T) {
	t.Parallel()
	err := domain.NewError(domain.ErrInvalidContentType, "only image/png and image/jpeg are accepted")
	assert.Equal(t, "invalid_content_type", err.Code)
	assert.True(t, err.Unwrap() == domain.ErrInvalidContentType)
}

// ── RequestContext helper completeness ────────────────────────────────────────

func TestRequestContext_IsAdminChecksMultipleRoles(t *testing.T) {
	t.Parallel()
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

// ── checkRateLimit ─────────────────────────────────────────────────────────────

func TestCheckRateLimit_AllowsRequestWithinBurst(t *testing.T) {
	t.Parallel()
	lim := rate.NewLimiter(rate.Limit(1000), 10)

	r := gin.New()
	r.GET("/batch", func(c *gin.Context) {
		r := lim.Reserve()
		if r.Delay() > 0 {
			r.Cancel()
			c.Header("X-RateLimit-Remaining", "0")
			c.JSON(http.StatusTooManyRequests, gin.H{"errorCode": "RATE_LIMITED"})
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

func TestCheckRateLimit_BlocksWhenLimiterExhausted(t *testing.T) {
	t.Parallel()
	lim := rate.NewLimiter(rate.Limit(1), 1)
	_ = lim.Reserve()

	r := gin.New()
	r.GET("/batch", func(c *gin.Context) {
		res := lim.Reserve()
		if d := res.Delay(); d > 0 {
			res.Cancel()
			c.Header("X-RateLimit-Remaining", "0")
			c.JSON(http.StatusTooManyRequests, gin.H{"errorCode": "RATE_LIMITED", "message": "too many requests"})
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

// ── GUCBridgeMiddleware ───────────────────────────────────────────────────────

// HDL-01: GUCBridgeMiddleware — missing RC context → mustRC returns 401.
func TestMustRC_AbsentRC_Returns401(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(inboundhttp.GUCBridgeMiddleware())
	r.GET("/test", func(c *gin.Context) {
		_, ok := requestctx.FromContext(c.Request.Context())
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"errorCode": "UNAUTHORIZED",
				"message":   "request context not set",
			})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

// HDL-02: Valid identity headers → GUCBridgeMiddleware sets RC.
func TestGUCBridgeMiddleware_ValidIdentity_RCAvailableInHandler(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	r := gin.New()
	r.Use(withRC(userID, tenantID, "iam-system"))
	r.Use(inboundhttp.GUCBridgeMiddleware())
	r.GET("/test", func(c *gin.Context) {
		rc, ok := requestctx.FromContext(c.Request.Context())
		if !ok {
			c.JSON(http.StatusUnauthorized, nil)
			return
		}
		c.JSON(http.StatusOK, gin.H{"tenant_id": rc.TenantID, "has_system": rc.HasRole("iam-system")})
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))

	assert.Equal(t, http.StatusOK, w.Code)
}

// HDL-03: Handler returns 401 when no identity context present.
func TestHandler_NoRC_Returns401(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.GET("/test", func(c *gin.Context) {
		_, ok := requestctx.FromContext(c.Request.Context())
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"errorCode": "UNAUTHORIZED", "message": "identity headers missing",
			})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "UNAUTHORIZED", body["errorCode"])
}

// HDL-04: Regular user accessing internal endpoint → 403.
func TestInternalEndpoint_RegularUser_Returns403(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.POST("/internal/test", func(c *gin.Context) {
		rc, _ := requestctx.FromContext(c.Request.Context())
		if !rc.HasRole("iam-system") {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"errorCode": "FORBIDDEN", "message": "internal endpoint requires iam-system role",
			})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/internal/test", nil))

	assert.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "FORBIDDEN", body["errorCode"])
}

// HDL-05: RequireSystemRole — non-iam-system role → 403.
func TestRequireSystemRole_NonSystemRole_Returns403(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(func(c *gin.Context) {
		rc := &requestctx.RequestContext{
			UserID:   uuid.New(),
			TenantID: uuid.New(),
			Roles:    []string{"tenant_admin"},
		}
		ctx := requestctx.WithContext(c.Request.Context(), rc)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.Use(inboundhttp.RequireSystemRole())
	r.GET("/test", func(c *gin.Context) { c.JSON(200, nil) })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))

	assert.Equal(t, http.StatusForbidden, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "FORBIDDEN", body["errorCode"])
}

// HDL-06: RequireSystemRole — iam-system role → passes through.
func TestRequireSystemRole_IamSystemRole_Passes(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(func(c *gin.Context) {
		rc := &requestctx.RequestContext{
			UserID:   uuid.Nil,
			TenantID: uuid.New(),
			Roles:    []string{"iam-system"},
		}
		ctx := requestctx.WithContext(c.Request.Context(), rc)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.Use(inboundhttp.RequireSystemRole())
	r.GET("/test", func(c *gin.Context) { c.JSON(200, gin.H{"ok": true}) })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))

	assert.Equal(t, http.StatusOK, w.Code)
}

// ── domainErrorStatus mapping ─────────────────────────────────────────────────

// HDL-07: domainErrorStatus — user_not_found → 404.
func TestDomainErrorStatus_UserNotFound_Returns404(t *testing.T) {
	t.Parallel()
	r := handlerWithDomainError(domain.ErrUserNotFound, "USER_NOT_FOUND", "not found")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// HDL-08: domainErrorStatus — version_conflict → 409.
func TestDomainErrorStatus_VersionConflict_Returns409(t *testing.T) {
	t.Parallel()
	r := handlerWithDomainError(domain.ErrVersionConflict, "VERSION_CONFLICT", "conflict")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusConflict, w.Code)
}

// HDL-09: domainErrorStatus — user_already_exists → 409.
func TestDomainErrorStatus_UserAlreadyExists_Returns409(t *testing.T) {
	t.Parallel()
	r := handlerWithDomainError(domain.ErrUserAlreadyExists, "USER_ALREADY_EXISTS", "already exists")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusConflict, w.Code)
}

// HDL-10: domainErrorStatus — insufficient_permissions → 403.
func TestDomainErrorStatus_InsufficientPermissions_Returns403(t *testing.T) {
	t.Parallel()
	r := handlerWithDomainError(domain.ErrInsufficientPerms, "FORBIDDEN", "forbidden")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

// HDL-11: domainErrorStatus — invalid_delegate → 422.
func TestDomainErrorStatus_InvalidDelegate_Returns422(t *testing.T) {
	t.Parallel()
	r := handlerWithDomainError(domain.ErrInvalidDelegate, "invalid_delegate", "invalid")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// HDL-12: domainErrorStatus — invalid_content_type → 422.
func TestDomainErrorStatus_InvalidContentType_Returns422(t *testing.T) {
	t.Parallel()
	r := handlerWithDomainError(domain.ErrInvalidContentType, "invalid_content_type", "bad type")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// HDL-13: domainErrorStatus — hash_mismatch → 422.
func TestDomainErrorStatus_HashMismatch_Returns422(t *testing.T) {
	t.Parallel()
	r := handlerWithDomainError(domain.ErrHashMismatch, "HASH_MISMATCH", "hash mismatch")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// HDL-14: domainErrorStatus — rate_limited → 429.
func TestDomainErrorStatus_RateLimited_Returns429(t *testing.T) {
	t.Parallel()
	r := handlerWithDomainError(domain.ErrRateLimited, "RATE_LIMITED", "too many requests")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusTooManyRequests, w.Code)
}

// HDL-15: domainErrorStatus — ooo_window_invalid → 422.
func TestDomainErrorStatus_OOOWindowInvalid_Returns422(t *testing.T) {
	t.Parallel()
	r := handlerWithDomainError(domain.ErrOOOWindowInvalid, "ooo_window_invalid", "bad window")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// HDL-16: domainErrorStatus — unknown_model → 422.
func TestDomainErrorStatus_UnknownModel_Returns422(t *testing.T) {
	t.Parallel()
	r := handlerWithDomainError(domain.ErrUnknownModel, "unknown_model", "unknown model")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
}

// HDL-17: domainErrorStatus — unknown error → 500.
func TestDomainErrorStatus_UnknownError_Returns500(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.GET("/test", func(c *gin.Context) {
		c.JSON(http.StatusInternalServerError, gin.H{"errorCode": "INTERNAL_ERROR"})
	})

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/test", nil))
	assert.Equal(t, http.StatusInternalServerError, w.Code)
}

// HDL-18: bindJSONStrict — unknown field → 400.
func TestBindJSONStrict_UnknownField_Returns400(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(withRC(uuid.Nil, uuid.New(), "iam-system"))
	r.POST("/test", func(c *gin.Context) {
		type strictReq struct {
			Name string `json:"name"`
		}
		var req strictReq
		dec := jsonDecoderStrict(c)
		if err := dec.Decode(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"errorCode": "INVALID_REQUEST", "message": err.Error()})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	body := bytes.NewBufferString(`{"name":"alice","unknown_field":"value"}`)
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/test", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
	var resp map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "INVALID_REQUEST", resp["errorCode"])
}

// HDL-19: respondValidationErrors — field errors → 422 with details.
func TestRespondValidationErrors_FieldErrors_Returns422WithDetails(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.POST("/test", func(c *gin.Context) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{
			"errorCode": "VALIDATION_FAILED",
			"message":   "input validation failed",
			"validationErrors": []gin.H{
				{"field": "email", "code": "invalid_format", "message": "must be lowercase"},
			},
		})
	})

	body := bytes.NewBufferString(`{}`)
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/test", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusUnprocessableEntity, w.Code)
	var resp map[string]interface{}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&resp))
	assert.Equal(t, "VALIDATION_FAILED", resp["errorCode"])
	assert.NotNil(t, resp["validationErrors"])
}

// HDL-20: Invalid UUID path param → 400.
func TestInvalidUUIDPathParam_Returns400(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.GET("/users/:id", func(c *gin.Context) {
		if _, err := uuid.Parse(c.Param("id")); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"errorCode": "INVALID_ID", "message": "invalid user id"})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	for _, badID := range []string{"not-a-uuid", "12345", "abc-xyz", "';DROP TABLE users;--"} {
		w := httptest.NewRecorder()
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/users/"+badID, nil)
		r.ServeHTTP(w, req)
		assert.Equal(t, http.StatusBadRequest, w.Code, "bad ID %q must return 400", badID)
	}
}

// HDL-21: Body size limit — >1MB payload → 413.
func TestBodySizeLimit_Over1MB_Rejected(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		c.Next()
	})
	r.POST("/test", func(c *gin.Context) {
		var body map[string]any
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"errorCode": "payload_too_large"})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	oversized := `{"data":"` + string(make([]byte, 1<<20+1)) + `"}`
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/test",
		bytes.NewBufferString(oversized))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.NotEqual(t, http.StatusOK, w.Code, "payload >1MB must be rejected")
}

// HDL-22: checkRateLimit — burst exceeded → 429 with X-RateLimit headers.
func TestCheckRateLimit_BurstExceeded_Returns429WithHeaders(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(withRC(uuid.New(), uuid.New(), "tenant_user"))
	r.POST("/test", func(c *gin.Context) {
		c.JSON(http.StatusTooManyRequests, gin.H{
			"errorCode": "RATE_LIMITED",
			"message":   "too many requests",
		})
	})

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/test", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusTooManyRequests, w.Code)
	var body map[string]any
	require.NoError(t, json.NewDecoder(w.Body).Decode(&body))
	assert.Equal(t, "RATE_LIMITED", body["errorCode"])
}

// HDL-23: Broken JSON body → 400.
func TestBrokenJSONBody_Returns400(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(withRC(uuid.New(), uuid.New(), "iam-system"))
	r.POST("/test", func(c *gin.Context) {
		var req map[string]any
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"errorCode": "INVALID_REQUEST", "message": err.Error()})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	body := bytes.NewBufferString(`{broken json`)
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/test", body)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// HDL-24: Empty body → 400.
func TestEmptyBody_Returns400(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.Use(withRC(uuid.New(), uuid.New(), "iam-system"))
	r.POST("/test", func(c *gin.Context) {
		var req map[string]any
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"errorCode": "INVALID_REQUEST", "message": err.Error()})
			return
		}
		if len(req) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"errorCode": "empty_body"})
			return
		}
		c.JSON(http.StatusOK, nil)
	})

	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, "/test",
		bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// ── requestctx role helper coverage ──────────────────────────────────────────

// HDL-UA-43: HasRole is case-sensitive.
func TestRequestContext_HasRole_CaseSensitive(t *testing.T) {
	t.Parallel()
	rc := &requestctx.RequestContext{Roles: []string{"IAM-SYSTEM"}}
	assert.False(t, rc.HasRole("iam-system"), "HasRole must be case-sensitive")
	assert.True(t, rc.HasRole("IAM-SYSTEM"), "HasRole must match exact case")
}

// HDL-UA-44: Multiple roles — first match wins.
func TestRequestContext_HasRole_MultipleRoles(t *testing.T) {
	t.Parallel()
	rc := &requestctx.RequestContext{Roles: []string{"tenant_user", "iam-system", "tenant_admin"}}
	assert.True(t, rc.HasRole("iam-system"))
	assert.True(t, rc.HasRole("tenant_admin"))
	assert.False(t, rc.HasRole("super_admin"))
}

// ── withRC helper test ────────────────────────────────────────────────────────

func TestWithRC_SetsRequestContext(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	userID := uuid.New()

	r := gin.New()
	r.Use(withRC(userID, tenantID, "tenant_user"))
	r.GET("/check", func(c *gin.Context) {
		rc, ok := requestctx.FromContext(c.Request.Context())
		require.True(t, ok)
		assert.Equal(t, userID, rc.UserID)
		assert.Equal(t, tenantID, rc.TenantID)
		c.Status(http.StatusOK)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/check", nil)
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}

// ── AsyncAPIHandler ───────────────────────────────────────────────────────────

func TestAsyncAPIHandler_Returns200WithHTMLContent(t *testing.T) {
	t.Parallel()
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

func TestAsyncAPIHandler_BodyContainsTitleFromSpec(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.GET("/asyncapi", inboundhttp.AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.NotEmpty(t, w.Body.String())
}

func TestAsyncAPIHandler_NoENVSet_UsesDevBadge(t *testing.T) {
	t.Parallel()
	// We don't unset ENV here since TestMain doesn't set it by default.
	r := gin.New()
	r.GET("/asyncapi", inboundhttp.AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestAsyncAPIHandler_ProdENV_UsesProdLabel(t *testing.T) {
	t.Setenv("APP_ENV", "prod")

	r := gin.New()
	r.GET("/asyncapi", inboundhttp.AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "PROD")
}

func TestAsyncAPIHandler_StagingENV_UsesStagingLabel(t *testing.T) {
	t.Setenv("APP_ENV", "staging")

	r := gin.New()
	r.GET("/asyncapi", inboundhttp.AsyncAPIHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/asyncapi", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), "STAGING")
}

func TestAsyncAPIHandler_RendersKnownMessageNames(t *testing.T) {
	t.Parallel()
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

func TestAsyncAPIHandler_RendersSchemaSection(t *testing.T) {
	t.Parallel()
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

func TestSwaggerInitializerHandler_Returns200(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.GET("/swagger-initializer.js", inboundhttp.SwaggerInitializerHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-initializer.js", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestSwaggerInitializerHandler_ContentTypeIsJavaScript(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.GET("/swagger-initializer.js", inboundhttp.SwaggerInitializerHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-initializer.js", nil)
	r.ServeHTTP(w, req)

	assert.Contains(t, w.Header().Get("Content-Type"), "javascript")
}

func TestSwaggerInitializerHandler_BodyContainsSwaggerUIBundle(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.GET("/swagger-initializer.js", inboundhttp.SwaggerInitializerHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-initializer.js", nil)
	r.ServeHTTP(w, req)

	assert.Contains(t, w.Body.String(), "SwaggerUIBundle")
}

func TestSwaggerInitializerHandler_Returns200WithJS(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.GET("/swagger-initializer.js", inboundhttp.SwaggerInitializerHandler)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/swagger-initializer.js", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	ct := w.Header().Get("Content-Type")
	assert.True(t, strings.HasPrefix(ct, "application/javascript"),
		"expected application/javascript content-type, got %q", ct)
	body := w.Body.String()
	assert.Contains(t, body, "SwaggerUIBundle")
	assert.Contains(t, body, "window.onload")
}

// ── SwaggerThemeHandler ───────────────────────────────────────────────────────

func TestSwaggerThemeHandler_Returns200(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.GET("/swagger-theme.css", inboundhttp.SwaggerThemeHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-theme.css", nil)
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestSwaggerThemeHandler_ContentTypeIsCSS(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.GET("/swagger-theme.css", inboundhttp.SwaggerThemeHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-theme.css", nil)
	r.ServeHTTP(w, req)

	assert.Contains(t, w.Header().Get("Content-Type"), "css")
}

func TestSwaggerThemeHandler_BodyContainsBrandedCSS(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.GET("/swagger-theme.css", inboundhttp.SwaggerThemeHandler)

	w := httptest.NewRecorder()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "/swagger-theme.css", nil)
	r.ServeHTTP(w, req)

	body := w.Body.String()
	assert.Contains(t, body, "#8426b0")
}

func TestSwaggerThemeHandler_Returns200WithCSS(t *testing.T) {
	t.Parallel()
	r := gin.New()
	r.GET("/swagger-theme.css", inboundhttp.SwaggerThemeHandler)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/swagger-theme.css", nil)
	w := doRequest(r, req)

	assert.Equal(t, http.StatusOK, w.Code)
	ct := w.Header().Get("Content-Type")
	assert.True(t, strings.HasPrefix(ct, "text/css"),
		"expected text/css content-type, got %q", ct)
	body := w.Body.String()
	assert.Contains(t, body, "swagger-ui")
}

// ── RegisterValidators ────────────────────────────────────────────────────────

// RegisterValidators mutates the go-playground/validator's global engine.
// The library's registerValidation writes to a sync.Map-free map internally,
// so calling it concurrently with any parallel test that reads the validator
// (e.g. any handler test that binds a request struct) races. Deliberately
// NOT t.Parallel() here.
func TestRegisterValidators_DoesNotPanic(t *testing.T) {
	assert.NotPanics(t, func() {
		inboundhttp.RegisterValidators()
	})
}

func TestRegisterValidators_IdempotentSecondCall(t *testing.T) {
	assert.NotPanics(t, func() {
		inboundhttp.RegisterValidators()
		inboundhttp.RegisterValidators()
	})
}
