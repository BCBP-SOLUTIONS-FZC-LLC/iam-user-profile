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
// @Description  Creates a new user profile record triggered by a Keycloak user-created event. Returns 409 if a profile for the given user_id already exists. email must be a valid lowercase RFC 5322 address. display_name must be 1-255 chars with no control characters (optional). Supply Idempotency-Key to make the call safe for event-retry: the first successful 201 response is cached for 24h and returned verbatim on subsequent calls with the same key.
// @Tags         Internal
// @Accept       json
// @Produce      json
// @Param        Idempotency-Key  header    string            false  "Client-generated idempotency key (UUID recommended, max 128 chars). Successful responses are cached for 24h; retries with the same key return the original 201 without re-executing."  format(uuid)
// @Param        request          body      ProvisionRequest  true   "User provisioning payload"
// @Success      201              {object}  UserResponse
// @Failure      400              {object}  ErrorResponse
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
		c.JSON(http.StatusForbidden, ErrorResponse{Code: "insufficient_permissions", Message: "internal endpoint requires iam-system role"})
		return
	}

	// Content-Type guard: provisioning endpoint only accepts application/json.
	// Gin's ShouldBindBodyWithJSON does not enforce Content-Type on its own;
	// this check closes that gap (LLD §5.1, HTTP spec).
	if ct := c.ContentType(); ct != "application/json" {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Code:    "invalid_content_type",
			Message: "Content-Type must be application/json",
		})
		return
	}

	// Idempotency: atomic set-if-not-exists prevents two concurrent requests with
	// the same key from both executing the provision and hitting a 409 unique conflict.
	// First caller acquires the lock (SetNX succeeds); second caller gets the cached
	// response from the first caller's write after provisioning completes.
	idempotencyKey := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
	if len(idempotencyKey) > 128 {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_idempotency_key", Message: "Idempotency-Key must be 128 characters or fewer"})
		return
	}
	var cacheKey, lockKey string
	if idempotencyKey != "" {
		cacheKey = "provision:idp:" + idempotencyKey
		lockKey = "provision:lock:" + idempotencyKey
		if cached, err := h.cache.Get(ctx, cacheKey); err == nil && len(cached) > 0 {
			c.Header("Idempotency-Key", idempotencyKey)
			c.Data(http.StatusCreated, "application/json; charset=utf-8", cached)
			return
		}
		// Atomic lock: only the first concurrent request proceeds to Provision.
		// The loser checks for a completed response once more; if still missing it
		// returns 409 so the caller retries after a backoff rather than racing the DB
		// unique constraint.
		if acquired, err := h.cache.SetNX(ctx, lockKey, []byte("1"), idempotencyTTL); err == nil && !acquired {
			if cached, err2 := h.cache.Get(ctx, cacheKey); err2 == nil && len(cached) > 0 {
				c.Header("Idempotency-Key", idempotencyKey)
				c.Data(http.StatusCreated, "application/json; charset=utf-8", cached)
				return
			}
			c.JSON(http.StatusConflict, ErrorResponse{Code: "duplicate_request", Message: "a request with this Idempotency-Key is already being processed"})
			return
		}
	}

	var req ProvisionRequest
	if err := bindJSONStrict(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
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

	resp := toUserResponse(user, nil)
	if cacheKey != "" {
		if data, err := json.Marshal(resp); err == nil {
			_ = h.cache.Set(ctx, cacheKey, data, idempotencyTTL)
		}
		c.Header("Idempotency-Key", idempotencyKey)
	}
	c.JSON(http.StatusCreated, resp)
}

// PatchIdentity applies a Keycloak-sourced identity change to a user profile.
//
// @Summary      Patch user identity (internal)
// @Description  Updates identity fields (email, username, display name, job title, attributes) derived from a Keycloak user-updated event. If provided, email must be a valid lowercase RFC 5322 address and display_name must be 1-255 chars with no control characters.
// @Tags         Internal
// @Accept       json
// @Produce      json
// @Param        id       path      string               true  "User UUID"  format(uuid)
// @Param        request  body      PatchIdentityRequest  true  "Identity fields to update"
// @Success      200      {object}  UserResponse
// @Failure      400      {object}  ErrorResponse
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
		c.JSON(http.StatusForbidden, ErrorResponse{Code: "insufficient_permissions", Message: "internal endpoint requires iam-system role"})
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	var req PatchIdentityRequest
	if err := bindJSONStrict(c, &req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_request", Message: err.Error()})
		return
	}

	if req.Email == nil && req.Username == nil && req.DisplayName == nil &&
		req.JobTitle == nil && req.Status == nil &&
		req.Credentials == nil && len(req.DeleteCredentials) == 0 {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "empty_patch", Message: "request body must contain at least one field to update"})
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
	}

	user, err := h.prov.PatchIdentity(ctx, input)
	if err != nil {
		handleError(c, err, h.log)
		return
	}
	c.JSON(http.StatusOK, toUserResponse(user, nil))
}

// DeleteUser soft-deletes a user and scrubs PII from the profile record.
//
// @Summary      Delete user (internal)
// @Description  Soft-deletes the user profile and replaces PII fields with anonymous placeholders (GDPR right to erasure). Triggered by a Keycloak user-deleted event.
// @Tags         Internal
// @Produce      json
// @Param        id   path      string  true  "User UUID"  format(uuid)
// @Success      204  "No Content"
// @Failure      400  {object}  ErrorResponse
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
		c.JSON(http.StatusForbidden, ErrorResponse{Code: "insufficient_permissions", Message: "internal endpoint requires iam-system role"})
		return
	}

	userID, err := uuid.Parse(c.Param("id"))
	if err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{Code: "invalid_id", Message: "invalid user id"})
		return
	}

	if err := h.prov.SoftDelete(ctx, rc.TenantID, userID); err != nil {
		// user_not_found → 204: SoftDelete is idempotent; a missing or
		// already-deleted user is treated as success so the Event Consumer
		// can safely retry without side-effects (LLD §5.4 #17, §8.7).
		// Note: in production SoftDelete converts ErrUserNotFound → nil,
		// so this branch is reached only via direct error injection tests.
		if de, ok := unwrapDomainError(err); ok && de.Code == "user_not_found" {
			c.Status(http.StatusNoContent)
			return
		}
		handleError(c, err, h.log)
		return
	}
	if metrics.UsersDeleted != nil {
		metrics.UsersDeleted.WithLabelValues(os.Getenv("BUILD_VERSION")).Inc()
	}
	c.Status(http.StatusNoContent)
}
