package http

import (
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type UserHandler struct {
	svc *service.UserService
}

func NewUserHandler(svc *service.UserService) *UserHandler {
	return &UserHandler{svc: svc}
}

// GET /api/v1/users/:id
func (h *UserHandler) GetUser(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	// Lazy self-provision: only for self
	if userID == rc.UserID {
		user, err := h.svc.EnsureSelfProvisioned(ctx, rc)
		if err != nil {
			handleError(c, err)
			return
		}
		avail, _, _ := h.getAvailability(c, rc.TenantID, userID)
		resp := toUserResponse(user, avail)
		c.JSON(http.StatusOK, resp)
		return
	}

	user, avail, err := h.svc.GetUser(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err)
		return
	}
	c.JSON(http.StatusOK, toUserResponse(user, avail))
}

// POST /api/v1/users:batch
func (h *UserHandler) BatchGetUsers(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	var req BatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}
	if len(req.IDs) > 200 {
		c.JSON(http.StatusUnprocessableEntity, ErrorResponse{Code: "too_many_ids", Message: "max 200 ids per batch"})
		return
	}

	users, err := h.svc.BatchGetUsers(ctx, rc.TenantID, req.IDs)
	if err != nil {
		handleError(c, err)
		return
	}

	resp := make([]UserResponse, 0, len(users))
	for _, u := range users {
		resp = append(resp, toUserResponse(u, nil))
	}
	c.JSON(http.StatusOK, gin.H{"users": resp})
}

// PATCH /api/v1/users/:id
func (h *UserHandler) PatchUser(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	// AuthZ: can only write own profile unless admin
	if userID != rc.UserID && !rc.IsAdmin() {
		c.JSON(http.StatusForbidden, ErrorResponse{Code: "insufficient_permissions", Message: "write requires admin role"})
		return
	}

	var req PatchUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}

	input := service.UpdateUserInput{
		DisplayName:           req.DisplayName,
		DisplayNameOverridden: req.DisplayNameOverridden,
		JobTitle:              req.JobTitle,
		JobTitleOverridden:    req.JobTitleOverridden,
		Timezone:              req.Timezone,
		Locale:                req.Locale,
		Phone:                 req.Phone,
		Credentials:           req.Credentials,
		ExpectedVersion:       req.ExpectedVersion,
	}

	user, err := h.svc.UpdateUser(ctx, rc.TenantID, userID, input)
	if err != nil {
		handleError(c, err)
		return
	}
	c.JSON(http.StatusOK, toUserResponse(user, nil))
}

func (h *UserHandler) getAvailability(c *gin.Context, tenantID, userID uuid.UUID) (*domain.Availability, bool, error) {
	return nil, false, nil
}
