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

		// Three reserved principals are not UUIDs and are bridged here:
		//   - "iam-system" (Event Consumer, Delegation, Org & Membership) →
		//     uuid.Nil; handlers check HasRole("iam-system").
		//   - "llm-system" (llm-workers, LLD rev 0.76) → LLMSystemUUID (…00d1);
		//     RequireInternalCaller / RejectLLMSystemPrincipal hold it to
		//     llmSystemAllowedRoutes.
		//   - "notification-system" (Notification) → NotificationSystemUUID
		//     (…00e1); held to notificationSystemAllowedRoutes the same way.
		// Any other non-UUID user ID is a misconfigured gateway and gets a 401.
		var userID uuid.UUID
		switch platformRc.UserID {
		case requestctx.IamSystemPrincipal:
			userID = uuid.Nil
		case requestctx.LLMSystemPrincipal:
			userID = requestctx.LLMSystemUUID
		case requestctx.NotificationSystemPrincipal:
			userID = requestctx.NotificationSystemUUID
		default:
			id, err := uuid.Parse(platformRc.UserID)
			if err != nil {
				gincommon.AbortWithProblem(c, problem.NewUnauthorizedError("x-user-id header is not a valid UUID"))
				return
			}
			userID = id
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
//
// The router's internal group uses RequireInternalCaller instead, which also
// admits llm-system on llmSystemAllowedRoutes; this stays for gates that
// must accept iam-system only.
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

// llmSystemAllowedRoutes is the per-route allow-list of the llm-system
// principal (the llm-workers Temporal workers, LLD rev 0.76), keyed
// "METHOD fullpath" as Gin registers it. Workers have no user request, so
// before each section they read the principal's llm-context (prompt layer 3);
// that is the only route of this service they need. Every other route answers
// llm-system with 403.
var llmSystemAllowedRoutes = map[string]bool{
	"GET /api/v1/internal/users/:id/llm-context": true, // #13 — llm-workers prompt layer 3
}

// llmSystemAllowed reports whether the matched route is on llm-system's
// allow-list.
func llmSystemAllowed(c *gin.Context) bool {
	return llmSystemAllowedRoutes[c.Request.Method+" "+c.FullPath()]
}

// notificationSystemAllowedRoutes is the per-route allow-list of the
// notification-system principal (Notification's router, dispatcher, and api),
// keyed "METHOD fullpath" as c.FullPath reports it (the registered `\:` escape
// comes back as a plain colon). Every other route answers
// notification-system with 403.
var notificationSystemAllowedRoutes = map[string]bool{
	"POST /api/v1/internal/users:notification-context": true, // C-UP-2 — batch recipient context
}

// notificationSystemAllowed reports whether the matched route is on
// notification-system's allow-list.
func notificationSystemAllowed(c *gin.Context) bool {
	return notificationSystemAllowedRoutes[c.Request.Method+" "+c.FullPath()]
}

// RequireInternalCaller gates the /api/v1/internal group. It accepts:
//   - the llm-system principal (by x-user-id or role) only on
//     llmSystemAllowedRoutes, and the notification-system principal only on
//     notificationSystemAllowedRoutes — even when either also claims
//     iam-system, so neither can widen its access by adding roles;
//   - any other caller holding the iam-system role, on every internal route.
//
// Everything else gets 403. NetworkPolicy is the primary control; this is the
// application-layer defence in depth, and handlers re-check their own role.
func RequireInternalCaller() gin.HandlerFunc {
	return func(c *gin.Context) {
		rc, ok := mustRC(c)
		if !ok {
			return
		}
		if rc.IsLLMSystem() {
			if llmSystemAllowed(c) {
				c.Next()
				return
			}
			gincommon.AbortWithProblem(c, problem.NewForbiddenError("llm-system is not authorised on this internal route"))
			return
		}
		if rc.IsNotificationSystem() {
			if notificationSystemAllowed(c) {
				c.Next()
				return
			}
			gincommon.AbortWithProblem(c, problem.NewForbiddenError("notification-system is not authorised on this internal route"))
			return
		}
		if !rc.HasRole(requestctx.IamSystemPrincipal) {
			gincommon.AbortWithProblem(c, problem.NewForbiddenError("internal routes require iam-system role"))
			return
		}
		c.Next()
	}
}

// RejectLLMSystemPrincipal refuses the llm-system principal (by x-user-id or
// role) on the user-facing /api/v1/users routes with 403. It is a service
// principal, never a user: it must not read or write a profile as "self",
// and roles sent beside it (tenant_admin, …) must not widen what it reaches.
func RejectLLMSystemPrincipal() gin.HandlerFunc {
	return func(c *gin.Context) {
		rc, ok := requestctx.FromContext(c.Request.Context())
		if ok && rc.IsLLMSystem() {
			gincommon.AbortWithProblem(c, problem.NewForbiddenError("the llm-system principal is accepted only on GET /api/v1/internal/users/:id/llm-context"))
			return
		}
		c.Next()
	}
}

// RejectNotificationSystemPrincipal is the notification-system counterpart of
// RejectLLMSystemPrincipal for the user-facing routes.
func RejectNotificationSystemPrincipal() gin.HandlerFunc {
	return func(c *gin.Context) {
		rc, ok := requestctx.FromContext(c.Request.Context())
		if ok && rc.IsNotificationSystem() {
			gincommon.AbortWithProblem(c, problem.NewForbiddenError("the notification-system principal is accepted only on POST /api/v1/internal/users:notification-context"))
			return
		}
		c.Next()
	}
}
