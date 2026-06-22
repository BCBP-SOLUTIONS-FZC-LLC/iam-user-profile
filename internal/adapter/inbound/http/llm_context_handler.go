package http

import (
	"net/http"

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
// @Description  Returns a denormalised snapshot combining identity, availability, and LLM preference fields. Consumed by the RAG & Generation Service to build personalised system prompts.
// @Tags         Internal
// @Produce      json
// @Param        id   path      string              true  "User UUID"  format(uuid)
// @Success      200  {object}  LLMContextResponse
// @Failure      400  {object}  ErrorResponse
// @Failure      404  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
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
	if !rc.HasRole("iam-system") {
		c.JSON(http.StatusForbidden, ErrorResponse{Code: "insufficient_permissions", Message: "internal endpoint requires iam-system role"})
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	lc, err := h.svc.GetLLMContext(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err, h.log)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"user_id":             lc.UserID,
		"tenant_id":           lc.TenantID,
		"display_name":        lc.DisplayName,
		"job_title":           lc.JobTitle,
		"timezone":            lc.Timezone,
		"locale":              lc.Locale,
		"preferred_model":     lc.PreferredModel,
		"writing_tone":        lc.WritingTone,
		"templates":           lc.Templates,
		"context_documents":   lc.ContextDocuments,
		"availability_status": lc.AvailabilityStatus,
	})
}
