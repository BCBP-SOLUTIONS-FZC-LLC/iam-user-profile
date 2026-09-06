package signature_erasure_service_test

// Tests for SignatureErasureService.WithLogger — simple setter returning
// *SignatureErasureService.

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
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

// TestSignatureErasureService_WithLogger_ReturnsSelf verifies that WithLogger
// returns the same *SignatureErasureService (enabling method chaining).
func TestSignatureErasureService_WithLogger_ReturnsSelf(t *testing.T) {
	t.Parallel()
	svc := service.NewSignatureErasureService(newRepo(), newStore())
	returned := svc.WithLogger(nopLogger{})
	require.NotNil(t, returned, "WithLogger must return a non-nil *SignatureErasureService")
	assert.Same(t, svc, returned, "WithLogger must return the same receiver")
}

// TestSignatureErasureService_WithLogger_NilLogger does not panic with a nil logger.
func TestSignatureErasureService_WithLogger_NilLogger(t *testing.T) {
	t.Parallel()
	svc := service.NewSignatureErasureService(newRepo(), newStore())
	assert.NotPanics(t, func() {
		_ = svc.WithLogger(nil)
	})
}
