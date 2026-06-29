package http

import (
	"net/http"
	"os"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type AvailabilityHandler struct {
	svc *service.AvailabilityService
	log HandlerLogger
}

func NewAvailabilityHandler(svc *service.AvailabilityService, log HandlerLogger) *AvailabilityHandler {
	return &AvailabilityHandler{svc: svc, log: log}
}

// GetAvailability returns the current availability status for a user.
//
// @Summary      Get user availability
// @Description  Returns the user's current availability status including any active OOO window and optional delegate.
// @Tags         Availability
// @Produce      json
// @Param        id   path      string               true  "User UUID"  format(uuid)
// @Success      200  {object}  AvailabilityResponse
// @Failure      400  {object}  ErrorResponse
// @Failure      404  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users/{id}/availability [get]
func (h *AvailabilityHandler) GetAvailability(c *gin.Context) {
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

	// Availability is intentionally readable by any authenticated tenant member —
	// callers need OOO/delegate info to route work. RLS scopes the query to TenantID.
	avail, err := h.svc.GetAvailability(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	c.JSON(http.StatusOK, toAvailabilityResponse(avail))
}

// PutAvailability sets the availability status for a user.
//
// @Summary      Set user availability
// @Description  Replaces the user's availability record. Users may only update their own status unless they hold the admin role. Supports optimistic locking via expected_version. When status is "ooo", ooo_from and ooo_until are required; ooo_until must be after ooo_from and the window must not exceed 180 days.
// @Tags         Availability
// @Accept       json
// @Produce      json
// @Param        id       path      string                  true  "User UUID"  format(uuid)
// @Param        request  body      PutAvailabilityRequest  true  "Availability payload"
// @Success      200      {object}  AvailabilityResponse
// @Failure      400      {object}  ErrorResponse
// @Failure      403      {object}  ErrorResponse
// @Failure      409      {object}  ErrorResponse
// @Failure      422      {object}  ErrorResponse  "input validation failed (ooo_window)"
// @Failure      500      {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users/{id}/availability [put]
func (h *AvailabilityHandler) PutAvailability(c *gin.Context) {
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

	// iam-system callers (Org & Membership via internal route) bypass the
	// self-or-admin check — they are already gated by RequireSystemRole middleware.
	if userID != rc.UserID && !rc.IsAdmin() && !rc.HasRole("iam-system") {
		c.JSON(http.StatusForbidden, ErrorResponse{Code: "insufficient_permissions", Message: "write requires admin role"})
		return
	}

	var req PutAvailabilityRequest
	if err := bindJSONStrict(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}

	var errs []service.FieldError
	errs = append(errs, service.ValidateAvailabilityStatus("status", string(req.Status))...)
	if req.Status == AvailabilityStatusOOO {
		errs = append(errs, service.ValidateOOOWindow("ooo_from", "ooo_until", req.OOOFrom, req.OOOUntil)...)
	}
	errs = append(errs, service.ValidateNote("note", req.Note)...)
	if respondValidationErrors(c, h.log, errs, rc) {
		return
	}

	input := service.SetAvailabilityInput{
		Status:          domain.AvailabilityStatus(req.Status),
		OOOFrom:         req.OOOFrom,
		OOOUntil:        req.OOOUntil,
		DelegateID:      req.DelegateID,
		Note:            req.Note,
		ExpectedVersion: req.ExpectedVersion,
	}

	avail, err := h.svc.SetAvailability(ctx, rc.TenantID, userID, input)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	if metrics.AvailabilityChanges != nil {
		metrics.AvailabilityChanges.WithLabelValues(os.Getenv("BUILD_VERSION"), string(input.Status)).Inc()
	}
	c.JSON(http.StatusOK, toAvailabilityResponse(avail))
}

func toAvailabilityResponse(a *domain.Availability) gin.H {
	return gin.H{
		"user_id":        a.UserID,
		"status":         a.Status,
		"ooo_from":       a.OOOFrom,
		"ooo_until":      a.OOOUntil,
		"delegate_id":    a.DelegateID,
		"note":           a.Note,
		"record_version": a.RecordVersion,
		"updated_at":     a.UpdatedAt,
	}
}
