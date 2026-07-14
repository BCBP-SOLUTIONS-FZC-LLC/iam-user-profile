package handler_test

// Coverage-closing test for the non-user_not_found error branch of
// GetLLMContext — the handleError() path. When the underlying service
// returns anything other than domain.ErrUserNotFound, the handler must
// return 500 (not 200 with defaults).

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A raw dependency-unavailable error from the underlying user repo must
// propagate through handleError → 503 dependency_unavailable, NOT be
// swallowed by the LLD "never-404" defaults fallback.
func TestGetLLMContext_NonUserNotFoundError_Returns503(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	targetID := uuid.New()

	repo := newFakeUserRepo()
	// Simulate a DB-down error — wraps as dependency_unavailable domain error.
	repo.findErr = domain.NewError(domain.ErrDependencyUnavailable, "postgres down")

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	llmSvc := service.NewLLMContextService(repo, availRepo, prefsRepo, cache)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+targetID.String()+"/llm-context", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code,
		"non-user_not_found error must NOT get the defaults fallback; must propagate as 503")
}

// A plain non-domain error (not wrapped as DomainError) must also propagate
// via handleError → 500 internal_error.
func TestGetLLMContext_RawServiceError_Returns500(t *testing.T) {
	t.Parallel()
	tenantID := uuid.New()
	targetID := uuid.New()

	repo := newFakeUserRepo()
	repo.findErr = errors.New("something exploded")

	availRepo := fixtures.NewFakeAvailabilityRepo()
	prefsRepo := fixtures.NewFakePreferencesRepo()
	cache := fixtures.NewMockCache()
	llmSvc := service.NewLLMContextService(repo, availRepo, prefsRepo, cache)
	h := inboundhttp.NewLLMContextHandler(llmSvc, nopLogger{})

	r := gin.New()
	r.Use(withRC(uuid.Nil, tenantID, "iam-system"))
	r.GET("/internal/users/:id/llm-context", h.GetLLMContext)

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet,
		"/internal/users/"+targetID.String()+"/llm-context", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusInternalServerError, w.Code)
}
