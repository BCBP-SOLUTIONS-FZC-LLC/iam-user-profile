package http

// Coverage-closing internal test for handleError's dev-mode branch (line 106-108).
// In non-prod environments handleError returns the raw error message; in prod
// it returns the generic "an unexpected error occurred" string.

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type nopLogger struct{}

func (nopLogger) Debug(string, map[string]any) {}
func (nopLogger) Info(string, map[string]any)  {}
func (nopLogger) Warn(string, map[string]any)  {}
func (nopLogger) Error(string, map[string]any) {}

func TestHandleError_DevMode_ReturnsRawMessage(t *testing.T) {
	// Set APP_ENV=dev so the branch is taken. Restore after.
	orig := os.Getenv("APP_ENV")
	require.NoError(t, os.Setenv("APP_ENV", "dev"))
	defer func() {
		if orig == "" {
			_ = os.Unsetenv("APP_ENV")
		} else {
			_ = os.Setenv("APP_ENV", orig)
		}
	}()

	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequestWithContext(context.Background(), "GET", "/x", nil)

	handleError(c, errors.New("underlying db timeout"), nopLogger{})

	assert.Equal(t, 500, w.Code)
	assert.Contains(t, w.Body.String(), "underlying db timeout",
		"dev-mode handleError must include the raw error message")
}
