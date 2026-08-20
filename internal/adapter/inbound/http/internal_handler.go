package http

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

const idempotencyTTL = 24 * time.Hour

type InternalHandler struct {
	prov  *service.ProvisioningService
	cache port.Cache
	log   HandlerLogger
}

func NewInternalHandler(prov *service.ProvisioningService, cache port.Cache, log HandlerLogger) *InternalHandler {
	return &InternalHandler{prov: prov, cache: cache, log: log}
}

// ProvisionUser provisions or JIT-creates a user profile record.
//
// @Summary      Provision user (internal)
// @Description  Creates a new user profile record triggered by a Keycloak user-created event. Returns 409 if a profile for the given user_id already exists. email must be a valid lowercase RFC 5322 address. display_name must be 1-255 chars with no control characters (optional). Supply Idempotency-Key to make the call safe for event-retry: the first successful 200 response is cached for 24h and returned verbatim on subsequent calls with the same key. Response status is 200 OK (LLD §8.8.15 sequence).
// @Tags         Internal
// @Accept       json
// @Produce      json
// @Param        Idempotency-Key  header    string            false  "Client-generated idempotency key (UUID recommended, max 128 chars). Successful responses are cached for 24h; retries with the same key return the original 200 without re-executing."  format(uuid)
// @Param        request          body      ProvisionRequest  true   "User provisioning payload"
// @Success      200              {object}  UserResponse
// @Failure      400              {object}  ErrorResponse
// @Failure      403              {object}  ErrorResponse  "caller lacks the iam-system role"
// @Failure      409              {object}  ErrorResponse
// @Failure      422              {object}  ErrorResponse  "input validation failed (email format or display_name)"
// @Failure      500              {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Security     TenantRoles
// @Router       /internal/users [post]
func (h *InternalHandler) ProvisionUser(c *gin.Context) {
	ctx := c.Request.Context()

	// Explicit role guard — defence-in-depth on top of middleware network policy.
	callerRC, ok := mustRC(c)
	if !ok {
		return
	}
	if !callerRC.HasRole("iam-system") {
		c.JSON(http.StatusForbidden, newErrorResponse(c, "insufficient_permissions", "internal endpoint requires iam-system role", nil))
		return
	}

	// Content-Type enforcement lives in the RequireJSONContentType() middleware
	// on the /api/v1 group, which returns 415 unsupported_media_type. No local
	// check needed here.

	// Idempotency: atomic set-if-not-exists prevents two concurrent requests with
	// the same key from both executing the provision and hitting a 409 unique conflict.
	// First caller acquires the lock (SetNX succeeds); second caller gets the cached
	// response from the first caller's write after provisioning completes.
	idempotencyKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if len(idempotencyKey) > 128 {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_idempotency_key", "Idempotency-Key must be 128 characters or fewer", nil))
		return
	}
	var cacheKey, lockKey string
	if idempotencyKey != "" {
		cacheKey = "provision:idp:" + idempotencyKey
		lockKey = "provision:lock:" + idempotencyKey
		if cached, err := h.cache.Get(ctx, cacheKey); err == nil && len(cached) > 0 {
			c.Header("Idempotency-Key", idempotencyKey)
			c.Data(http.StatusOK, "application/json; charset=utf-8", cached)
			return
		}
		// Atomic lock: only the first concurrent request proceeds to Provision.
		// The loser checks for a completed response once more; if still missing it
		// returns 409 so the caller retries after a backoff rather than racing the DB
		// unique constraint.
		if acquired, err := h.cache.SetNX(ctx, lockKey, []byte("1"), idempotencyTTL); err == nil && !acquired {
			if cached, err2 := h.cache.Get(ctx, cacheKey); err2 == nil && len(cached) > 0 {
				c.Header("Idempotency-Key", idempotencyKey)
				c.Data(http.StatusOK, "application/json; charset=utf-8", cached)
				return
			}
			c.JSON(http.StatusConflict, newErrorResponse(c, "duplicate_request", "a request with this Idempotency-Key is already being processed", nil))
			return
		}
	}

	var req ProvisionRequest
	if err := bindJSONStrict(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_request", safeBindErrMessage(err), nil))
		return
	}

	// Normalize username to lowercase before validation (IdP may send mixed case).
	if req.Username != "" {
		req.Username = strings.ToLower(req.Username)
	}

	var errs []service.FieldError
	errs = append(errs, service.ValidateEmail("email", req.Email)...)
	if req.DisplayName != "" {
		errs = append(errs, service.ValidateDisplayName("display_name", req.DisplayName)...)
	}
	if req.JobTitle != "" {
		errs = append(errs, service.ValidateJobTitle("job_title", req.JobTitle)...)
	}
	if req.Username != "" {
		errs = append(errs, service.ValidateUsername("username", req.Username)...)
	}
	if req.Source != "" {
		errs = append(errs, service.ValidateUserSource("source", req.Source)...)
	}
	if len(req.Credentials) > 0 {
		errs = append(errs, service.ValidateCredentials("credentials", req.Credentials)...)
	}
	// Provision runs as system; use header-verified tenant, not the body-supplied value.
	rc := &requestctx.RequestContext{UserID: req.UserID, TenantID: callerRC.TenantID}
	if respondValidationErrors(c, h.log, errs, rc) {
		return
	}

	ctx = requestctx.WithContext(ctx, &requestctx.RequestContext{
		UserID:    req.UserID,
		TenantID:  callerRC.TenantID,
		Roles:     []string{"iam-system"},
		ClientIP:  callerRC.ClientIP,
		UserAgent: callerRC.UserAgent,
	})

	input := service.ProvisionInput{
		UserID:      req.UserID,
		TenantID:    callerRC.TenantID,
		Email:       req.Email,
		Username:    req.Username,
		DisplayName: req.DisplayName,
		JobTitle:    req.JobTitle,
		Source:      domain.UserSource(req.Source),
		Credentials: req.Credentials,
	}

	user, err := h.prov.Provision(ctx, input)
	if err != nil {
		// Release the lock so the caller can retry with the same Idempotency-Key
		// after fixing the underlying error (e.g. validation failure, DB conflict).
		if lockKey != "" {
			_ = h.cache.Delete(ctx, lockKey)
		}
		handleError(c, err, h.log)
		return
	}

	if metrics.UsersProvisioned != nil {
		metrics.UsersProvisioned.WithLabelValues(os.Getenv("BUILD_VERSION")).Inc()
	}

	resp := toUserResponse(user, nil, true) // internal iam-system caller — full record
	if cacheKey != "" {
		if data, err := json.Marshal(resp); err == nil {
			_ = h.cache.Set(ctx, cacheKey, data, idempotencyTTL)
		}
		c.Header("Idempotency-Key", idempotencyKey)
	}
	// LLD §8.8.15: provisioning returns 200 OK (the record is either newly created
	// or the existing row is returned when the caller retries with the same
	// Idempotency-Key).
	c.JSON(http.StatusOK, resp)
}

// PatchIdentity applies a Keycloak-sourced identity change to a user profile.
//
// @Summary      Patch user identity (internal)
// @Description  Updates identity fields (email, username, display name, job title, attributes) derived from a Keycloak user-updated event. If provided, email must be a valid lowercase RFC 5322 address and display_name must be 1-255 chars with no control characters. `event_time` is intended for the Event Consumer only — it is the Keycloak webhook envelope timestamp used by the recency guard (LLD §8.8.16); direct callers should omit it. When `event_time` is supplied but is <= `users.last_idp_sync_at`, the patch is silently accepted as a no-op (HTTP 200 with the unchanged record) and the response carries `X-IdP-Sync-Skipped: true`.
// @Tags         Internal
// @Accept       json
// @Produce      json
// @Param        id       path      string               true  "User UUID"  format(uuid)
// @Param        request  body      PatchIdentityRequest  true  "Identity fields to update"
// @Success      200      {object}  UserResponse
// @Failure      400      {object}  ErrorResponse
// @Failure      403      {object}  ErrorResponse  "caller lacks the iam-system role"
// @Failure      404      {object}  ErrorResponse
// @Failure      422      {object}  ErrorResponse  "input validation failed (email or display_name)"
// @Failure      500      {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Security     TenantRoles
// @Router       /internal/users/{id} [patch]
func (h *InternalHandler) PatchIdentity(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}
	if !rc.HasRole("iam-system") {
		c.JSON(http.StatusForbidden, newErrorResponse(c, "insufficient_permissions", "internal endpoint requires iam-system role", nil))
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid user id", nil))
		return
	}

	var req PatchIdentityRequest
	if err := bindJSONStrict(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_request", safeBindErrMessage(err), nil))
		return
	}

	if req.Email == nil && req.Username == nil && req.DisplayName == nil &&
		req.JobTitle == nil && req.Status == nil &&
		req.Credentials == nil && len(req.DeleteCredentials) == 0 {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "empty_patch", "request body must contain at least one field to update", nil))
		return
	}

	// Normalize username to lowercase before validation (IdP may send mixed case).
	if req.Username != nil {
		normalized := strings.ToLower(*req.Username)
		req.Username = &normalized
	}

	var errs []service.FieldError
	if req.Email != nil {
		errs = append(errs, service.ValidateEmail("email", *req.Email)...)
	}
	if req.DisplayName != nil && *req.DisplayName != "" {
		errs = append(errs, service.ValidateDisplayName("display_name", *req.DisplayName)...)
	}
	if req.JobTitle != nil {
		errs = append(errs, service.ValidateJobTitle("job_title", *req.JobTitle)...)
	}
	if req.Username != nil {
		errs = append(errs, service.ValidateUsername("username", *req.Username)...)
	}
	if req.Status != nil {
		errs = append(errs, service.ValidateUserStatus("status", *req.Status)...)
		// LLD §8.7: deletion must go through DELETE /internal/users/:id which
		// runs the PII scrub + inbound-delegate sweep in a single transaction.
		// A PATCH with status=deleted would flip the flag without scrubbing,
		// leaving the row identifiable and other users still delegated to it.
		if *req.Status == string(domain.UserStatusDeleted) {
			errs = append(errs, service.FieldError{
				Field:   "status",
				Code:    "invalid_status_transition",
				Message: "cannot transition to deleted via PATCH — use DELETE /internal/users/:id",
			})
		}
	}
	if respondValidationErrors(c, h.log, errs, rc) {
		return
	}

	input := service.PatchIdentityInput{
		UserID:            userID,
		TenantID:          rc.TenantID,
		Email:             req.Email,
		Username:          req.Username,
		DisplayName:       req.DisplayName,
		JobTitle:          req.JobTitle,
		Status:            (*domain.UserStatus)(req.Status),
		Credentials:       req.Credentials,
		DeleteCredentials: req.DeleteCredentials,
		EventTime:         req.EventTime,
	}

	result, err := h.prov.PatchIdentity(ctx, input)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	// Recency-guard skip: emit the counter so operators can see webhook
	// reordering rates in Grafana. Return 200 with the unchanged record so
	// the caller (Event Consumer) does not retry. Surface the skip via a
	// response header so direct callers can distinguish "applied" from
	// "silently rejected as stale".
	if result.Skipped {
		c.Header("X-IdP-Sync-Skipped", "true")
		if metrics.StaleIdpSyncSkipped != nil {
			metrics.StaleIdpSyncSkipped.WithLabelValues(os.Getenv("BUILD_VERSION")).Inc()
		}
	}
	c.JSON(http.StatusOK, toUserResponse(result.User, nil, true))
}

// DeleteUser soft-deletes a user and scrubs PII from the profile record.
//
// @Summary      Delete user (internal)
// @Description  Soft-deletes the user profile and replaces PII fields with anonymous placeholders (GDPR right to erasure). Triggered by a Keycloak user-deleted event. Returns 200 OK per LLD §8.8.17 (idempotent — repeated deletes for the same user id also return 200).
// @Tags         Internal
// @Produce      json
// @Param        id   path      string  true  "User UUID"  format(uuid)
// @Success      200  "OK"
// @Failure      400  {object}  ErrorResponse
// @Failure      403  {object}  ErrorResponse  "caller lacks the iam-system role"
// @Failure      404  {object}  ErrorResponse
// @Failure      500  {object}  ErrorResponse
// @Security     UserID
// @Security     TenantID
// @Security     TenantRoles
// @Router       /internal/users/{id} [delete]
func (h *InternalHandler) DeleteUser(c *gin.Context) {
	ctx := c.Request.Context()
	rc, ok := mustRC(c)
	if !ok {
		return
	}
	if !rc.HasRole("iam-system") {
		c.JSON(http.StatusForbidden, newErrorResponse(c, "insufficient_permissions", "internal endpoint requires iam-system role", nil))
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, newErrorResponse(c, "invalid_id", "invalid user id", nil))
		return
	}

	if err := h.prov.SoftDelete(ctx, rc.TenantID, userID); err != nil {
		// user_not_found → 204: SoftDelete is idempotent; a missing or
		// already-deleted user is treated as success so the Event Consumer
		// can safely retry without side-effects (LLD §5.4 #17, §8.7).
		// Note: in production SoftDelete converts ErrUserNotFound → nil,
		// so this branch is reached only via direct error injection tests.
		if de, ok := unwrapDomainError(err); ok && de.Code == "user_not_found" {
			c.Status(http.StatusOK)
			return
		}
		handleError(c, err, h.log)
		return
	}
	if metrics.UsersDeleted != nil {
		metrics.UsersDeleted.WithLabelValues(os.Getenv("BUILD_VERSION")).Inc()
	}
	// LLD §8.8.17: soft-delete returns 200 OK (idempotent — the deletion is a
	// no-op on already-deleted users and still succeeds).
	c.Status(http.StatusOK)
}
