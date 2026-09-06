package llm_context_service_test

// Tests for LLMContextService.WithLogger — simple setter returning *LLMContextService.

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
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

// TestLLMContextService_WithLogger_ReturnsSelf verifies that WithLogger
// returns the same *LLMContextService (enabling method chaining).
func TestLLMContextService_WithLogger_ReturnsSelf(t *testing.T) {
	t.Parallel()
	svc := newSvc(&fakeUserRepo{users: make(map[uuid.UUID]*domain.User)})
	returned := svc.WithLogger(nopLogger{})
	require.NotNil(t, returned, "WithLogger must return a non-nil *LLMContextService")
	assert.Same(t, svc, returned, "WithLogger must return the same receiver")
}

// TestLLMContextService_WithLogger_NilLogger does not panic with a nil logger.
func TestLLMContextService_WithLogger_NilLogger(t *testing.T) {
	t.Parallel()
	svc := newSvc(&fakeUserRepo{users: make(map[uuid.UUID]*domain.User)})
	assert.NotPanics(t, func() {
		_ = svc.WithLogger(nil)
	})
}
