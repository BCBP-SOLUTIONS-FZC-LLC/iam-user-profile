package http

import (
	"context"
	"net/http"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const (
	presignRateLimit = 10
	presignWindow    = time.Minute
	s3OpTimeout      = 10 * time.Second
)

type SignatureHandler struct {
	users *service.UserService
	store port.ObjectStore
	cache port.Cache
	log   HandlerLogger
}

func NewSignatureHandler(users *service.UserService, store port.ObjectStore, cache port.Cache, log HandlerLogger) *SignatureHandler {
	return &SignatureHandler{users: users, store: store, cache: cache, log: log}
}

// PresignSignature requests a presigned S3 URL for uploading a signature image.
//
// @Summary      Request signature upload URL
// @Description  Returns a short-lived presigned S3 PUT URL. Accepted content types: image/png, image/jpeg. The presigned URL is signed for the exact Content-Type supplied — the PUT request to S3 must include that same Content-Type header or S3 will reject the upload with 403 SignatureDoesNotMatch (MIME spoofing is prevented at the S3 layer). Maximum upload size: 1 MB (1,048,576 bytes) — ConfirmSignature enforces this server-side (413 if exceeded). Rate-limited to 10 requests per minute per user, enforced via a shared Valkey counter so the limit is consistent across all replicas. X-RateLimit-Limit, X-RateLimit-Remaining, and X-RateLimit-Reset headers are set on every response. **Strict JSON binding:** unknown fields in the request body return 400 BAD_REQUEST.
// @Tags         Signature
// @Accept       json
// @Produce      json
// @Param        id       path      string          true  "User UUID"  format(uuid)
// @Param        request  body      PresignRequest   true  "Content type for the upload"
// @Success      200      {object}  PresignResponse
// @Header       200      {integer} X-RateLimit-Limit     "Maximum requests per burst window"
// @Header       200      {integer} X-RateLimit-Remaining "Remaining requests in current window"
// @Header       200      {integer} X-RateLimit-Reset     "Unix timestamp when the limit fully resets"
// @Failure      400      {object}  ProblemDetails
// @Failure      403      {object}  ProblemDetails
// @Failure      404      {object}  ProblemDetails  "user not found"
// @Failure      409      {object}  ProblemDetails  "signature_erasure_pending — the previous signature is still being erased"
// @Failure      415      {object}  ProblemDetails  "Content-Type must be application/json"
// @Failure      422      {object}  ProblemDetails
// @Failure      429      {object}  ProblemDetails
// @Header       429      {integer} X-RateLimit-Limit     "Maximum requests per burst window"
// @Header       429      {integer} X-RateLimit-Remaining "Remaining requests (0 when rate-limited)"
// @Header       429      {integer} X-RateLimit-Reset     "Unix timestamp when the limit resets"
// @Failure      500      {object}  ProblemDetails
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
		abortWithDomainError(c, typeInvalidID, "invalid user id")
		return
	}

	// Presign is intentionally owner-only: the signed URL is a bearer credential
	// for the S3 upload slot. Issuing it to anyone other than the target user
	// (even a tenant admin) would let a third party intercept the URL and upload
	// arbitrary content under the user's key. Admins may delete a signature
	// (DeleteSignature below) but not initiate an upload on behalf of another user.
	if userID != rc.UserID {
		abortForbidden(c, "signature upload is owner-only")
		return
	}

	// Rate limit by caller identity (rc.UserID), not target userID.
	// Keying on target would allow an admin to bypass the limit by rotating targets.
	rlKey := h.cache.PresignRateLimitKey(rc.TenantID, rc.UserID)
	if !checkPresignRateLimit(c, h.cache, rlKey, presignRateLimit, presignWindow, h.log, "too many presign requests") {
		return
	}

	var req PresignRequest
	if err := bindJSONStrict(c, &req); err != nil {
		abortBindingError(c, err)
		return
	}

	if abortValidationErrors(c, service.ValidateSignatureContentType("content_type", string(req.ContentType))) {
		return
	}

	// Refuse a new upload while the previous signature is still being erased
	// (409 signature_erasure_pending): the key is per user, so the reconciler
	// would erase the new object with the old one. Confirm re-checks.
	if err := h.users.CheckSignatureWritable(ctx, rc.TenantID, userID); err != nil {
		handleError(c, err)
		return
	}

	result, err := h.store.PresignPut(ctx, rc.TenantID, userID, string(req.ContentType), req.ByteSize)
	if err != nil {
		handleError(c, err)
		return
	}

	c.JSON(http.StatusOK, PresignResponse{
		UploadURL: result.URL,
		ObjectKey: result.ObjectKey,
		ExpiresIn: presignExpiresInSeconds(result.ExpiresIn),
	})
}

// ConfirmSignature confirms a completed signature upload and stores the object key on the user record.
//
// @Summary      Confirm signature upload
// @Description  Verifies the SHA-256 hash of the uploaded object against the server-side hash, then records the signature key on the user profile. Returns 201 on first upload, 200 on replace. signature_image_hash must be 64 lowercase hex chars (SHA-256). object_key must be scoped under the caller's tenant prefix. Content-Type enforcement is handled by S3 at upload time (see PresignSignature); this endpoint re-reads the object to compute the hash, so any content that reached S3 has already passed the MIME check. expected_version is an optional optimistic-concurrency token — if supplied and it does not match the current record_version the request is rejected with 409. **Strict JSON binding:** unknown fields in the request body return 400 BAD_REQUEST.
// @Tags         Signature
// @Accept       json
// @Produce      json
// @Param        id       path      string                   true  "User UUID"  format(uuid)
// @Param        request  body      ConfirmSignatureRequest   true  "Object key, expected hash, and optional expected_version for optimistic concurrency"
// @Success      201      {object}  SignatureConfirmResponse  "signature created (first upload)"
// @Success      200      {object}  SignatureConfirmResponse  "signature replaced"
// @Failure      400      {object}  ProblemDetails
// @Failure      403      {object}  ProblemDetails
// @Failure      404      {object}  ProblemDetails  "user not found"
// @Failure      409      {object}  ProblemDetails  "version_conflict, or signature_erasure_pending — the previous signature is still being erased"
// @Failure      413      {object}  ProblemDetails  "uploaded object exceeds 1 MB limit"
// @Failure      415      {object}  ProblemDetails  "Content-Type must be application/json"
// @Failure      422      {object}  ProblemDetails  "input validation failed (hash format, or object_key is not the key issued by presign for this user)"
// @Failure      500      {object}  ProblemDetails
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
		abortWithDomainError(c, typeInvalidID, "invalid user id")
		return
	}

	// Confirm is owner-only for the same reason as PresignSignature: the hash
	// and object_key were obtained from the presigned upload flow, which only
	// the owner can initiate. See PresignSignature for the full rationale.
	if userID != rc.UserID {
		abortForbidden(c, "signature upload is owner-only")
		return
	}

	var req ConfirmSignatureRequest
	if err := bindJSONStrict(c, &req); err != nil {
		abortBindingError(c, err)
		return
	}

	var errs []service.FieldError
	errs = append(errs, service.ValidateSignatureHash("sha256", req.SHA256)...)
	errs = append(errs, service.ValidateSignatureKey("object_key", req.ObjectKey, rc.TenantID, userID)...)
	if abortValidationErrors(c, errs) {
		return
	}

	// Server-side hash verification with a bounded timeout. The read-back
	// also observes the S3 object versionId (GAP-01) — the only point this
	// service can learn which version S3 assigned to the client's PUT, since
	// that upload happens client-side against the presigned URL.
	hashCtx, hashCancel := context.WithTimeout(ctx, s3OpTimeout)
	defer hashCancel()
	serverHash, versionID, err := h.store.ComputeHash(hashCtx, req.ObjectKey)
	if err != nil {
		handleError(c, err)
		return
	}
	if serverHash != req.SHA256 {
		abortWithDomainError(c, typeHashMismatch, "SHA-256 hash does not match uploaded object")
		return
	}

	user, isNew, err := h.users.GetUserForSignatureUpdate(ctx, rc.TenantID, userID, req.ObjectKey, serverHash, versionID, req.ExpectedVersion)
	if err != nil {
		handleError(c, err)
		return
	}

	if metrics.SignaturesUploaded != nil {
		metrics.SignaturesUploaded.WithLabelValues().Inc()
	}

	status := http.StatusOK
	if isNew {
		status = http.StatusCreated
	}
	c.JSON(status, SignatureConfirmResponse{
		UserID:             user.ID,
		SignatureKey:       user.SignatureKey,
		SignatureImageHash: user.SignatureImageHash,
		UpdatedAt:          user.UpdatedAt,
	})
}

// DeleteSignature removes the stored signature from a user profile.
//
// @Summary      Delete user signature
// @Description  Marks the signature for durable erasure (signature_erasure_pending=true); does not delete the S3 object synchronously. The signature-erasure reconciler CronJob deletes all object versions in both the primary and CRR replica buckets and clears the pending flag on confirmed erasure (LLD §8.7 K2). No-op if the user has no signature.
// @Tags         Signature
// @Produce      json
// @Param        id   path      string  true  "User UUID"  format(uuid)
// @Success      204  "No Content"
// @Failure      400  {object}  ProblemDetails
// @Failure      403  {object}  ProblemDetails
// @Failure      404  {object}  ProblemDetails
// @Failure      500  {object}  ProblemDetails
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
		abortWithDomainError(c, typeInvalidID, "invalid user id")
		return
	}

	if userID != rc.UserID && !rc.IsAdmin() {
		abortForbidden(c, "write requires admin role")
		return
	}

	// Flip signature_erasure_pending=true; signature_key/signature_image_hash
	// are deliberately preserved until the reconciler confirms erasure (LLD
	// §8.7 K2) — it needs them to know which S3 object to act on. The
	// reconciler CronJob performs version-aware S3 erasure across primary +
	// replica buckets and clears both fields via ClearSignatureErasurePending.
	// A sync DeleteObject here would only add a delete-marker version in a
	// versioned bucket — the actual signature bytes would linger, breaking
	// GDPR erasure. The reconciler uses DeleteAllVersions for durable erasure.
	if err := h.users.ClearSignature(ctx, rc.TenantID, userID); err != nil {
		handleError(c, err)
		return
	}

	if metrics.SignaturesDeleted != nil {
		metrics.SignaturesDeleted.WithLabelValues().Inc()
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
// @Failure      400  {object}  ProblemDetails
// @Failure      403  {object}  ProblemDetails  "caller lacks the iam-system role"
// @Failure      404  {object}  ProblemDetails
// @Failure      500  {object}  ProblemDetails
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
		abortForbidden(c, "internal endpoint requires iam-system role")
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		abortWithDomainError(c, typeInvalidID, "invalid user id")
		return
	}

	// up:sig cache serves this internal read path without touching the users
	// projection; falls back to DB on miss and back-fills for subsequent calls.
	ref, err := h.users.GetSignatureRef(ctx, rc.TenantID, userID)
	if err != nil {
		handleError(c, err)
		return
	}

	if ref.ObjectKey == "" {
		abortWithDomainError(c, typeSignatureNotFound, "user has no signature")
		return
	}

	// GAP-01: pin the presigned URL to the exact version confirmed at upload
	// time (empty ref.VersionID for pre-GAP-01 rows falls back to whatever
	// S3 currently considers the object's latest version).
	url, err := h.store.PresignGet(ctx, ref.ObjectKey, ref.VersionID)
	if err != nil {
		handleError(c, err)
		return
	}

	c.JSON(http.StatusOK, SignatureURLResponse{
		UserID:             userID,
		SignatureURL:       url,
		SignatureImageHash: ref.Hash,
		UpdatedAt:          ref.UpdatedAt,
	})
}

// presignExpiresInSeconds reports the URL's real lifetime; it used to be a
// hard-coded 300 whatever S3_PRESIGN_EXPIRY_SECONDS was. A store that does not
// report one (test doubles) gets the 5-minute default.
func presignExpiresInSeconds(d time.Duration) int {
	if d <= 0 {
		return 300
	}
	return int(d / time.Second)
}
