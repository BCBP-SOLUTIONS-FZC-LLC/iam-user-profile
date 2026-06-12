package http

import (
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/time/rate"
)

const (
	signaturePresignLimit = 10
	signaturePresignBurst = 10
)

type SignatureHandler struct {
	users *service.UserService
	store port.ObjectStore
	// per-user rate limiters are managed externally (valkey token bucket in prod)
	limiter *rate.Limiter
}

func NewSignatureHandler(users *service.UserService, store port.ObjectStore) *SignatureHandler {
	return &SignatureHandler{
		users:   users,
		store:   store,
		limiter: rate.NewLimiter(rate.Limit(signaturePresignLimit), signaturePresignBurst),
	}
}

// POST /api/v1/users/:id/signature — request presigned upload URL
func (h *SignatureHandler) PresignSignature(c *gin.Context) {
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

	if !h.limiter.Allow() {
		c.JSON(http.StatusTooManyRequests, ErrorResponse{Code: "rate_limited", Message: "too many presign requests"})
		return
	}

	var req PresignRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}

	if req.ContentType != "image/png" && req.ContentType != "image/jpeg" {
		c.JSON(http.StatusUnprocessableEntity, ErrorResponse{
			Code:    "invalid_content_type",
			Message: "only image/png and image/jpeg are accepted",
		})
		return
	}

	result, err := h.store.PresignPut(ctx, rc.TenantID, userID, req.ContentType)
	if err != nil {
		handleError(c, err)
		return
	}

	c.JSON(http.StatusOK, PresignResponse{
		UploadURL: result.URL,
		ObjectKey: result.ObjectKey,
		ExpiresIn: 300,
	})
}

// PUT /api/v1/users/:id/signature — confirm upload
func (h *SignatureHandler) ConfirmSignature(c *gin.Context) {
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

	var req ConfirmSignatureRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}

	// Ensure object key is under caller's tenant prefix
	expectedPrefix := rc.TenantID.String() + "/"
	if len(req.ObjectKey) < len(expectedPrefix) || req.ObjectKey[:len(expectedPrefix)] != expectedPrefix {
		c.JSON(http.StatusUnprocessableEntity, ErrorResponse{
			Code:    "invalid_key",
			Message: "object_key must be under caller's tenant prefix",
		})
		return
	}

	// Server-side hash verification
	serverHash, err := h.store.ComputeHash(ctx, req.ObjectKey)
	if err != nil {
		handleError(c, err)
		return
	}
	if serverHash != req.SignatureImageHash {
		c.JSON(http.StatusUnprocessableEntity, ErrorResponse{
			Code:    "hash_mismatch",
			Message: "SHA-256 hash does not match uploaded object",
		})
		return
	}

	input := service.UpdateUserInput{
		ExpectedVersion: req.ExpectedVersion,
	}
	_ = input
	// Store the signature key directly on the user
	user, err := h.users.GetUserForSignatureUpdate(ctx, rc.TenantID, userID, req.ObjectKey, serverHash)
	if err != nil {
		handleError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"user_id":              user.ID,
		"signature_key":        user.SignatureKey,
		"signature_image_hash": user.SignatureImageHash,
	})
}

// DELETE /api/v1/users/:id/signature
func (h *SignatureHandler) DeleteSignature(c *gin.Context) {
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

	user, _, err := h.users.GetUser(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err)
		return
	}

	if user.SignatureKey != "" {
		// Best-effort S3 delete (post-commit)
		go func() { _ = h.store.Delete(ctx, user.SignatureKey) }()
	}

	if err := h.users.ClearSignature(ctx, rc.TenantID, userID); err != nil {
		handleError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// GET /api/v1/internal/users/:id/signature — returns presigned GET URL
func (h *SignatureHandler) GetSignatureURL(c *gin.Context) {
	ctx := c.Request.Context()
	rc, _ := requestctx.FromContext(ctx)

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	user, _, err := h.users.GetUser(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err)
		return
	}

	if user.SignatureKey == "" {
		c.JSON(http.StatusNotFound, ErrorResponse{Code: "no_signature", Message: "user has no signature"})
		return
	}

	url, err := h.store.PresignGet(ctx, user.SignatureKey)
	if err != nil {
		handleError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"url":                  url,
		"signature_image_hash": user.SignatureImageHash,
		"expires_in_seconds":   300,
	})
}
