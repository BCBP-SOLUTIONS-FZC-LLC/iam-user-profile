package http

import (
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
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
			gincommon.AbortWithProblem(c, problem.NewUnauthorizedError("x-user-id header is not a valid UUID"))
			return
		}
		tenantID, err := uuid.Parse(platformRc.TenantID)
		if err != nil {
			gincommon.AbortWithProblem(c, problem.NewUnauthorizedError("x-tenant-id header is not a valid UUID"))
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

// RequireJSONContentType rejects POST/PUT/PATCH requests that do not declare
// application/json as their Content-Type. Applied at the write-route level so
// handlers can rely on the body decoder receiving JSON (LLD §5.1). Requests
// with no body or non-mutating methods pass through untouched.
//
// The status code is 415 Unsupported Media Type — an HTTP-level protocol
// error that is intentionally distinct from the 422 `invalid_content_type`
// domain error emitted by signature-body validation (see LLD §17). Using
// `unsupported_media_type` (415) here keeps a single error code from
// straddling two different HTTP statuses.
func RequireJSONContentType() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch:
		default:
			c.Next()
			return
		}
		if c.Request.ContentLength == 0 {
			c.Next()
			return
		}
		if c.ContentType() != "application/json" {
			gincommon.AbortWithProblem(c, problem.NewError(problem.TypeUnsupportedMediaType, "Content-Type must be application/json"))
			return
		}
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
			gincommon.AbortWithProblem(c, problem.NewForbiddenError("internal routes require iam-system role"))
			return
		}
		c.Next()
	}
}
