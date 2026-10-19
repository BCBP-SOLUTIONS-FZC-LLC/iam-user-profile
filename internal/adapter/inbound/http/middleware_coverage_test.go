package http

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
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

// Covers the 415 rejection path — wrong Content-Type returns problem+json.
func TestRequireJSONContentType_WrongContentType_Returns415Problem(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(RequireJSONContentType())
	r.POST("/x", func(c *gin.Context) { c.Status(http.StatusOK) })

	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/x", bytes.NewReader([]byte(`data`)))
	req.Header.Set("Content-Type", "text/plain")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusUnsupportedMediaType, w.Code)
	require.Contains(t, w.Header().Get("Content-Type"), "application/problem+json")
}
