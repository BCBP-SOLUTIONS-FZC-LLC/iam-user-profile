package user_service_test

// Tests for UserService.WithLogger — simple setter returning *UserService.

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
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

// TestUserService_WithLogger_ReturnsSelf verifies that WithLogger returns the
// same *UserService (enabling method chaining).
func TestUserService_WithLogger_ReturnsSelf(t *testing.T) {
	t.Parallel()
	svc := service.NewUserService(
		newFakeUserRepo(),
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{},
	)
	returned := svc.WithLogger(nopLogger{})
	require.NotNil(t, returned, "WithLogger must return a non-nil *UserService")
	assert.Same(t, svc, returned, "WithLogger must return the same receiver")
}

// TestUserService_WithLogger_NilLogger does not panic with a nil logger.
func TestUserService_WithLogger_NilLogger(t *testing.T) {
	t.Parallel()
	svc := service.NewUserService(
		newFakeUserRepo(),
		fixtures.NewFakeAvailabilityRepo(),
		fixtures.NewFakePreferencesRepo(),
		fixtures.NewMockCache(),
		&fixtures.FakeTxRunner{},
	)
	assert.NotPanics(t, func() {
		_ = svc.WithLogger(nil)
	})
}
