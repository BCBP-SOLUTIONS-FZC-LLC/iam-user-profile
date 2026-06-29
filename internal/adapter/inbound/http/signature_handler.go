package http

import (
	"context"
	"net/http"
	"os"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	s3pkg "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/s3"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"golang.org/x/time/rate"
)

const (
	signaturePresignBurst = 10
	s3OpTimeout           = 10 * time.Second
)

type SignatureHandler struct {
	users        *service.UserService
	store        port.ObjectStore
	log          HandlerLogger
	presignLimiter *perUserLimiter
}

func NewSignatureHandler(users *service.UserService, store port.ObjectStore, log HandlerLogger) *SignatureHandler {
	return &SignatureHandler{
		users:  users,
		store:  store,
		log:    log,
		// Dedicated limiter: signaturePresignBurst=10, matching the X-RateLimit-Limit header.
		presignLimiter: newLimiterWith(rate.Limit(signaturePresignBurst), signaturePresignBurst),
	}
}

// StartRateLimiterSweep begins the time-based idle-entry sweep for the presign
// rate limiter. Call once from main after the application context is available.
func (h *SignatureHandler) StartRateLimiterSweep(ctx context.Context) {
	h.presignLimiter.Start(ctx)
}

// PresignSignature requests a presigned S3 URL for uploading a signature image.
//
// @Summary      Request signature upload URL
// @Description  Returns a short-lived presigned S3 PUT URL. Accepted content types: image/png, image/jpeg. The presigned URL is signed for the exact Content-Type supplied — the PUT request to S3 must include that same Content-Type header or S3 will reject the upload with 403 SignatureDoesNotMatch (MIME spoofing is prevented at the S3 layer). Maximum upload size: 1 MB (1,048,576 bytes) — ConfirmSignature enforces this server-side (413 if exceeded). Rate-limited to 10 requests per burst per user. X-RateLimit-Limit, X-RateLimit-Remaining, and X-RateLimit-Reset headers are set on every response.
// @Tags         Signature
// @Accept       json
// @Produce      json
// @Param        id       path      string          true  "User UUID"  format(uuid)
// @Param        request  body      PresignRequest   true  "Content type for the upload"
// @Success      200      {object}  PresignResponse
// @Header       200      {integer} X-RateLimit-Limit     "Maximum requests per burst window"
// @Header       200      {integer} X-RateLimit-Remaining "Remaining requests in current window"
// @Header       200      {integer} X-RateLimit-Reset     "Unix timestamp when the limit fully resets"
// @Failure      400      {object}  ErrorResponse
// @Failure      403      {object}  ErrorResponse
// @Failure      422      {object}  ErrorResponse
// @Failure      429      {object}  ErrorResponse
// @Header       429      {integer} X-RateLimit-Limit     "Maximum requests per burst window"
// @Header       429      {integer} X-RateLimit-Remaining "Remaining requests (0 when rate-limited)"
// @Header       429      {integer} X-RateLimit-Reset     "Unix timestamp when the limit resets"
// @Failure      500      {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users/{id}/signature [post]
func (h *SignatureHandler) PresignSignature(c *gin.Context) {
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

	// Rate limit by caller identity (rc.UserID), not target userID.
	// Keying on target would allow an admin to bypass the limit by rotating targets.
	if !checkRateLimit(c, h.presignLimiter.get(rc.UserID), signaturePresignBurst, "too many presign requests") {
		return
	}

	var req PresignRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}

	if respondValidationErrors(c, h.log, service.ValidateSignatureContentType("content_type", string(req.ContentType)), rc) {
		return
	}

	result, err := h.store.PresignPut(ctx, rc.TenantID, userID, string(req.ContentType))
	if err != nil {
		handleError(c, err, h.log)
		return
	}

	c.JSON(http.StatusOK, PresignResponse{
		UploadURL:        result.URL,
		ObjectKey:        result.ObjectKey,
		ExpiresIn:        300,
		MaxFileSizeBytes: s3pkg.MaxSignatureSizeBytes,
	})
}

// ConfirmSignature confirms a completed signature upload and stores the object key on the user record.
//
// @Summary      Confirm signature upload
// @Description  Verifies the SHA-256 hash of the uploaded object against the server-side hash, then records the signature key on the user profile. signature_image_hash must be 64 lowercase hex chars (SHA-256). object_key must be scoped under the caller's tenant prefix. Content-Type enforcement is handled by S3 at upload time (see PresignSignature); this endpoint re-reads the object to compute the hash, so any content that reached S3 has already passed the MIME check.
// @Tags         Signature
// @Accept       json
// @Produce      json
// @Param        id       path      string                   true  "User UUID"  format(uuid)
// @Param        request  body      ConfirmSignatureRequest   true  "Object key and expected hash"
// @Success      200      {object}  SignatureConfirmResponse
// @Failure      400      {object}  ErrorResponse
// @Failure      403      {object}  ErrorResponse
// @Failure      413      {object}  ErrorResponse  "uploaded object exceeds 1 MB limit"
// @Failure      422      {object}  ErrorResponse  "input validation failed (hash format or key prefix)"
// @Failure      500      {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users/{id}/signature [put]
func (h *SignatureHandler) ConfirmSignature(c *gin.Context) {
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

	var req ConfirmSignatureRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}

	var errs []service.FieldError
	errs = append(errs, service.ValidateSignatureHash("signature_image_hash", req.SignatureImageHash)...)
	errs = append(errs, service.ValidateSignatureKey("object_key", req.ObjectKey, rc.TenantID)...)
	if respondValidationErrors(c, h.log, errs, rc) {
		return
	}

	// Server-side hash verification with a bounded timeout.
	hashCtx, hashCancel := context.WithTimeout(ctx, s3OpTimeout)
	defer hashCancel()
	serverHash, err := h.store.ComputeHash(hashCtx, req.ObjectKey)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	if serverHash != req.SignatureImageHash {
		c.JSON(http.StatusUnprocessableEntity, ErrorResponse{
			Code:    "hash_mismatch",
			Message: "SHA-256 hash does not match uploaded object",
		})
		return
	}

	user, err := h.users.GetUserForSignatureUpdate(ctx, rc.TenantID, userID, req.ObjectKey, serverHash, req.ExpectedVersion)
	if err != nil {
		handleError(c, err, h.log)
		return
	}

	if metrics.SignaturesUploaded != nil {
		metrics.SignaturesUploaded.WithLabelValues(os.Getenv("BUILD_VERSION")).Inc()
	}

	c.JSON(http.StatusOK, gin.H{
		"user_id":              user.ID,
		"signature_key":        user.SignatureKey,
		"signature_image_hash": user.SignatureImageHash,
	})
}

// DeleteSignature removes the stored signature from a user profile.
//
// @Summary      Delete user signature
// @Description  Deletes the S3 object first, then clears the signature record from the user profile. The S3 delete is synchronous with a 10 s timeout — if it fails, the DB record is preserved and the error is returned to the caller.
// @Tags         Signature
// @Produce      json
// @Param        id   path      string  true  "User UUID"  format(uuid)
// @Success      204  "No Content"
// @Failure      400  {object}  ErrorResponse
// @Failure      403  {object}  ErrorResponse
// @Failure      404  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Router       /users/{id}/signature [delete]
func (h *SignatureHandler) DeleteSignature(c *gin.Context) {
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

	user, _, err := h.users.GetUser(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err, h.log)
		return
	}

	// S3 delete FIRST: if this fails, the DB record is preserved and the caller
	// can retry. The reverse order (DB clear then S3 delete) would orphan the S3
	// object permanently on goroutine failure, breaking GDPR erasure.
	if user.SignatureKey != "" {
		delCtx, cancel := context.WithTimeout(ctx, s3OpTimeout)
		defer cancel()
		if err := h.store.Delete(delCtx, user.SignatureKey); err != nil {
			handleError(c, err, h.log)
			return
		}
	}

	// DB clear only after S3 succeeds (or there was no object to delete).
	if err := h.users.ClearSignature(ctx, rc.TenantID, userID); err != nil {
		handleError(c, err, h.log)
		return
	}

	if metrics.SignaturesDeleted != nil {
		metrics.SignaturesDeleted.WithLabelValues(os.Getenv("BUILD_VERSION")).Inc()
	}

	c.Status(http.StatusNoContent)
}

// GetSignatureURL returns a presigned S3 GET URL for downloading a user's signature image.
//
// @Summary      Get signature download URL (internal)
// @Description  Returns a short-lived presigned GET URL for the user's stored signature image. Called by the Approver workflow service.
// @Tags         Internal
// @Produce      json
// @Param        id   path      string               true  "User UUID"  format(uuid)
// @Success      200  {object}  SignatureURLResponse
// @Failure      400  {object}  ErrorResponse
// @Failure      404  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Security     TenantRoles
// @Router       /internal/users/{id}/signature [get]
func (h *SignatureHandler) GetSignatureURL(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}
	if !rc.HasRole("iam-system") {
		c.JSON(http.StatusForbidden, ErrorResponse{Code: "insufficient_permissions", Message: "internal endpoint requires iam-system role"})
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	user, _, err := h.users.GetUser(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err, h.log)
		return
	}

	if user.SignatureKey == "" {
		c.JSON(http.StatusNotFound, ErrorResponse{Code: "no_signature", Message: "user has no signature"})
		return
	}

	url, err := h.store.PresignGet(ctx, user.SignatureKey)
	if err != nil {
		handleError(c, err, h.log)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"url":                  url,
		"signature_image_hash": user.SignatureImageHash,
		"expires_in_seconds":   300,
	})
}
