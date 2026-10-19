package http

// Coverage-closing internal test for handleError.
// Verifies that unhandled errors produce a 500 problem response and that
// the error detail is never leaked to the client regardless of APP_ENV.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHandleError_UnhandledError_Returns500ProblemWithNoDetail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/x", nil)

	handleError(c, errors.New("secret db timeout"))

	require.Equal(t, http.StatusInternalServerError, w.Code)
	body := w.Body.String()
	// Error detail must never reach the client — platform's NewInternalError
	// stores the cause server-side only.
	assert.NotContains(t, body, "secret db timeout", "error cause must not be disclosed to client")
	assert.Contains(t, w.Header().Get("Content-Type"), "application/problem+json")
}
