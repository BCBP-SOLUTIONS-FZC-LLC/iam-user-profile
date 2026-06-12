package http

import (
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type AvailabilityHandler struct {
	svc *service.AvailabilityService
}

func NewAvailabilityHandler(svc *service.AvailabilityService) *AvailabilityHandler {
	return &AvailabilityHandler{svc: svc}
}

// GET /api/v1/users/:id/availability
func (h *AvailabilityHandler) GetAvailability(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	avail, err := h.svc.GetAvailability(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err)
		return
	}
	c.JSON(http.StatusOK, toAvailabilityResponse(avail))
}

// PUT /api/v1/users/:id/availability (public) or PUT /api/v1/internal/users/:id/availability
func (h *AvailabilityHandler) PutAvailability(c *gin.Context) {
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

	var req PutAvailabilityRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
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
		handleError(c, err)
		return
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
