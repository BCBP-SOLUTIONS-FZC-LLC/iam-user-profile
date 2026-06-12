package http

import (
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type LLMContextHandler struct {
	svc *service.LLMContextService
}

func NewLLMContextHandler(svc *service.LLMContextService) *LLMContextHandler {
	return &LLMContextHandler{svc: svc}
}

// GET /api/v1/internal/users/:id/llm-context
func (h *LLMContextHandler) GetLLMContext(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	lc, err := h.svc.GetLLMContext(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err)
		return
	}

	templates := lc.Templates
	if templates == nil {
		templates = []string{}
	}
	docs := lc.ContextDocuments
	if docs == nil {
		docs = []string{}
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
		"templates":           templates,
		"context_documents":   docs,
		"availability_status": lc.AvailabilityStatus,
	})
}
