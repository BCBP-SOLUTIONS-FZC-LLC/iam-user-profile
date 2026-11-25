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
// @Failure      400  {object}  ProblemDetails
// @Failure      404  {object}  ProblemDetails
// @Failure      500  {object}  ProblemDetails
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
		abortWithDomainError(c, typeInvalidID, "invalid user id")
		return
	}

	// Availability is intentionally readable by any authenticated tenant member —
	// callers need OOO/delegate info to route work. RLS scopes the query to TenantID.
	avail, err := h.svc.GetAvailability(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err)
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
// @Failure      400      {object}  ProblemDetails
// @Failure      403      {object}  ProblemDetails
// @Failure      409      {object}  ProblemDetails
// @Failure      415      {object}  ProblemDetails  "Content-Type must be application/json"
// @Failure      422      {object}  ProblemDetails  "input validation failed (ooo_window)"
// @Failure      500      {object}  ProblemDetails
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
		abortWithDomainError(c, typeInvalidID, "invalid user id")
		return
	}

	// iam-system callers (Org & Membership via internal route) bypass the
	// self-or-admin check — they are already gated by RequireSystemRole middleware.
	if userID != rc.UserID && !rc.IsAdmin() && !rc.HasRole("iam-system") {
		abortForbidden(c, "write requires admin role")
		return
	}

	var req PutAvailabilityRequest
	if err := bindJSONStrict(c, &req); err != nil {
		abortBindingError(c, err)
		return
	}
	// iam-delegation sends the delegate as "delegate_id"; accept it as an
	// alias of "delegate_user_id". Both given and different → 400.
	if req.DelegateIDAlias != nil {
		if req.DelegateUserID != nil && *req.DelegateUserID != *req.DelegateIDAlias {
			abortDelegateAliasMismatch(c)
			return
		}
		req.DelegateUserID = req.DelegateIDAlias
	}

	var errs []service.FieldError
	errs = append(errs, service.ValidateAvailabilityStatus("status", string(req.Status))...)
	if req.Status == AvailabilityStatusOOO {
		errs = append(errs, service.ValidateOOOWindow("ooo_from", "ooo_until", req.OOOFrom, req.OOOUntil)...)
	}
	errs = append(errs, service.ValidateNote("note", req.Note)...)
	if abortValidationErrors(c, errs) {
		return
	}

	input := service.SetAvailabilityInput{
		Status:          domain.AvailabilityStatus(req.Status),
		OOOFrom:         req.OOOFrom,
		OOOUntil:        req.OOOUntil,
		DelegateUserID:  req.DelegateUserID,
		Note:            req.Note,
		ExpectedVersion: req.ExpectedVersion,
	}

	avail, err := h.svc.SetAvailability(ctx, rc.TenantID, userID, input)
	if err != nil {
		handleError(c, err)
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
// @Failure      400      {object}  ProblemDetails
// @Failure      403      {object}  ProblemDetails  "caller lacks the iam-system role"
// @Failure      409      {object}  ProblemDetails
// @Failure      422      {object}  ProblemDetails  "input validation failed (ooo_window)"
// @Failure      500      {object}  ProblemDetails
// @Security     UserID
// @Security     TenantID
// @Security     TenantRoles
// @Router       /internal/users/{id}/availability [put]
func (h *AvailabilityHandler) InternalPutAvailability(c *gin.Context) {
	h.PutAvailability(c)
}

// InternalDeleteDelegatePointer clears the delegate_user_id pointer from a user's
// availability record without changing their status. Called by the Delegation
// Service when a delegation ends, is cancelled, or expires (Gap 3 Option B).
//
// @Summary      Clear delegate pointer (internal)
// @Description  Clears only the delegate_user_id field on the user's availability record. Status, OOO window, and note are preserved. Idempotent — safe to retry.
// @Tags         Internal
// @Param        id           path      string  true   "User UUID"  format(uuid)
// @Param        delegate_user_id  query     string  false  "Clear only if the pointer still names this delegate (the ended delegation's); on a mismatch nothing is written and 204 is returned. Omit to clear unconditionally"  format(uuid)
// @Param        delegate_id       query     string  false  "Deprecated alias for delegate_user_id (sent by iam-delegation). If both are given they must be equal, otherwise 400 VALIDATION_FAILED"  format(uuid)
// @Success      204  "No Content"
// @Failure      400  {object}  ProblemDetails
// @Failure      403  {object}  ProblemDetails  "caller lacks the iam-system role"
// @Failure      404  {object}  ProblemDetails
// @Failure      500  {object}  ProblemDetails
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
		abortForbidden(c, "internal endpoint requires iam-system role")
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		abortWithDomainError(c, typeInvalidID, "invalid user id")
		return
	}

	// Optional ?delegate_user_id= or its alias ?delegate_id= (what
	// iam-delegation sends; LLD §5.4 #19) makes the clear conditional, like the
	// DelegationEnded consumer's: if delegation A's late clear arrives after
	// delegation B set a new pointer, B's pointer is left alone. Both given
	// and different → 400; neither → unconditional clear.
	var endedDelegate *uuid.UUID
	for _, name := range []string{"delegate_id", "delegate_user_id"} {
		raw := c.Query(name)
		if raw == "" {
			continue
		}
		id, err := uuid.Parse(raw)
		if err != nil {
			abortWithDomainError(c, typeInvalidID, "invalid "+name)
			return
		}
		if endedDelegate != nil && *endedDelegate != id {
			abortDelegateAliasMismatch(c)
			return
		}
		endedDelegate = &id
	}

	if err := h.svc.ClearDelegatePointer(ctx, rc.TenantID, userID, endedDelegate); err != nil {
		handleError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func toAvailabilityResponse(a *domain.Availability) gin.H {
	return gin.H{
		"user_id":          a.UserID,
		"status":           a.Status,
		"ooo_from":         a.OOOFrom,
		"ooo_until":        a.OOOUntil,
		"delegate_user_id": a.DelegateUserID,
		"note":             a.Note,
		"record_version":   a.RecordVersion,
		"updated_at":       a.UpdatedAt,
	}
}
