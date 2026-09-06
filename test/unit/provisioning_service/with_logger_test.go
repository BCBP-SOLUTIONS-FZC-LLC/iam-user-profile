package provisioning_service_test

// Tests for ProvisioningService.WithLogger — simple setter returning *ProvisioningService.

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

// TestProvisioningService_WithLogger_ReturnsSelf verifies that WithLogger
// returns the same *ProvisioningService (enabling method chaining).
func TestProvisioningService_WithLogger_ReturnsSelf(t *testing.T) {
	t.Parallel()
	svc := newSvc(newFakeUserRepo())
	returned := svc.WithLogger(nopLogger{})
	require.NotNil(t, returned, "WithLogger must return a non-nil *ProvisioningService")
	assert.Same(t, svc, returned, "WithLogger must return the same receiver")
}

// TestProvisioningService_WithLogger_NilLogger does not panic with a nil logger.
func TestProvisioningService_WithLogger_NilLogger(t *testing.T) {
	t.Parallel()
	svc := newSvc(newFakeUserRepo())
	assert.NotPanics(t, func() {
		_ = svc.WithLogger(nil)
	})
}
