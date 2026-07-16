package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Covers the c == nil branch of newErrorResponse — LLD-fields still populated
// but Status/TraceID/RequestID stay zero because there's no request scope.
func TestNewErrorResponse_NilContext(t *testing.T) {
	t.Parallel()
	er := newErrorResponse(nil, "user_not_found", "missing", nil)
	assert.Equal(t, "user_not_found", er.Error)
	assert.Equal(t, "user_not_found", er.Code)
	assert.Equal(t, "missing", er.Message)
	assert.Zero(t, er.Status, "no context → no Status")
	assert.Empty(t, er.TraceID)
	assert.Empty(t, er.RequestID)
}

// Covers the X-Request-ID request-header fallback path (gincommon context
// key not set in this bare-Gin test).
func TestNewErrorResponse_RequestIDFromRequestHeader(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", nil)
	c.Request.Header.Set("X-Request-ID", "req-from-header")

	er := newErrorResponse(c, "user_not_found", "x", nil)
	require.Equal(t, "req-from-header", er.RequestID)
	assert.Equal(t, http.StatusNotFound, er.Status)
}

// Covers the response-header fallback path — no request header, but the
// writer already has an X-Request-ID (e.g. earlier middleware set it).
func TestNewErrorResponse_RequestIDFromResponseHeader(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", nil)
	c.Writer.Header().Set("X-Request-ID", "req-from-response")

	er := newErrorResponse(c, "user_not_found", "x", nil)
	require.Equal(t, "req-from-response", er.RequestID)
}

// Covers the primary path: gincommon.RequestIDFromContext returns non-empty.
// gincommon stores the ID in gin.Context under the "request_id" key (see
// platform-gincommon/internal/.../middleware/keys.go); force-set it here so
// we exercise the branch without spinning up the full middleware chain.
func TestNewErrorResponse_RequestIDFromGincommonContext(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", nil)
	// gincommon's private context key is "request_id" — writing via c.Set is
	// the same operation the real RequestIDMiddleware does.
	c.Set("request_id", "req-from-gincommon-ctx")

	er := newErrorResponse(c, "user_not_found", "x", nil)
	require.Equal(t, "req-from-gincommon-ctx", er.RequestID)
}
