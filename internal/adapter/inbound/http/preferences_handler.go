package http

import (
	"fmt"
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type PreferencesHandler struct {
	svc *service.PreferencesService
	log HandlerLogger
}

func NewPreferencesHandler(svc *service.PreferencesService, log HandlerLogger) *PreferencesHandler {
	return &PreferencesHandler{svc: svc, log: log}
}

// GetLLMPrefs returns the LLM preferences for a user.
//
// @Summary      Get LLM preferences
// @Description  Returns the user's LLM model selection, writing tone, prompt templates, and context documents.
// @Tags         LLM Preferences
// @Produce      json
// @Param        id   path      string            true  "User UUID"  format(uuid)
// @Success      200  {object}  LLMPrefsResponse
// @Failure      400  {object}  ErrorResponse
// @Failure      404  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users/{id}/llm-preferences [get]
func (h *PreferencesHandler) GetLLMPrefs(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	if userID != rc.UserID && !rc.IsAdmin() {
		c.JSON(http.StatusForbidden, ErrorResponse{Code: "insufficient_permissions", Message: "cannot read another user's LLM preferences"})
		return
	}

	prefs, err := h.svc.GetLLMPrefs(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	c.JSON(http.StatusOK, toLLMPrefsResponse(prefs))
}

// PutLLMPrefs replaces the LLM preferences for a user.
//
// @Summary      Update LLM preferences
// @Description  Replaces the user's LLM preferences. Users may only update their own preferences unless they hold the admin role. Supports optimistic locking via expected_version. writing_tone must be one of: formal, casual, technical, conversational.
// @Tags         LLM Preferences
// @Accept       json
// @Produce      json
// @Param        id       path      string             true  "User UUID"  format(uuid)
// @Param        request  body      PutLLMPrefsRequest  true  "LLM preferences payload"
// @Success      200      {object}  LLMPrefsResponse
// @Failure      400      {object}  ErrorResponse
// @Failure      403      {object}  ErrorResponse
// @Failure      409      {object}  ErrorResponse
// @Failure      422      {object}  ErrorResponse  "input validation failed (writing_tone)"
// @Failure      500      {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users/{id}/llm-preferences [put]
func (h *PreferencesHandler) PutLLMPrefs(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}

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

	var errs []service.FieldError
	var writingTone *string
	if req.WritingTone != nil {
		wt := string(*req.WritingTone)
		writingTone = &wt
		errs = append(errs, service.ValidateLLMTone("writing_tone", wt)...)
	}
	if respondValidationErrors(c, h.log, errs, rc) {
		return
	}

	input := service.UpdateLLMPrefsInput{
		PreferredModel:   req.PreferredModel,
		WritingTone:      writingTone,
		Templates:        req.Templates,
		ContextDocuments: req.ContextDocuments,
		ExpectedVersion:  req.ExpectedVersion,
	}

	prefs, err := h.svc.UpdateLLMPrefs(ctx, rc.TenantID, userID, input)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	c.JSON(http.StatusOK, toLLMPrefsResponse(prefs))
}

// GetNotifPrefs returns notification preferences for a user.
//
// @Summary      Get notification preferences
// @Description  Returns the user's per-event-type notification channel and urgency threshold settings.
// @Tags         Notification Preferences
// @Produce      json
// @Param        id   path      string                  true  "User UUID"  format(uuid)
// @Success      200  {object}  NotifPrefsListResponse
// @Failure      400  {object}  ErrorResponse
// @Failure      404  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users/{id}/notification-preferences [get]
func (h *PreferencesHandler) GetNotifPrefs(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	if userID != rc.UserID && !rc.IsAdmin() {
		c.JSON(http.StatusForbidden, ErrorResponse{Code: "insufficient_permissions", Message: "cannot read another user's notification preferences"})
		return
	}

	prefs, err := h.svc.GetNotifPrefs(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	c.JSON(http.StatusOK, gin.H{"preferences": toNotifPrefsResponse(prefs)})
}

// PutNotifPrefs replaces all notification preferences for a user.
//
// @Summary      Replace notification preferences
// @Description  Replaces all notification preferences for the user. Users may only update their own preferences unless they hold the admin role.
// @Tags         Notification Preferences
// @Accept       json
// @Produce      json
// @Param        id       path      string               true  "User UUID"  format(uuid)
// @Param        request  body      PutNotifPrefsRequest  true  "Notification preferences payload"
// @Success      200      {object}  NotifPrefsListResponse
// @Failure      400      {object}  ErrorResponse
// @Failure      403      {object}  ErrorResponse
// @Failure      422      {object}  ErrorResponse
// @Failure      500      {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users/{id}/notification-preferences [put]
func (h *PreferencesHandler) PutNotifPrefs(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}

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

	var errs []service.FieldError
	for i, p := range req.Preferences {
		errs = append(errs, service.ValidateNotificationChannel(
			fmt.Sprintf("preferences[%d].channel", i), string(p.Channel))...)
		errs = append(errs, service.ValidateUrgencyThreshold(
			fmt.Sprintf("preferences[%d].urgency_threshold", i), string(p.UrgencyThreshold))...)
	}
	if respondValidationErrors(c, h.log, errs, rc) {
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
		handleError(c, err, h.log)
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
