package http

import (
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type PreferencesHandler struct {
	svc *service.PreferencesService
}

func NewPreferencesHandler(svc *service.PreferencesService) *PreferencesHandler {
	return &PreferencesHandler{svc: svc}
}

// GET /api/v1/users/:id/llm-preferences
func (h *PreferencesHandler) GetLLMPrefs(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	prefs, err := h.svc.GetLLMPrefs(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err)
		return
	}
	c.JSON(http.StatusOK, toLLMPrefsResponse(prefs))
}

// PUT /api/v1/users/:id/llm-preferences
func (h *PreferencesHandler) PutLLMPrefs(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	if userID != rc.UserID && !rc.IsAdmin() {
		c.JSON(http.StatusForbidden, ErrorResponse{Code: "insufficient_permissions", Message: "write requires admin role"})
		return
	}

	var req PutLLMPrefsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}

	input := service.UpdateLLMPrefsInput{
		PreferredModel:   req.PreferredModel,
		WritingTone:      req.WritingTone,
		Templates:        req.Templates,
		ContextDocuments: req.ContextDocuments,
		ExpectedVersion:  req.ExpectedVersion,
	}

	prefs, err := h.svc.UpdateLLMPrefs(ctx, rc.TenantID, userID, input)
	if err != nil {
		handleError(c, err)
		return
	}
	c.JSON(http.StatusOK, toLLMPrefsResponse(prefs))
}

// GET /api/v1/users/:id/notification-preferences
func (h *PreferencesHandler) GetNotifPrefs(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	prefs, err := h.svc.GetNotifPrefs(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"preferences": toNotifPrefsResponse(prefs)})
}

// PUT /api/v1/users/:id/notification-preferences
func (h *PreferencesHandler) PutNotifPrefs(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	if userID != rc.UserID && !rc.IsAdmin() {
		c.JSON(http.StatusForbidden, ErrorResponse{Code: "insufficient_permissions", Message: "write requires admin role"})
		return
	}

	var req PutNotifPrefsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}

	prefs := make([]*domain.NotificationPreference, len(req.Preferences))
	for i, p := range req.Preferences {
		prefs[i] = &domain.NotificationPreference{
			EventType:        p.EventType,
			Channel:          domain.NotificationChannel(p.Channel),
			UrgencyThreshold: domain.UrgencyThreshold(p.UrgencyThreshold),
		}
	}

	result, err := h.svc.ReplaceNotifPrefs(ctx, rc.TenantID, userID, prefs)
	if err != nil {
		handleError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"preferences": toNotifPrefsResponse(result)})
}

func toNotifPrefsResponse(prefs []*domain.NotificationPreference) []gin.H {
	out := make([]gin.H, len(prefs))
	for i, p := range prefs {
		out[i] = gin.H{
			"event_type":        p.EventType,
			"channel":           p.Channel,
			"urgency_threshold": p.UrgencyThreshold,
		}
	}
	return out
}
