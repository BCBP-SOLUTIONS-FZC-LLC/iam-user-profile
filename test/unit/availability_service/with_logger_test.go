package availability_service_test

// Tests for AvailabilityService.WithLogger — simple setter returning *AvailabilityService.

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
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

// TestAvailabilityService_WithLogger_ReturnsSelf verifies that WithLogger
// returns the same *AvailabilityService (enabling method chaining) and does
// not panic.
func TestAvailabilityService_WithLogger_ReturnsSelf(t *testing.T) {
	t.Parallel()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	svc := service.NewAvailabilityService(
		fixtures.NewFakeAvailabilityRepo(),
		userRepo,
		fixtures.NewMockCache(),
		nil,
		&fixtures.FakeTxRunner{},
	)
	returned := svc.WithLogger(nopLogger{})
	require.NotNil(t, returned, "WithLogger must return a non-nil *AvailabilityService")
	assert.Same(t, svc, returned, "WithLogger must return the same receiver (enables chaining)")
}

// TestAvailabilityService_WithLogger_NilLogger does not panic with a nil logger.
func TestAvailabilityService_WithLogger_NilLogger(t *testing.T) {
	t.Parallel()
	userRepo := &fakeUserRepo{users: make(map[uuid.UUID]*domain.User)}
	svc := service.NewAvailabilityService(
		fixtures.NewFakeAvailabilityRepo(),
		userRepo,
		fixtures.NewMockCache(),
		nil,
		&fixtures.FakeTxRunner{},
	)
	assert.NotPanics(t, func() {
		_ = svc.WithLogger(nil)
	})
}
