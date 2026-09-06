package preferences_service_test

// Tests for PreferencesService.WithLogger — simple setter returning *PreferencesService.

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// nopLogger satisfies port.Logger for WithLogger tests.
type nopLogger struct{}

func (nopLogger) Debug(_ string, _ map[string]any) {}
func (nopLogger) Info(_ string, _ map[string]any)  {}
func (nopLogger) Warn(_ string, _ map[string]any)  {}
func (nopLogger) Error(_ string, _ map[string]any) {}

var _ port.Logger = nopLogger{}

// TestPreferencesService_WithLogger_ReturnsSelf verifies that WithLogger
// returns the same *PreferencesService (enabling method chaining).
func TestPreferencesService_WithLogger_ReturnsSelf(t *testing.T) {
	t.Parallel()
	// newSvc is defined in preferences_service_test.go and wraps the common constructor.
	svc := newSvc(nil)
	// newSvc uses fixtures.NewFakePreferencesRepo() when nil is passed — but the
	// function signature accepts *fixtures.FakePreferencesRepo, so pass directly.
	returned := svc.WithLogger(nopLogger{})
	require.NotNil(t, returned, "WithLogger must return a non-nil *PreferencesService")
	assert.Same(t, svc, returned, "WithLogger must return the same receiver")
}

// TestPreferencesService_WithLogger_NilLogger does not panic with a nil logger.
func TestPreferencesService_WithLogger_NilLogger(t *testing.T) {
	t.Parallel()
	svc := newSvc(nil)
	assert.NotPanics(t, func() {
		_ = svc.WithLogger(nil)
	})
}
