package http

import (
	"net/http"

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
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid user id", nil))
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
// @Failure      415      {object}  ErrorResponse  "Content-Type must be application/json"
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
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid user id", nil))
		return
	}

	// iam-system callers (Org & Membership via internal route) bypass the
	// self-or-admin check — they are already gated by RequireSystemRole middleware.
	if userID != rc.UserID && !rc.IsAdmin() && !rc.HasRole("iam-system") {
		c.JSON(http.StatusForbidden, newErrorResponse(c, "insufficient_permissions", "write requires admin role", nil))
		return
	}

	var req PutAvailabilityRequest
	if err := bindJSONStrict(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_request", safeBindErrMessage(err), nil))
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
		metrics.AvailabilityChanges.WithLabelValues(string(input.Status)).Inc()
	}
	c.JSON(http.StatusOK, toAvailabilityResponse(avail))
}

// InternalPutAvailability is the iam-system–gated variant of PutAvailability.
// It is mounted at /internal/users/:id/availability and is callable only by
// services holding the iam-system role (e.g. Org & Membership for OOO delegation).
//
// @Summary      Set user availability (internal)
// @Description  Identical behaviour to PUT /users/{id}/availability but callable by iam-system callers without the self-or-admin restriction (gated at the network layer by RequireSystemRole middleware).
// @Tags         Internal
// @Accept       json
// @Produce      json
// @Param        id       path      string                  true  "User UUID"  format(uuid)
// @Param        request  body      PutAvailabilityRequest  true  "Availability payload"
// @Success      200      {object}  AvailabilityResponse
// @Failure      400      {object}  ErrorResponse
// @Failure      403      {object}  ErrorResponse  "caller lacks the iam-system role"
// @Failure      409      {object}  ErrorResponse
// @Failure      422      {object}  ErrorResponse  "input validation failed (ooo_window)"
// @Failure      500      {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Security     TenantRoles
// @Router       /internal/users/{id}/availability [put]
func (h *AvailabilityHandler) InternalPutAvailability(c *gin.Context) {
	h.PutAvailability(c)
}

// InternalDeleteDelegatePointer clears the delegate_id pointer from a user's
// availability record without changing their status. Called by the Delegation
// Service when a delegation ends, is cancelled, or expires (Gap 3 Option B).
//
// @Summary      Clear delegate pointer (internal)
// @Description  Clears only the delegate_id field on the user's availability record. Status, OOO window, and note are preserved. Idempotent — safe to retry.
// @Tags         Internal
// @Param        id           path      string  true   "User UUID"  format(uuid)
// @Param        delegate_id  query     string  false  "Clear only if the pointer still names this delegate (the ended delegation's); omit to clear unconditionally"  format(uuid)
// @Success      204  "No Content"
// @Failure      400  {object}  ErrorResponse
// @Failure      403  {object}  ErrorResponse  "caller lacks the iam-system role"
// @Failure      404  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /internal/users/{id}/availability/delegate [delete]
func (h *AvailabilityHandler) InternalDeleteDelegatePointer(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}
	// Defence in depth on top of the /internal group's RequireSystemRole,
	// like every other internal handler.
	if !rc.HasRole("iam-system") {
		c.JSON(http.StatusForbidden, newErrorResponse(c, "insufficient_permissions", "internal endpoint requires iam-system role", nil))
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid user id", nil))
		return
	}

	// Optional ?delegate_id= makes the clear conditional, like the
	// DelegationEnded consumer's: if delegation A's late clear arrives after
	// delegation B set a new pointer, B's pointer is left alone.
	var endedDelegate *uuid.UUID
	if raw := c.Query("delegate_id"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid delegate_id", nil))
			return
		}
		endedDelegate = &id
	}

	if err := h.svc.ClearDelegatePointer(ctx, rc.TenantID, userID, endedDelegate); err != nil {
		handleError(c, err, h.log)
		return
	}
	c.Status(http.StatusNoContent)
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
