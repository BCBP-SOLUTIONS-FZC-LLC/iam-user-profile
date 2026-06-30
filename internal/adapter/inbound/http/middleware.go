package http

import (
	"net/http"
	"os"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// GUCBridgeMiddleware must run after gincommon.ProtectedMiddlewares.
// It reads the gincommon RequestContext and:
//  1. Stores a typed requestctx.RequestContext (uuid.UUID IDs) for handlers.
//  2. Calls pgcommon.WithGUCSet so the pool injects RLS GUCs on every transaction.
func GUCBridgeMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		platformRc, ok := gincommon.RequestContext(c)
		if !ok {
			c.Next()
			return
		}

		// "iam-system" is the documented system principal used by internal callers
		// (Event Consumer, Org & Membership). It is intentionally not a UUID; the
		// typed RequestContext stores uuid.Nil and handlers check HasRole("iam-system").
		// Any other non-UUID user ID is a misconfigured gateway and gets a 401.
		userID, err := uuid.Parse(platformRc.UserID)
		if err != nil && platformRc.UserID != "iam-system" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, ErrorResponse{
				Code:    "invalid_identity",
				Message: "x-user-id header is not a valid UUID",
			})
			return
		}
		tenantID, err := uuid.Parse(platformRc.TenantID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, ErrorResponse{
				Code:    "invalid_identity",
				Message: "x-tenant-id header is not a valid UUID",
			})
			return
		}

		// Typed request context for handlers
		rc := &requestctx.RequestContext{
			UserID:    userID,
			TenantID:  tenantID,
			Roles:     platformRc.Roles,
			ClientIP:  platformRc.ClientIP,
			UserAgent: c.Request.Header.Get("User-Agent"),
		}
		ctx := requestctx.WithContext(c.Request.Context(), rc)

		// WithGUCSet (not WithValidatedGUCSet) is deliberate: both user ID and
		// tenant ID are already parsed as uuid.UUID above, so the values stored
		// in the GUC set are structurally valid before they reach the DB.
		// WithValidatedGUCSet would re-validate the same strings at the pool
		// layer with no additional safety gain (LLD §3.3.2 — accepted).
		g, _ := pgcommon.GUCSetFromContext(ctx)
		g.UserID = platformRc.UserID
		g.TenantID = platformRc.TenantID
		g.TenantRoles = platformRc.Roles
		ctx = pgcommon.WithGUCSet(ctx, g)

		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// RequireSystemRole is a Gin middleware that rejects any caller that does not
// present the "iam-system" role. Apply to internal route groups as defense-in-depth
// alongside the Kubernetes NetworkPolicy that prevents external traffic.
func RequireSystemRole() gin.HandlerFunc {
	return func(c *gin.Context) {
		rc, ok := mustRC(c)
		if !ok {
			return
		}
		if !rc.HasRole("iam-system") {
			c.AbortWithStatusJSON(http.StatusForbidden, ErrorResponse{
				Code:    "insufficient_permissions",
				Message: "internal routes require iam-system role",
			})
			return
		}
		c.Next()
	}
}

// handleError maps domain errors to HTTP status codes and logs unhandled errors
// via the injected Zap-backed logger so they reach the same sink as all other logs.
func handleError(c *gin.Context, err error, log HandlerLogger) {
	if de, ok := unwrapDomainError(err); ok {
		status := domainErrorStatus(de.Code)
		c.AbortWithStatusJSON(status, ErrorResponse{Code: de.Code, Message: de.Message})
		return
	}
	log.Error("unhandled error", map[string]interface{}{
		"error": err.Error(),
		"path":  c.Request.URL.Path,
	})
	msg := "an unexpected error occurred"
	if appEnv := os.Getenv("APP_ENV"); appEnv == "dev" || appEnv == "development" || appEnv == "local" {
		msg = err.Error()
	}
	c.AbortWithStatusJSON(http.StatusInternalServerError, ErrorResponse{
		Code:    "internal_error",
		Message: msg,
	})
}

func domainErrorStatus(code string) int {
	switch code {
	case "user_not_found":
		return http.StatusNotFound
	case "user_already_exists", "version_conflict":
		return http.StatusConflict
	case "insufficient_permissions":
		return http.StatusForbidden
	case "rate_limited":
		return http.StatusTooManyRequests
	case "dependency_unavailable":
		return http.StatusServiceUnavailable
	case "invalid_size":
		return http.StatusRequestEntityTooLarge
	case "invalid_version", "invalid_delegate", "invalid_timezone", "invalid_locale",
		"unknown_model", "invalid_channel", "invalid_urgency_threshold",
		"invalid_content_type", "hash_mismatch", "invalid_ooo_window":
		return http.StatusUnprocessableEntity
	default:
		return http.StatusInternalServerError
	}
}
