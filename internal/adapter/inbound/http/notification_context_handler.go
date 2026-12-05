package http

import (
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/gin-gonic/gin"
)

type NotificationContextHandler struct {
	svc *service.NotificationContextService
	log HandlerLogger
}

func NewNotificationContextHandler(svc *service.NotificationContextService, log HandlerLogger) *NotificationContextHandler {
	return &NotificationContextHandler{svc: svc, log: log}
}

// GetNotificationContext returns the notification context of up to 100 users.
//
// @Summary      Batch notification context (internal)
// @Description  Batch read for Notification (notification-router and notification-dispatcher). Per user: primary email (null if none), email_verified (true exactly when email is non-null — every primary address is verified by schema constraint), display_name, locale, status (active, disabled, deleted) and the user's active notification-preference rows for the tenant (event_type, channels, urgency_threshold). IDs with no user in the tenant are omitted from the response, not an error. tenant_id must equal the x-tenant-id header (400 tenant_mismatch). Requires the notification-system role (Notification's router and dispatcher) or iam-system; the llm-system principal is refused. Not cached.
// @Tags         Internal
// @Accept       json
// @Produce      json
// @Param        request  body      NotificationContextRequest  true  "Tenant and up to 100 user UUIDs"
// @Success      200      {object}  NotificationContextResponse
// @Failure      400      {object}  ProblemDetails  "invalid_request, tenant_mismatch"
// @Failure      403      {object}  ProblemDetails  "caller lacks the notification-system or iam-system role"
// @Failure      415      {object}  ProblemDetails  "Content-Type must be application/json"
// @Failure      500      {object}  ProblemDetails
// @Failure      503      {object}  ProblemDetails  "database unavailable or request deadline exceeded"
// @Security     UserID
// @Security     TenantID
// @Security     TenantRoles
// @Router       /internal/users:notification-context [post]
func (h *NotificationContextHandler) GetNotificationContext(c *gin.Context) {
	rc, ok := mustRC(c)
	if !ok {
		return
	}
	// The group gate (RequireInternalCaller) holds notification-system to its
	// allow-list; this re-check keeps the handler safe if mounted elsewhere.
	if !rc.IsNotificationSystem() && !rc.HasRole("iam-system") {
		abortForbidden(c, "internal endpoint requires notification-system or iam-system role")
		return
	}

	var req NotificationContextRequest
	if err := bindJSONStrict(c, &req); err != nil {
		abortBindingError(c, err)
		return
	}
	// The RLS GUC comes from the verified x-tenant-id header; a body tenant
	// that differs is a caller bug, never silently overridden.
	if req.TenantID != rc.TenantID {
		abortWithDomainError(c, typeTenantMismatch, "tenant_id in the body does not match the x-tenant-id header")
		return
	}

	items, err := h.svc.GetNotificationContext(c.Request.Context(), rc.TenantID, req.UserIDs)
	if err != nil {
		handleError(c, err)
		return
	}
	c.JSON(http.StatusOK, toNotificationContextResponse(items))
}
