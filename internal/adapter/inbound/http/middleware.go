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

		userID, _ := uuid.Parse(platformRc.UserID)
		tenantID, _ := uuid.Parse(platformRc.TenantID)

		// Typed request context for handlers
		rc := &requestctx.RequestContext{
			UserID:   userID,
			TenantID: tenantID,
			Roles:    platformRc.Roles,
		}
		ctx := requestctx.WithContext(c.Request.Context(), rc)

		// Bridge to pgcommon GUCSet — obtain zero value via GUCSetFromContext,
		// populate exported fields, store back. This avoids importing the
		// platform-pgcommon internal package directly.
		g, _ := pgcommon.GUCSetFromContext(ctx)
		g.UserID = platformRc.UserID
		g.TenantID = platformRc.TenantID
		g.TenantRoles = platformRc.Roles
		ctx = pgcommon.WithGUCSet(ctx, g)

		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// handleError maps domain errors to HTTP status codes and logs unhandled errors
// via the injected Zap-backed logger so they reach the same sink as all other logs.
func handleError(c *gin.Context, err error, log HandlerLogger) {
	if de, ok := unwrapDomainError(err); ok {
		status := domainErrorStatus(de.Code)
		c.JSON(status, ErrorResponse{Code: de.Code, Message: de.Message})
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
	c.JSON(http.StatusInternalServerError, ErrorResponse{
		Code:    "internal_error",
		Message: msg,
	})
}

func domainErrorStatus(code string) int {
	switch code {
	case "user_not_found":
		return http.StatusNotFound
	case "version_conflict":
		return http.StatusConflict
	case "insufficient_permissions":
		return http.StatusForbidden
	case "rate_limited":
		return http.StatusTooManyRequests
	case "invalid_version", "invalid_delegate", "invalid_timezone", "invalid_locale",
		"unknown_model", "invalid_channel", "invalid_urgency_threshold",
		"invalid_content_type", "invalid_size", "hash_mismatch", "ooo_window_invalid":
		return http.StatusUnprocessableEntity
	default:
		return http.StatusInternalServerError
	}
}
