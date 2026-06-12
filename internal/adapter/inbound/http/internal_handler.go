package http

import (
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type InternalHandler struct {
	prov *service.ProvisioningService
}

func NewInternalHandler(prov *service.ProvisioningService) *InternalHandler {
	return &InternalHandler{prov: prov}
}

// POST /api/v1/internal/users — provision or JIT-create
func (h *InternalHandler) ProvisionUser(c *gin.Context) {
	ctx := c.Request.Context()

	var req ProvisionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}

	// Override context with target tenant/user for GUC injection
	rc := &requestctx.RequestContext{
		UserID:   req.UserID,
		TenantID: req.TenantID,
		Roles:    []string{"iam-system"},
	}
	ctx = requestctx.WithContext(ctx, rc)

	input := service.ProvisionInput{
		UserID:      req.UserID,
		TenantID:    req.TenantID,
		Email:       req.Email,
		Username:    req.Username,
		DisplayName: req.DisplayName,
		JobTitle:    req.JobTitle,
		Attributes:  req.Attributes,
	}

	user, err := h.prov.Provision(ctx, input)
	if err != nil {
		handleError(c, err)
		return
	}
	c.JSON(http.StatusCreated, toUserResponse(user, nil))
}

// PATCH /api/v1/internal/users/:id — apply Keycloak-derived change
func (h *InternalHandler) PatchIdentity(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	var req PatchIdentityRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}

	input := service.PatchIdentityInput{
		UserID:      userID,
		TenantID:    rc.TenantID,
		Email:       req.Email,
		Username:    req.Username,
		DisplayName: req.DisplayName,
		JobTitle:    req.JobTitle,
		Attributes:  req.Attributes,
	}

	user, err := h.prov.PatchIdentity(ctx, input)
	if err != nil {
		handleError(c, err)
		return
	}
	c.JSON(http.StatusOK, toUserResponse(user, nil))
}

// DELETE /api/v1/internal/users/:id — soft-delete + PII scrub
func (h *InternalHandler) DeleteUser(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	if err := h.prov.SoftDelete(ctx, rc.TenantID, userID); err != nil {
		handleError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}
