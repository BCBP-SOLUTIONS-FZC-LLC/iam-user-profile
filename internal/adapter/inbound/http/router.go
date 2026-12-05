// Package http's router.go is the single source of truth for this
// service's HTTP surface: every path, method, middleware, and route group.
// It mirrors iam-org-membership's own router.go — main.go's job is to
// construct dependencies and call NewRouter, not to encode routing
// decisions itself.
package http

import (
	"context"
	"crypto/subtle"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
)

// Pinger is satisfied by any dependency /readyz must check. The Postgres
// pool, Valkey cache, and outbox runner are each wrapped to implement it by
// the composition root (cmd/server/main.go) — this package never imports
// those concrete outbound types directly.
type Pinger interface {
	Health(ctx context.Context) error
}

// DocsConfig controls whether — and how — the interactive docs surface
// (Swagger UI, AsyncAPI catalog) is exposed. Outside production
// (APP_ENV=prod) it's always on; in production it's opt-in via Enabled and, if AuthToken is set, gated
// behind a bearer token so the API surface isn't exposed to the open
// internet by default.
type DocsConfig struct {
	// Environment is APP_ENV: one of local/dev/test/staging/prod (the
	// platform observability vocabulary — gincommon rejects any other value).
	Environment string
	Enabled     bool
	AuthToken   string
}

// envProd is the production APP_ENV value. "production" is not accepted by
// platform-gincommon's observability identity, so the service cannot start
// with it.
const envProd = "prod"

// requestTimeout is the hard per-request deadline, applied innermost by
// ObservabilityMiddlewares when GinConfig.RequestTimeout is unset.
const requestTimeout = 30 * time.Second

func (d DocsConfig) active() bool {
	return d.Environment != envProd || d.Enabled
}

// RouterConfig bundles every dependency NewRouter needs: the already-built
// handlers (composition root's job to construct), the three readiness
// pingers, and the shared gincommon/docs configuration.
type RouterConfig struct {
	GinConfig gincommon.Config
	Docs      DocsConfig

	UserHandler         *UserHandler
	AvailabilityHandler *AvailabilityHandler
	PreferencesHandler  *PreferencesHandler
	LLMContextHandler   *LLMContextHandler
	SignatureHandler    *SignatureHandler
	InternalHandler     *InternalHandler
	// NotificationContextHandler serves POST /internal/users:notification-context (C-UP-2).
	NotificationContextHandler *NotificationContextHandler

	Postgres Pinger
	// SysPostgres is optional — the BYPASSRLS *pgcommon.Pool used by
	// cross-tenant compliance/reconciler paths (LLD §4.4), deliberately with
	// no GUCProvider so it sees across every tenant. Same Pinger wiring as
	// Postgres above (via Ping/Health) — it's a separate physical connection
	// pool from the app pool, so a credential rotation or network partition
	// specific to that role would otherwise go unnoticed here. Left nil,
	// this check is skipped.
	SysPostgres Pinger
	Cache       Pinger
	Outbox      Pinger
}

// Router owns the Gin engine for this service.
type Router struct {
	engine *gin.Engine
}

// Handler returns the http.Handler to serve.
func (r *Router) Handler() http.Handler { return r.engine }

// NewRouter builds and wires every route this service exposes: the docs
// surface, the unauthenticated infra probes, and the protected
// /api/v1/* business + internal routes.
func NewRouter(cfg RouterConfig) *Router {
	r := gin.New()
	// Return 405 Method Not Allowed (with Allow header) when a path exists
	// but the HTTP method is not registered, instead of the default 404.
	r.HandleMethodNotAllowed = true

	// 1 MB body cap to prevent memory exhaustion via oversized credentials
	// maps, template arrays, or context-document lists.
	r.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		c.Next()
	})
	// Rate-limiting strategy: application-level limits are applied only where
	// the risk of abuse is highest and burst behaviour must be bounded per user:
	//   • POST /users:batch         — 20 req/s per user (CPU + DB fan-out cost)
	//   • POST /users/{id}/signature — 10 req/min per user (S3 presign bearer creds)
	// All other endpoints are protected at the infrastructure layer: the Envoy
	// Gateway BackendTrafficPolicy (deploy/helm/templates/backendtrafficpolicy.yaml)
	// applies per-tenant token-bucket limits before requests reach this service.
	// If running without an Envoy Gateway (e.g. local dev), consider adding
	// per-IP limits via a reverse proxy or enabling RATE_LIMIT_ALL_ENDPOINTS=true
	// once that env var is wired (tracked as a future hardening item).
	// Panic recovery, request-ID, tracing, correlation, metrics, logging, the
	// 30 s request deadline (innermost, via Config.RequestTimeout, so metrics,
	// logs and spans record the same 503 the client gets) and the global
	// RFC 9457 error handler that renders any c.Error() call — and every
	// bodiless error status, including unregistered-route 404/405 — as
	// application/problem+json.
	ginCfg := cfg.GinConfig
	if ginCfg.RequestTimeout <= 0 {
		ginCfg.RequestTimeout = requestTimeout
	}
	r.Use(gincommon.ObservabilityMiddlewares(ginCfg)...)

	// The docs surface sits behind ObservabilityMiddlewares too, so its 401/404
	// are platform problems carrying a traceId like every other error.
	registerDocsRoutes(r, cfg)
	registerInfraRoutes(r, cfg)
	registerAPIRoutes(r, cfg)

	return &Router{engine: r}
}

// ── Infra routes (unauthenticated, load balancers + k8s probes send no
// headers) ───────────────────────────────────────────────────────────────

type healthHandlers struct {
	postgres    Pinger
	sysPostgres Pinger // optional — see RouterConfig.SysPostgres
	cache       Pinger
	outbox      Pinger
}

func registerInfraRoutes(r *gin.Engine, cfg RouterConfig) {
	h := &healthHandlers{postgres: cfg.Postgres, sysPostgres: cfg.SysPostgres, cache: cfg.Cache, outbox: cfg.Outbox}
	r.GET("/healthz", gincommon.HealthHandler())
	r.GET("/readyz", h.readyz)
	// /metrics is served on its own dedicated port (METRICS_PORT, see
	// cmd/server/main.go's metricsServer) — not on this router — so
	// scraping never shares a listener with tenant-facing/gateway traffic.
	// Mirrors iam-org-membership's and iam-tender-acl's identical split.
}

// readyz checks Postgres, Valkey, and the outbox runner, and reports 503
// with a per-dependency breakdown if any of them is not ready.
func (h *healthHandlers) readyz(c *gin.Context) {
	ctx := c.Request.Context()
	healthy := true
	checks := gin.H{}

	if err := h.postgres.Health(ctx); err != nil {
		checks["database"] = "down"
		healthy = false
	} else {
		checks["database"] = "ok"
	}
	// sysPostgres (BYPASSRLS pool) and the cache are reported but do NOT
	// gate readiness. Both are optional for serving requests: the system pool
	// is used only by background sweeps and exporters, and the cache falls
	// back to Postgres. Failing readiness on them took EVERY replica out of
	// rotation at the same moment — a Valkey failover or a rotation of the
	// system role's credential became a full service outage, although the
	// pods could serve. Their outage shows as "degraded" here and in their
	// own signals (sweep errors, cache-failure logs, Valkey alerts).
	if h.sysPostgres != nil {
		if err := h.sysPostgres.Health(ctx); err != nil {
			checks["sys_database"] = "degraded"
		} else {
			checks["sys_database"] = "ok"
		}
	}
	if err := h.cache.Health(ctx); err != nil {
		checks["cache"] = "degraded"
	} else {
		checks["cache"] = "ok"
	}
	// Gate readiness on the outbox runner completing its first successful
	// poll cycle — signals the DB connection and outbox schema are healthy.
	if err := h.outbox.Health(ctx); err != nil {
		checks["outbox"] = "initialising"
		healthy = false
	} else {
		checks["outbox"] = "ok"
	}

	status := http.StatusOK
	overall := "ready"
	if !healthy {
		status = http.StatusServiceUnavailable
		overall = "not ready"
	}
	c.JSON(status, gin.H{"status": overall, "checks": checks})
}

// ── Docs surface ─────────────────────────────────────────────────────────

func registerDocsRoutes(r *gin.Engine, cfg RouterConfig) {
	if !cfg.Docs.active() {
		return
	}

	// Defense-in-depth security headers for the docs surface. Swagger UI
	// requires 'unsafe-inline' and 'unsafe-eval' for its bundled JS.
	secHeaders := func(c *gin.Context) {
		c.Header("X-Frame-Options", "DENY")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Security-Policy",
			"default-src 'self'; script-src 'self' 'unsafe-inline' 'unsafe-eval'; "+
				"style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'")
		c.Next()
	}

	var authMiddleware gin.HandlerFunc = func(c *gin.Context) { c.Next() }
	if cfg.Docs.Environment == envProd {
		// In production, gate docs behind a static bearer token. Leave
		// AuthToken empty to skip the guard (logged as a warning — ensure
		// the deployment is not internet-reachable).
		if cfg.Docs.AuthToken != "" {
			token := cfg.Docs.AuthToken
			want := []byte("Bearer " + token)
			authMiddleware = func(c *gin.Context) {
				// Constant-time: a byte-wise != leaks the token's prefix length.
				if subtle.ConstantTimeCompare([]byte(c.GetHeader("Authorization")), want) != 1 {
					gincommon.AbortWithProblem(c, problem.NewUnauthorizedError("Docs require Authorization: Bearer <DOCS_AUTH_TOKEN>."))
				}
			}
		} else {
			// Fail closed: production docs without a token are not served at
			// all (they used to be served unauthenticated with a warning).
			if cfg.GinConfig.Logger != nil {
				cfg.GinConfig.Logger.Warn("DOCS_ENABLED in production without DOCS_AUTH_TOKEN — docs are not served; set DOCS_AUTH_TOKEN", nil)
			}
			authMiddleware = func(c *gin.Context) {
				gincommon.AbortWithProblem(c, problem.NewNotFoundError("Docs are disabled: DOCS_AUTH_TOKEN is not set."))
			}
		}
	}

	stdSwagger := ginSwagger.WrapHandler(swaggerFiles.Handler)
	r.GET("/swagger/*any", secHeaders, authMiddleware, func(c *gin.Context) {
		switch {
		case strings.HasSuffix(c.Request.URL.Path, "/index.css"):
			SwaggerThemeHandler(c)
		case strings.HasSuffix(c.Request.URL.Path, "/swagger-initializer.js"):
			SwaggerInitializerHandler(c)
		default:
			stdSwagger(c)
		}
	})
	r.GET("/asyncapi", secHeaders, authMiddleware, AsyncAPIHandler)
	r.GET("/asyncapi.yaml", secHeaders, authMiddleware, AsyncAPIYAMLHandler)
}

// ── Business API routes ──────────────────────────────────────────────────

func registerAPIRoutes(r *gin.Engine, cfg RouterConfig) {
	userH := cfg.UserHandler
	availH := cfg.AvailabilityHandler
	prefsH := cfg.PreferencesHandler
	llmH := cfg.LLMContextHandler
	sigH := cfg.SignatureHandler
	internalH := cfg.InternalHandler
	notifCtxH := cfg.NotificationContextHandler

	// Protected API group — GUCBridge writes the tx-local RLS GUC on every
	// checkout (RLS-6). Order: ProtectedMiddlewares (auth + context) →
	// GUCBridge → RequireJSONContentType → handlers.
	protected := append(
		gincommon.ProtectedMiddlewares(cfg.GinConfig),
		GUCBridgeMiddleware(),
		RequireJSONContentType(),
	)
	v1 := r.Group("/api/v1", protected...)

	// User-facing routes refuse the llm-system service principal (it is never
	// a user, LLD rev 0.76); the internal group below holds it to
	// llmSystemAllowedRoutes; notification-system is refused the same way.
	u := v1.Group("/users", RejectLLMSystemPrincipal(), RejectNotificationSystemPrincipal())
	u.GET("/:id", userH.GetUser)
	// LLD §5.4 (2): Google custom-method colon syntax — /users:batch (not
	// /users/batch). Gin treats ANY unescaped `:` as a param prefix, so
	// "/users:batch" registered "/users" + param `batch` and also matched
	// POST /api/v1/usersXYZ; the escaped colon registers the literal path.
	v1.POST(`/users\:batch`, RejectLLMSystemPrincipal(), RejectNotificationSystemPrincipal(), userH.BatchGetUsers)
	u.PATCH("/:id", userH.PatchUser)
	u.GET("/:id/availability", availH.GetAvailability)
	u.PUT("/:id/availability", availH.PutAvailability)
	u.GET("/:id/llm-preferences", prefsH.GetLLMPrefs)
	u.PUT("/:id/llm-preferences", prefsH.PutLLMPrefs)
	u.GET("/:id/notification-preferences", prefsH.GetNotifPrefs)
	u.PUT("/:id/notification-preferences", prefsH.PutNotifPrefs)
	u.POST("/:id/signature", sigH.PresignSignature)
	u.PUT("/:id/signature", sigH.ConfirmSignature)
	u.DELETE("/:id/signature", sigH.DeleteSignature)

	// Internal routes — service-to-service only, gated to iam-system callers.
	// The identity headers are trusted because the shared Envoy Gateway
	// strips client-supplied values and sets them from validated JWT claims
	// (accepted infrastructure dependency, LLD §10.2). Defence in depth here:
	// the chart's HTTPRoute does not route /api/v1/internal at all
	// (ingress.blockedPathPrefixes), RequireInternalCaller gates the group
	// (iam-system everywhere; llm-system on llmSystemAllowedRoutes and
	// notification-system on notificationSystemAllowedRoutes only),
	// every handler re-checks the role, and NetworkPolicy limits in-cluster
	// ingress (networkPolicy.internalCallers, llmWorkersCaller).
	i := v1.Group("/internal", RequireInternalCaller())
	i.GET("/users/:id/llm-context", llmH.GetLLMContext)
	i.GET("/users/:id/signature", sigH.GetSignatureURL)
	i.POST("/users", internalH.ProvisionUser)
	// C-UP-2: Notification batch read. On notificationSystemAllowedRoutes
	// (Notification presents notification-system); iam-system is also
	// admitted. NOT on llmSystemAllowedRoutes — llm-system is refused.
	i.POST(`/users\:notification-context`, notifCtxH.GetNotificationContext)
	i.PATCH("/users/:id", internalH.PatchIdentity)
	i.DELETE("/users/:id", internalH.DeleteUser)
	i.PUT("/users/:id/availability", availH.PutAvailability)
	i.DELETE("/users/:id/availability/delegate", availH.InternalDeleteDelegatePointer)
}
