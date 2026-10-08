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
	svc   *service.PreferencesService
	users *service.UserService
	log   HandlerLogger
}

func NewPreferencesHandler(svc *service.PreferencesService, users *service.UserService, log HandlerLogger) *PreferencesHandler {
	return &PreferencesHandler{svc: svc, users: users, log: log}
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
// @Failure      403  {object}  ErrorResponse  "non-admin caller attempting to read another user's preferences"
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
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid user id", nil))
		return
	}

	if userID != rc.UserID && !rc.IsAdmin() {
		c.JSON(http.StatusForbidden, newErrorResponse(c, "insufficient_permissions", "cannot read another user's LLM preferences", nil))
		return
	}

	if _, _, err := h.users.GetUser(ctx, rc.TenantID, userID); err != nil {
		handleError(c, err, h.log)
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
// @Description  Replaces the user's LLM preferences. Users may only update their own preferences unless they hold the admin role. Supports optimistic locking via expected_version. writing_tone must be one of: formal, technical, concise, persuasive, neutral.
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
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid user id", nil))
		return
	}

	if userID != rc.UserID && !rc.IsAdmin() {
		c.JSON(http.StatusForbidden, newErrorResponse(c, "insufficient_permissions", "write requires admin role", nil))
		return
	}

	if _, _, err := h.users.GetUser(ctx, rc.TenantID, userID); err != nil {
		handleError(c, err, h.log)
		return
	}

	var req PutLLMPrefsRequest
	if err := bindJSONStrict(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_request", safeBindErrMessage(err), nil))
		return
	}

	var errs []service.FieldError
	var writingTone *string
	if req.WritingTone != nil {
		wt := string(*req.WritingTone)
		writingTone = &wt
		errs = append(errs, service.ValidateLLMTone("writing_tone", wt)...)
	}
	if len(req.ContextDocuments) > 0 {
		errs = append(errs, service.ValidateContextDocuments("context_documents", req.ContextDocuments)...)
	}
	if len(req.Templates) > 0 {
		errs = append(errs, service.ValidateTemplates("templates", req.Templates)...)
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
// @Failure      403  {object}  ErrorResponse  "non-admin caller attempting to read another user's preferences"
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
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid user id", nil))
		return
	}

	if userID != rc.UserID && !rc.IsAdmin() {
		c.JSON(http.StatusForbidden, newErrorResponse(c, "insufficient_permissions", "cannot read another user's notification preferences", nil))
		return
	}

	if _, _, err := h.users.GetUser(ctx, rc.TenantID, userID); err != nil {
		handleError(c, err, h.log)
		return
	}

	prefs, err := h.svc.GetNotifPrefs(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	c.JSON(http.StatusOK, NotifPrefsListResponse{Preferences: toNotifPrefsResponse(prefs)})
}

// PutNotifPrefs replaces all notification preferences for a user.
//
// @Summary      Replace notification preferences
// @Description  Replaces all notification preferences for the user. Users may only update their own preferences unless they hold the admin role. An empty preferences array (preferences: []) clears all custom preferences and reverts to system defaults for every event type.
// @Tags         Notification Preferences
// @Accept       json
// @Produce      json
// @Param        id       path      string               true  "User UUID"  format(uuid)
// @Param        request  body      PutNotifPrefsRequest  true  "Notification preferences payload. Pass an empty array to clear all preferences."
// @Success      200      {object}  NotifPrefsListResponse
// @Failure      400      {object}  ErrorResponse
// @Failure      403      {object}  ErrorResponse
// @Failure      415      {object}  ErrorResponse  "Content-Type must be application/json"
// @Failure      422      {object}  ErrorResponse  "validation_failed (duplicate event_type, invalid channel or urgency threshold)"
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
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid user id", nil))
		return
	}

	if userID != rc.UserID && !rc.IsAdmin() {
		c.JSON(http.StatusForbidden, newErrorResponse(c, "insufficient_permissions", "write requires admin role", nil))
		return
	}

	if _, _, err := h.users.GetUser(ctx, rc.TenantID, userID); err != nil {
		handleError(c, err, h.log)
		return
	}

	var req PutNotifPrefsRequest
	if err := bindJSONStrict(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_request", safeBindErrMessage(err), nil))
		return
	}

	seen := make(map[string]bool, len(req.Preferences))
	var errs []service.FieldError
	for i, p := range req.Preferences {
		if seen[p.EventType] {
			errs = append(errs, service.FieldError{
				Field:   fmt.Sprintf("preferences[%d].event_type", i),
				Code:    "duplicate_event_type",
				Message: fmt.Sprintf("duplicate event_type '%s'", p.EventType),
			})
		}
		seen[p.EventType] = true
	}
	if respondValidationErrors(c, h.log, errs, rc) {
		return
	}

	errs = nil
	for i, p := range req.Preferences {
		// NP-18: missing event_type → 422
		if p.EventType == "" {
			errs = append(errs, service.FieldError{
				Field:   fmt.Sprintf("preferences[%d].event_type", i),
				Code:    "required",
				Message: "event_type is required",
			})
		}
		// NP-19: channels must be a 1–4 element slice of valid values
		// NP-20: missing urgency_threshold → 422
		errs = append(errs, service.ValidateNotificationChannels(
			fmt.Sprintf("preferences[%d].channels", i), p.Channels)...)
		errs = append(errs, service.ValidateUrgencyThreshold(
			fmt.Sprintf("preferences[%d].urgency_threshold", i), string(p.UrgencyThreshold))...)
	}
	if respondValidationErrors(c, h.log, errs, rc) {
		return
	}

	prefs := make([]*domain.NotificationPreference, len(req.Preferences))
	for i, p := range req.Preferences {
		channels := make([]domain.NotificationChannel, len(p.Channels))
		for j, ch := range p.Channels {
			channels[j] = domain.NotificationChannel(ch)
		}
		prefs[i] = &domain.NotificationPreference{
			EventType:        p.EventType,
			Channels:         channels,
			UrgencyThreshold: domain.UrgencyThreshold(p.UrgencyThreshold),
		}
	}

	result, err := h.svc.ReplaceNotifPrefs(ctx, rc.TenantID, userID, prefs)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	c.JSON(http.StatusOK, NotifPrefsListResponse{Preferences: toNotifPrefsResponse(result)})
}

func toNotifPrefsResponse(prefs []*domain.NotificationPreference) []NotifPrefItemResponse {
	out := make([]NotifPrefItemResponse, len(prefs))
	for i, p := range prefs {
		channels := make([]string, len(p.Channels))
		for j, ch := range p.Channels {
			channels[j] = string(ch)
		}
		out[i] = NotifPrefItemResponse{
			EventType:        p.EventType,
			Channels:         channels,
			UrgencyThreshold: UrgencyThreshold(p.UrgencyThreshold),
		}
	}
	return out
}
