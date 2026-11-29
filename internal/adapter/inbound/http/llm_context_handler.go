package http

import (
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type LLMContextHandler struct {
	svc *service.LLMContextService
	log HandlerLogger
}

func NewLLMContextHandler(svc *service.LLMContextService, log HandlerLogger) *LLMContextHandler {
	return &LLMContextHandler{svc: svc, log: log}
}

// GetLLMContext returns the composed LLM context snapshot for a user.
//
// @Summary      Get LLM context (internal)
// @Description  Returns a denormalised snapshot combining identity, availability, and LLM preference fields. Consumed by the RAG & Generation Service and the llm-workers Temporal workers (x-user-id and x-tenant-roles: llm-system) to build personalised system prompts. The subject is the path id, never the caller. Never 404 for a missing user record: a defaults-populated context is returned.
// @Tags         Internal
// @Produce      json
// @Param        id   path      string              true  "User UUID"  format(uuid)
// @Success      200  {object}  LLMContextResponse
// @Failure      400  {object}  ProblemDetails
// @Failure      403  {object}  ProblemDetails  "caller lacks the iam-system or llm-system role"
// @Failure      404  {object}  ProblemDetails
// @Failure      500  {object}  ProblemDetails
// @Failure      503  {object}  ProblemDetails  "database unavailable or request deadline exceeded"
// @Security     UserID
// @Security     TenantID
// @Security     TenantRoles
// @Router       /internal/users/{id}/llm-context [get]
func (h *LLMContextHandler) GetLLMContext(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}
	// iam-system (RAG & Generation and other internal callers) or the
	// llm-system principal (llm-workers, LLD rev 0.76). The subject is always
	// the path :id, never the caller's x-user-id — llm-system is not a user.
	if !rc.HasRole("iam-system") && !rc.IsLLMSystem() {
		abortForbidden(c, "internal endpoint requires iam-system or llm-system role")
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		abortWithDomainError(c, typeInvalidID, "invalid user id")
		return
	}

	lc, err := h.svc.GetLLMContext(ctx, rc.TenantID, userID)
	if err != nil {
		// LLD contract: /internal/users/:id/llm-context must never return 404 for
		// an existing tenant member. If the user record itself is missing we still
		// answer with a defaults-populated context so the RAG service can build a
		// system prompt using the tenant's fallback preferences.
		if de, ok := unwrapDomainError(err); ok && de.Code == "user_not_found" {
			c.JSON(http.StatusOK, toLLMContextResponse(defaultLLMContext(rc.TenantID, userID)))
			return
		}
		handleError(c, err)
		return
	}

	c.JSON(http.StatusOK, toLLMContextResponse(lc))
}

// defaultLLMContext returns an empty LLMContext for the given user. Used when
// the underlying user record is missing so we can still satisfy the LLD's
// "never 404" contract on this endpoint.
func defaultLLMContext(tenantID, userID uuid.UUID) *domain.LLMContext {
	_ = tenantID
	return &domain.LLMContext{
		UserID:           userID,
		Templates:        []string{},
		ContextDocuments: []string{},
		Credentials:      map[string]string{},
	}
}
