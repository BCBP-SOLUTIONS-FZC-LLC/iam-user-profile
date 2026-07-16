package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"

	_ "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/docs/swagger"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/consumer"
	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	eventbusadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	s3adapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/s3"
	valkeyAdapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/valkey"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/logger"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/migrate"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	appEnv := envOr("APP_ENV", "dev")
	if appEnv != "dev" {
		gin.SetMode(gin.ReleaseMode)
	}

	// Fail fast on missing required environment variables before any connections
	// are attempted, so operators get a clear startup error instead of a
	// confusing runtime failure deep in the first request.
	validateRequiredEnv(appEnv)

	// 1. Logger — Zap adapter implementing port.Logger
	log, err := logger.NewLogger(appEnv)
	if err != nil {
		panic("failed to init logger: " + err.Error())
	}

	// Register custom validators (username, phone, event_type) with Gin's engine.
	httpadapter.RegisterValidators()

	// Register business Prometheus counters before the /metrics route is served.
	metrics.Register()

	// 2. Tracing — only initialise when an explicit OTLP endpoint is configured.
	//    The library defaults to localhost:4317 when the env var is empty, which
	//    causes noisy export-timeout errors in dev where no collector is running.
	var shutdownTracing func()
	if otelEndpoint := os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT"); otelEndpoint != "" {
		shutdownTracing = gincommon.InitTracingFromEnv()
	} else {
		shutdownTracing = func() {}
	}

	cfg := gincommon.Config{
		Logger:       log,
		ServiceName:  envOr("APP_NAME", "iam-user-profile"),
		BuildVersion: envOr("BUILD_VERSION", "dev"),
	}

	// 3. Database
	dsn := pgadapter.DSNFromEnv()
	// Migrations must bypass PgBouncer (transaction pooling) because golang-migrate
	// uses pg_advisory_lock which is session-scoped and breaks in transaction pooling.
	// MIGRATION_DATABASE_URL points directly at Postgres; falls back to dsn when unset.
	migrationDSN := pgadapter.MigrationDSNFromEnv()
	maxConns, _ := strconv.Atoi(envOr("PG_MAX_CONNS", "10"))
	minConns, _ := strconv.Atoi(envOr("PG_MIN_CONNS", "0"))
	slowQueryThreshold := 200 * time.Millisecond
	if s := os.Getenv("PG_SLOW_QUERY_THRESHOLD"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			slowQueryThreshold = d
		}
	}

	pgBouncerMode := os.Getenv("PG_BOUNCER_MODE") == "true"
	pool, err := pgcommon.NewPool(context.Background(), pgcommon.Config{
		DSN:                dsn,
		MaxConns:           int32(maxConns),
		MinConns:           int32(minConns),
		PGBouncerMode:      pgBouncerMode,
		GUCProvider:        pgcommon.GUCSetFromContext,
		SlowQueryThreshold: slowQueryThreshold,
	})
	if err != nil {
		panic(fmt.Sprintf("connect to postgres: %v", err))
	}
	defer pool.Close()

	// sysPool (LLD §4.4) — a small BYPASSRLS pool used for the OOO expiry
	// sweep, the erasure reconciler queries, and the cross-tenant compliance
	// gauge exporters. In production SYSTEM_DATABASE_URL must point to a
	// separate role with BYPASSRLS (e.g. user_profile_migrator or a dedicated
	// reconciler role); in dev it falls back to DSNFromEnv() so a single-role
	// setup keeps working.
	sysDSN := pgadapter.SystemDSNFromEnv()
	sysPool, err := pgxpool.New(context.Background(), sysDSN)
	if err != nil {
		panic(fmt.Sprintf("connect sysPool: %v", err))
	}
	defer sysPool.Close()
	if sysDSN == dsn {
		log.Warn("SYSTEM_DATABASE_URL not set — sysPool reuses app DSN; cross-tenant queries will be RLS-filtered", nil)
	}

	// Create a cancellable root context for background goroutines (OOO sweep,
	// model fetcher, SQS consumer). Cancelled during graceful shutdown after the
	// HTTP server has drained, so goroutines exit cleanly rather than being
	// force-killed by Kubernetes at terminationGracePeriodSeconds.
	ctx, cancelBackgroundWork := context.WithCancel(context.Background())
	defer cancelBackgroundWork() // safety net — cancel() is also called explicitly in shutdown

	if err := pgadapter.RunMigrations(ctx, migrationDSN); err != nil {
		panic(fmt.Sprintf("domain migrations: %v", err))
	}
	if err := outbox.ApplySchema(ctx, &pgmigrate.Runner{DSN: migrationDSN}); err != nil {
		panic(fmt.Sprintf("outbox schema: %v", err))
	}

	// 4. Cache
	cache := valkeyAdapter.New(envOr("VALKEY_URL", "localhost:6379"))

	// 5. AWS
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion(envOr("AWS_REGION", "us-east-1")),
	)
	if err != nil {
		panic(fmt.Sprintf("load aws config: %v", err))
	}

	var s3Opts []func(*s3.Options)
	var sqsOpts []func(*sqs.Options)
	var glueOpts []func(*glue.Options)
	if ep := os.Getenv("AWS_ENDPOINT_URL"); ep != "" {
		s3Opts = append(s3Opts, func(o *s3.Options) { o.BaseEndpoint = &ep; o.UsePathStyle = true })
		sqsOpts = append(sqsOpts, func(o *sqs.Options) { o.BaseEndpoint = &ep })
		glueOpts = append(glueOpts, func(o *glue.Options) { o.BaseEndpoint = &ep })
	}
	s3Client := s3.NewFromConfig(awsCfg, s3Opts...)
	sqsClient := sqs.NewFromConfig(awsCfg, sqsOpts...)
	glueClient := glue.NewFromConfig(awsCfg, glueOpts...)

	// Build the event codec. When GLUE_REGISTRY_NAME is set, use the Glue Schema
	// Registry wire format (production). Fall back to a noop codec in dev/test
	// environments where no registry is configured.
	var rawCodec eventbusadapter.Codec = eventbusadapter.NoopCodec{}
	if registryName := os.Getenv("GLUE_REGISTRY_NAME"); registryName != "" {
		glueSchemas := []string{
			domain.EventUserProvisioned,
			domain.EventUserUpdated,
			domain.EventUserAvailabilityChanged,
			domain.EventUserDeleted,
		}
		gc, err := eventbusadapter.NewGlueCodec(ctx, glueClient, registryName, glueSchemas)
		if err != nil {
			panic(fmt.Sprintf("init glue codec: %v", err))
		}
		// Refresh schema version IDs every 5 minutes so schema updates in the
		// Glue registry take effect without a pod restart.
		gc.StartRefresher(ctx, 5*time.Minute)
		rawCodec = gc
	}
	// ValidatingCodec validates every event payload against its embedded JSON Schema
	// before encoding — malformed events are rejected at the outbox boundary, not
	// discovered by downstream consumers.
	codec, err := eventbusadapter.NewValidatingCodec(rawCodec)
	if err != nil {
		panic(fmt.Sprintf("init validating codec: %v", err))
	}
	outboxPublisher := eventbusadapter.New("iam-user-profile", codec)
	txRunner := pgadapter.NewTxRunner(pool, outboxPublisher)

	// 6. Events publisher + outbox runner
	// Use a noop publisher when SNS_TOPIC_ARN is unset (dev/test).
	// validateRequiredEnv allows it to be empty in dev mode, but NewSNSPublisher
	// returns an error on an empty TopicARN — so guard the call explicitly.
	var snsPublisher events.Publisher
	if topicARN := os.Getenv("SNS_TOPIC_ARN"); topicARN != "" {
		snsPublisher, err = events.NewSNSPublisher(events.SNSConfig{
			TopicARN:    topicARN,
			Region:      envOr("AWS_REGION", "us-east-1"),
			EndpointURL: os.Getenv("AWS_ENDPOINT_URL"),
		})
		if err != nil {
			panic(fmt.Sprintf("create SNS publisher: %v", err))
		}
	} else {
		snsPublisher = noopPublisher{}
	}

	outboxPollInterval := 500 * time.Millisecond
	if s := os.Getenv("OUTBOX_POLL_INTERVAL"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			outboxPollInterval = d
		}
	}
	outboxBatchSize := 50
	if n, err := strconv.Atoi(os.Getenv("OUTBOX_BATCH_SIZE")); err == nil && n > 0 {
		outboxBatchSize = n
	}
	outboxMaxAttempts := 5
	if n, err := strconv.Atoi(os.Getenv("OUTBOX_MAX_ATTEMPTS")); err == nil && n > 0 {
		outboxMaxAttempts = n
	}
	var outboxDrainTimeout time.Duration
	if s := os.Getenv("OUTBOX_DRAIN_TIMEOUT"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			outboxDrainTimeout = d
		}
	}
	outboxPublishConcurrency := 1
	if n, err := strconv.Atoi(os.Getenv("OUTBOX_PUBLISH_CONCURRENCY")); err == nil && n > 0 {
		outboxPublishConcurrency = n
	}
	var outboxPublishTimeout time.Duration
	if s := os.Getenv("OUTBOX_PUBLISH_TIMEOUT"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			outboxPublishTimeout = d
		}
	}
	var outboxStartupJitter time.Duration
	if s := os.Getenv("OUTBOX_STARTUP_JITTER"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			outboxStartupJitter = d
		}
	}
	outboxClaimLeaseDuration := 10 * time.Minute // LLD §12 default; must match runner's re-claim window
	if s := os.Getenv("OUTBOX_CLAIM_LEASE_DURATION"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			outboxClaimLeaseDuration = d
		}
	}

	outboxRunner, err := outbox.NewRunner(outbox.Config{
		Pool:               pool,
		Publisher:          snsPublisher,
		PollInterval:       outboxPollInterval,
		BatchSize:          outboxBatchSize,
		MaxAttempts:        outboxMaxAttempts,
		DrainTimeout:       outboxDrainTimeout,
		PublishConcurrency: outboxPublishConcurrency,
		PublishTimeout:     outboxPublishTimeout,
		StartupJitter:      outboxStartupJitter,
		ClaimLeaseDuration: outboxClaimLeaseDuration,
	})
	if err != nil {
		panic(fmt.Sprintf("create outbox runner: %v", err))
	}

	// 7. Repositories and services
	if n, err := strconv.Atoi(os.Getenv("CACHE_TTL_SECONDS")); err == nil && n > 0 {
		service.CacheBaseTTL = time.Duration(n) * time.Second
	}
	// LLD §4.4: attach sysPool to the two repositories that run cross-tenant
	// under BYPASSRLS (compliance reconciler + OOO expiry sweep).
	userRepo := pgadapter.NewUserRepository(pool).WithSysPool(sysPool)
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPool)
	prefsRepo := pgadapter.NewPreferencesRepository(pool)
	presignExpiry := 5 * time.Minute
	if s := os.Getenv("S3_PRESIGN_EXPIRY_SECONDS"); s != "" {
		if n, err := strconv.Atoi(s); err == nil && n > 0 {
			presignExpiry = time.Duration(n) * time.Second
		}
	}
	objectStore := s3adapter.New(s3Client, envOr("S3_BUCKET", "user-profile-signatures"), presignExpiry)

	// LLD §8.7 K2: wire the CRR replica bucket for GDPR erasure when configured.
	// The replica may live in a different region — build a second S3 client with
	// that region if S3_REPLICA_REGION is set, otherwise reuse the primary
	// client's region resolver (works when replica is in the same region under
	// a different bucket name, or when running against LocalStack).
	if replicaBucket := os.Getenv("S3_REPLICA_BUCKET"); replicaBucket != "" {
		replicaClient := s3Client
		if replicaRegion := os.Getenv("S3_REPLICA_REGION"); replicaRegion != "" {
			replicaCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(replicaRegion))
			if err != nil {
				panic(fmt.Sprintf("load aws config for replica region: %v", err))
			}
			replicaClient = s3.NewFromConfig(replicaCfg, s3Opts...)
		}
		objectStore.WithReplica(replicaClient, replicaBucket)
	}

	allowedModels := startModelFetcher(ctx, log)

	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, outboxPublisher, txRunner)
	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, allowedModels)
	llmCtxSvc := service.NewLLMContextService(userRepo, availRepo, prefsRepo, cache)
	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, objectStore, txRunner)

	// 8. Background workers — probe the queue before creating the consumer.
	// A missing queue (LocalStack not yet initialised, wrong URL) would cause the
	// consumer to spam error logs in a tight loop; degrade to idle with one warning.
	sqsQueueURL := os.Getenv("SQS_QUEUE_URL")
	if sqsQueueURL != "" {
		probeCtx, probeCancel := context.WithTimeout(ctx, 5*time.Second)
		_, probeErr := sqsClient.GetQueueAttributes(probeCtx, &sqs.GetQueueAttributesInput{
			QueueUrl: &sqsQueueURL,
		})
		probeCancel()
		if probeErr != nil {
			var qne *sqstypes.QueueDoesNotExist
			missingQ := errors.As(probeErr, &qne)
			if !missingQ {
				// LocalStack surfaces this as a generic smithy error with a legacy code.
				type coder interface{ ErrorCode() string }
				var c coder
				if errors.As(probeErr, &c) {
					ec := c.ErrorCode()
					missingQ = ec == "QueueDoesNotExist" || ec == "AWS.SimpleQueueService.NonExistentQueue"
				}
			}
			if missingQ {
				log.Warn("SQS queue does not exist — consumer idle; restart service to activate", map[string]interface{}{
					"queue_url": sqsQueueURL,
				})
				sqsQueueURL = ""
			}
		}
	}
	sqsConsumer, err := consumer.New(sqsClient, sqsQueueURL, log)
	if err != nil {
		panic(fmt.Sprintf("create SQS consumer: %v", err))
	}

	go func() {
		if err := outboxRunner.Start(ctx); err != nil {
			log.Error("outbox runner stopped", map[string]interface{}{"error": err.Error()})
		}
	}()
	processedEventsTTL := 7 * 24 * time.Hour
	if n, err := strconv.Atoi(os.Getenv("PROCESSED_EVENTS_TTL_DAYS")); err == nil && n > 0 {
		processedEventsTTL = time.Duration(n) * 24 * time.Hour
	}
	go runOOOSweep(ctx, availSvc, log)
	sweeper := pgadapter.NewMaintenanceSweeper(pool).WithSysPool(sysPool)
	go runMaintenanceSweep(ctx, sweeper, outboxRunner, processedEventsTTL, log)
	go runRLSViolationExporter(ctx, sweeper, log)
	go runProvisionalStaleExporter(ctx, sweeper, log)
	go runSignatureErasurePendingExporter(ctx, userRepo, log)
	// Only start the SQS consumer goroutine when a queue URL is configured.
	// An empty URL means MVP idle mode — no goroutine, no queue probe spam.
	if sqsQueueURL != "" {
		go func() {
			if err := sqsConsumer.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("SQS consumer stopped", map[string]interface{}{"error": err.Error()})
			}
		}()
	}

	// 9. Router — follow the middleware order from platform-gincommon README:
	//    TimeoutMiddleware → ObservabilityMiddlewares → public routes
	//    → ProtectedMiddlewares → GUCBridgeMiddleware → API routes
	r := gin.New()

	// Swagger UI and AsyncAPI are registered BEFORE any middleware so the timeout and
	// observability wrappers don't interfere with their streaming response writers.
	// API docs are served when not in production OR when explicitly opted in via
	// DOCS_ENABLED=true. When enabled in production, set DOCS_AUTH_TOKEN to require
	// a bearer token — otherwise the full API surface is exposed unauthenticated.
	if appEnv != "production" || os.Getenv("DOCS_ENABLED") == "true" {
		// Defense-in-depth security headers for the docs surface.
		// Swagger UI requires 'unsafe-inline' and 'unsafe-eval' for its bundled JS.
		docsSecHeaders := func(c *gin.Context) {
			c.Header("X-Frame-Options", "DENY")
			c.Header("X-Content-Type-Options", "nosniff")
			c.Header("Content-Security-Policy",
				"default-src 'self'; script-src 'self' 'unsafe-inline' 'unsafe-eval'; "+
					"style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; connect-src 'self'")
			c.Next()
		}

		var docsAuthMiddleware gin.HandlerFunc
		if appEnv == "production" {
			// In production, gate docs behind a static bearer token.
			// Set DOCS_AUTH_TOKEN to a secret value; leave it empty to skip the guard
			// (logged as a warning — ensure the deployment is not internet-reachable).
			if docsToken := os.Getenv("DOCS_AUTH_TOKEN"); docsToken != "" {
				docsAuthMiddleware = func(c *gin.Context) {
					if c.GetHeader("Authorization") != "Bearer "+docsToken {
						c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
							"code":    "unauthorized",
							"message": "docs require Authorization: Bearer <DOCS_AUTH_TOKEN>",
						})
					}
				}
			} else {
				log.Warn("DOCS_ENABLED in production without DOCS_AUTH_TOKEN — API surface is unauthenticated", nil)
				docsAuthMiddleware = func(c *gin.Context) { c.Next() }
			}
		} else {
			docsAuthMiddleware = func(c *gin.Context) { c.Next() }
		}

		stdSwagger := ginSwagger.WrapHandler(swaggerFiles.Handler)
		r.GET("/swagger/*any", docsSecHeaders, docsAuthMiddleware, func(c *gin.Context) {
			switch {
			case strings.HasSuffix(c.Request.URL.Path, "/index.css"):
				httpadapter.SwaggerThemeHandler(c)
			case strings.HasSuffix(c.Request.URL.Path, "/swagger-initializer.js"):
				httpadapter.SwaggerInitializerHandler(c)
			default:
				stdSwagger(c)
			}
		})
		r.GET("/asyncapi", docsSecHeaders, docsAuthMiddleware, httpadapter.AsyncAPIHandler)
	}

	// Enforce a 1 MB body size limit on all routes to prevent memory exhaustion
	// via oversized credentials maps, template arrays, or context-document lists.
	r.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20) // 1 MB
		c.Next()
	})

	// Optional: 30 s hard deadline on every request (wrap the full chain).
	r.Use(gincommon.TimeoutMiddleware(30 * time.Second))

	// Observability on ALL routes: panic recovery, request-ID, OTel tracing,
	// correlation headers, Prometheus metrics, structured logging.
	r.Use(gincommon.ObservabilityMiddlewares(cfg)...)

	// Public routes — registered BEFORE ProtectedMiddlewares.
	// HealthHandler never requires auth (load-balancers + k8s probes send no headers).
	r.GET("/healthz", gincommon.HealthHandler())
	r.GET("/readyz", func(c *gin.Context) {
		hs := pool.Health(c.Request.Context())
		if !hs.Healthy {
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not ready", "database": "down"})
			return
		}
		if err := cache.Health(c.Request.Context()); err != nil {
			// Return 503 so the pod is removed from the Service endpoint set —
			// keeping it in rotation silently amplifies DB load on every cache miss.
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not ready", "cache": "down"})
			return
		}
		// Gate readiness on the outbox runner completing its first successful poll
		// cycle — signals the DB connection and outbox schema are healthy.
		select {
		case <-outboxRunner.Ready():
		default:
			c.JSON(http.StatusServiceUnavailable, gin.H{"status": "not ready", "outbox": "initialising"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})
	// Prometheus scrape endpoint (restrict via NetworkPolicy in production).
	r.GET("/metrics", gin.WrapH(promhttp.Handler()))

	// Protected API routes — RequireAuth + ContextMiddleware + GUC bridge.
	userH := httpadapter.NewUserHandler(userSvc, availSvc, log)
	availH := httpadapter.NewAvailabilityHandler(availSvc, log)
	prefsH := httpadapter.NewPreferencesHandler(prefsSvc, userSvc, log)
	llmH := httpadapter.NewLLMContextHandler(llmCtxSvc, log)
	sigH := httpadapter.NewSignatureHandler(userSvc, objectStore, cache, log)
	internalH := httpadapter.NewInternalHandler(provSvc, cache, log)

	// Rate-limiter sweep evicts idle per-user entries on a 1 h timer alongside
	// the existing size-threshold sweep, preventing unbounded memory growth.
	// (Presign rate limiting is now enforced via a shared Valkey counter — no sweep needed.)
	userH.StartRateLimiterSweep(ctx)

	protected := append(
		gincommon.ProtectedMiddlewares(cfg),
		httpadapter.GUCBridgeMiddleware(),
		httpadapter.RequireJSONContentType(),
	)

	v1 := r.Group("/api/v1", protected...)
	{
		u := v1.Group("/users")
		u.GET("/:id", userH.GetUser)
		// LLD §5.4 (2): Google custom-method colon syntax — /users:batch (not /users/batch).
		// A mid-segment colon is a literal in httprouter/gin (only a leading `:` is a param
		// prefix), so this registers the exact "POST /api/v1/users:batch" path.
		v1.POST("/users:batch", userH.BatchGetUsers)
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
	}
	{
		// Internal routes — additionally gated to iam-system role callers.
		// Network layer (Kubernetes NetworkPolicy) is the primary enforcement;
		// RequireSystemRole is defense-in-depth.
		i := v1.Group("/internal", httpadapter.RequireSystemRole())
		i.GET("/users/:id/llm-context", llmH.GetLLMContext)
		i.GET("/users/:id/signature", sigH.GetSignatureURL)
		i.POST("/users", internalH.ProvisionUser)
		i.PATCH("/users/:id", internalH.PatchIdentity)
		i.DELETE("/users/:id", internalH.DeleteUser)
		i.PUT("/users/:id/availability", availH.PutAvailability)
	}

	// 10. Graceful shutdown — README pattern:
	//     wait for signal → Shutdown HTTP server → stop outbox → flush tracing + logs.
	srv := &http.Server{
		Addr:        ":" + envOr("APP_PORT", "8080"),
		Handler:     r,
		ReadTimeout: 15 * time.Second,
		// WriteTimeout must exceed the application-level timeout (30 s) so the
		// middleware can write the timeout error body before the TCP connection is
		// killed. 35 s = 30 s app timeout + 5 s buffer.
		WriteTimeout: 35 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	log.Info("service starting", map[string]interface{}{
		"service": "iam-user-profile",
		"version": envOr("BUILD_VERSION", "dev"),
		"env":     appEnv,
		"addr":    srv.Addr,
	})
	go func() {
		log.Info("server listening", map[string]interface{}{"addr": srv.Addr})
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", map[string]interface{}{"error": err.Error()})
		}
	}()

	<-quit
	log.Info("shutdown signal received — draining", nil)

	// Shutdown order matters. The outbox Runner respects the ctx passed to
	// Start(), so cancelling the background ctx BEFORE calling Stop() makes
	// the runner exit its poll loop immediately and turns Stop's DrainTimeout
	// into a no-op — any events committed during HTTP drain are lost on pod
	// rollover. Correct order:
	//   1. HTTP Shutdown  — stop accepting new requests, drain in-flight
	//   2. outbox.Stop    — its own DrainTimeout publishes committed events
	//   3. cancelBg       — OOO sweep, model fetcher, exporters stop
	//   4. SQS Stop       — wait for in-flight handlers
	//   5. Close caches / flush tracing

	// 1. Stop accepting new requests; drain in-flight ones (30 s max).
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("HTTP server shutdown error", map[string]interface{}{"error": err.Error()})
	}

	// 2. Drain outbox BEFORE cancelling the background ctx — Stop() honours
	//    the runner's DrainTimeout only while its Start() ctx is still live.
	if err := outboxRunner.Stop(); err != nil {
		log.Error("outbox runner drain error", map[string]interface{}{"error": err.Error()})
	}

	// 3. Cancel background goroutines (OOO sweep, model fetcher, exporters).
	cancelBackgroundWork()

	// 4. Drain SQS consumer — waits for any in-flight handlers to finish.
	if err := sqsConsumer.Stop(); err != nil {
		log.Error("SQS consumer stop error", map[string]interface{}{"error": err.Error()})
	}

	// 5. Close Valkey client — drains the connection pool after all cache reads
	//    from in-flight requests have completed (HTTP server already shut down).
	if err := cache.Close(); err != nil {
		log.Error("valkey client close error", map[string]interface{}{"error": err.Error()})
	}

	// Flush OTel spans and buffered Zap logs — called AFTER the server has stopped
	// accepting requests so all span data from in-flight requests is already queued.
	shutdownTracing()
	if err := gincommon.Shutdown(log); err != nil {
		log.Error("logger/tracer flush error at shutdown", map[string]interface{}{"error": err.Error()})
	}
}

// ── helpers ──────────────────────────────────────────────────────────────────

// noopPublisher silently discards published events. Used when SNS_TOPIC_ARN is
// unset (dev/test environments where no broker is running).
type noopPublisher struct{}

func (noopPublisher) Publish(_ context.Context, _ events.Envelope[json.RawMessage]) error {
	return nil
}
func (noopPublisher) PublishBatch(_ context.Context, _ []events.Envelope[json.RawMessage]) error {
	return nil
}

// ragHTTPClient is a properly bounded HTTP client for the RAG service model-list
// endpoint. http.DefaultClient has no IdleConnTimeout, allowing stalled TCP
// connections from a partitioned RAG service to leak goroutines across requests.
var ragHTTPClient = &http.Client{
	Timeout: 10 * time.Second,
	Transport: &http.Transport{
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConnsPerHost:   2,
		ResponseHeaderTimeout: 5 * time.Second,
	},
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func startModelFetcher(ctx context.Context, log consumer.Logger) func() []string {
	ragURL := envOr("RAG_SERVICE_URL", "http://localhost:8081")

	pollInterval := 5 * time.Minute
	if s := os.Getenv("RAG_MODELS_CACHE_TTL"); s != "" {
		if d, err := time.ParseDuration(s); err == nil && d > 0 {
			pollInterval = d
		}
	}

	var mu sync.RWMutex
	// Default allow-list used when the RAG service is unreachable at startup.
	// Override via FALLBACK_LLM_MODELS (comma-separated) to avoid stale compiled-in values.
	models := []string{"claude-sonnet-4-6", "claude-opus-4-7"}
	if override := os.Getenv("FALLBACK_LLM_MODELS"); override != "" {
		var custom []string
		for _, m := range strings.Split(override, ",") {
			if s := strings.TrimSpace(m); s != "" {
				custom = append(custom, s)
			}
		}
		if len(custom) > 0 {
			models = custom
		}
	}

	go func() {
		// Fetch immediately so the allow-list reflects the RAG service's current
		// state from the first request, not after the first poll interval elapses.
		if fetched, err := fetchModels(ctx, ragURL); err == nil && len(fetched) > 0 {
			mu.Lock()
			models = fetched
			mu.Unlock()
		} else if err != nil {
			// Log so operators know the allow-list is using the compiled-in default.
			// The service still starts; LLM preference validation will be conservative.
			log.Warn("RAG model fetch failed at startup — using built-in default list",
				map[string]any{"url": ragURL, "error": err.Error()})
		}
		ticker := time.NewTicker(pollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if fetched, err := fetchModels(ctx, ragURL); err == nil && len(fetched) > 0 {
					mu.Lock()
					models = fetched
					mu.Unlock()
				} else if err != nil {
					log.Warn("periodic RAG model fetch failed — allow-list unchanged",
						map[string]any{"url": ragURL, "error": err.Error()})
				}
			}
		}
	}()
	return func() []string {
		mu.RLock()
		defer mu.RUnlock()
		return models
	}
}

func fetchModels(ctx context.Context, ragURL string) ([]string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ragURL+"/api/internal/models", nil)
	if err != nil {
		return nil, err
	}
	resp, err := ragHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("RAG models endpoint returned %d", resp.StatusCode)
	}
	var result struct {
		Models []string `json:"models"`
	}
	return result.Models, json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&result)
}

// validateRequiredEnv panics with a descriptive message if any environment
// variable that is required for correct operation is absent.
// In dev mode the check is relaxed so local setups without SNS/S3 still start.
func validateRequiredEnv(appEnv string) {
	type req struct {
		key    string
		devOK  bool   // true = allowed to be empty in dev/test
		reason string // shown in the panic message
	}

	reqs := []req{
		{"VALKEY_URL", false, "Valkey address is required for caching"},
		{"S3_BUCKET", false, "S3 bucket name is required for signature storage"},
		{"SNS_TOPIC_ARN", true, "SNS topic ARN is required; events will queue but never publish without it"},
		{"GLUE_REGISTRY_NAME", true, "Glue registry name required for schema-encoded events; noop codec used without it"},
		{"GLUE_REGISTRY_ARN", true, "Glue registry ARN required for IAM policy scoping"},
		{"RAG_SERVICE_URL", true, "RAG service URL required for LLM model allow-list; service starts on built-in defaults without it"},
	}

	var missing []string
	for _, r := range reqs {
		if os.Getenv(r.key) != "" {
			continue
		}
		if r.devOK && (appEnv == "dev" || appEnv == "development" || appEnv == "local" || appEnv == "test") {
			continue
		}
		missing = append(missing, r.key+": "+r.reason)
	}

	// DATABASE_URL is optional when PG_HOST + PG_USER + PG_PASSWORD are all set —
	// DSNFromEnv() builds the URL from individual PG_* vars in that case.
	if os.Getenv("DATABASE_URL") == "" &&
		(os.Getenv("PG_HOST") == "" || os.Getenv("PG_USER") == "" || os.Getenv("PG_PASSWORD") == "") {
		missing = append(missing, "DATABASE_URL (or PG_HOST + PG_USER + PG_PASSWORD): PostgreSQL connection is required for the application pool")
	}

	// MIGRATION_DATABASE_URL is optional — falls back to DSNFromEnv() when unset,
	// which is safe for direct-Postgres setups (no PgBouncer). Required when
	// PG_BOUNCER_MODE=true because advisory locks are session-scoped.
	if os.Getenv("MIGRATION_DATABASE_URL") == "" && os.Getenv("PG_BOUNCER_MODE") == "true" &&
		os.Getenv("DATABASE_URL") == "" {
		missing = append(missing, "MIGRATION_DATABASE_URL: required when PG_BOUNCER_MODE=true — migrations must bypass PgBouncer (use the direct Postgres port 5432)")
	}

	// Enforce TLS on the Valkey connection in production/staging. A plaintext
	// connection exposes session tokens and idempotency keys on the network.
	isProd := appEnv == "production" || appEnv == "staging"
	if isProd {
		if valkeyURL := os.Getenv("VALKEY_URL"); valkeyURL != "" && !strings.HasPrefix(valkeyURL, "rediss://") {
			missing = append(missing, "VALKEY_URL: must use rediss:// scheme in production/staging for TLS — got a plaintext URL")
		}
	}

	if len(missing) > 0 {
		msg := "startup aborted — required environment variables are not set or are misconfigured:\n"
		for _, m := range missing {
			msg += "  • " + m + "\n"
		}
		panic(msg)
	}

	// GlueCodec writes a binary 18-byte header to outbox_events.payload.
	// PgBouncer simple-protocol mode requires the payload to be valid JSONB text.
	// These two settings are mutually exclusive — enabling both silently corrupts
	// the outbox. Glue encoding belongs at the outbox runner level (before SNS publish).
	if os.Getenv("GLUE_REGISTRY_NAME") != "" && os.Getenv("PG_BOUNCER_MODE") == "true" {
		panic("startup aborted — GLUE_REGISTRY_NAME and PG_BOUNCER_MODE=true are mutually exclusive: " +
			"GlueCodec writes a binary 18-byte Glue header that is not valid JSONB, " +
			"corrupting outbox_events.payload under PgBouncer simple-protocol mode. " +
			"Leave GLUE_REGISTRY_NAME empty (NoopCodec) when PG_BOUNCER_MODE=true.")
	}
}

func runMaintenanceSweep(ctx context.Context, sweeper *pgadapter.MaintenanceSweeper, runner *outbox.Runner, processedEventsTTL time.Duration, log consumer.Logger) {
	const (
		interval         = 24 * time.Hour
		rlsLogTTL        = 30 * 24 * time.Hour
		outboxPruneLimit = 1000 // rows per call; keeps lock hold time bounded
	)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			peDel, rlsDel, err := sweeper.CleanOldRows(ctx, processedEventsTTL, rlsLogTTL)
			if err != nil {
				log.Error("maintenance sweep error", map[string]any{"error": err.Error()})
			} else {
				log.Info("maintenance sweep completed", map[string]any{
					"processed_events_deleted": peDel,
					"rls_log_deleted":          rlsDel,
				})
			}
			pruned, err := runner.PrunePublished(ctx, processedEventsTTL, outboxPruneLimit)
			if err != nil {
				log.Error("outbox prune error", map[string]any{"error": err.Error()})
			} else {
				log.Info("outbox prune completed", map[string]any{"rows_deleted": pruned})
			}
		}
	}
}

// runRLSViolationExporter scrapes rls_violation_log every 5 minutes and
// increments iam_rls_violations_total by the delta observed in the window.
// The counter is monotone (never decreases), so alerts use rate()/increase()
// over the same window and get a stable signal even across pod restarts —
// the audit table is the source of truth, not the counter's in-memory value.
func runRLSViolationExporter(ctx context.Context, sweeper *pgadapter.MaintenanceSweeper, log consumer.Logger) {
	const window = 5 * time.Minute
	ticker := time.NewTicker(window)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			counts, err := sweeper.RLSViolationCounts(ctx, window)
			if err != nil {
				log.Warn("rls violation exporter query failed", map[string]any{"error": err.Error()})
				continue
			}
			for vType, n := range counts {
				if n > 0 && metrics.RLSViolations != nil {
					metrics.RLSViolations.WithLabelValues(vType).Add(float64(n))
				}
			}
		}
	}
}

// runProvisionalStaleExporter polls the provisional-users stale count and
// updates the iam_provisional_users_stale gauge every 5 minutes. LLD §11.2 J3
// requires this metric so the operator alert
// `IAMUserProfileProvisionalUsersStale` can fire on lingering provisional rows
// that never received an identity backfill (a symptom of a broken Event
// Consumer or Keycloak webhook loop). Threshold: 15 minutes old, matching the
// PrometheusRule window.
func runProvisionalStaleExporter(ctx context.Context, sweeper *pgadapter.MaintenanceSweeper, log consumer.Logger) {
	const (
		interval  = 5 * time.Minute
		threshold = 15 * time.Minute
	)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	// Emit once immediately so the gauge is populated before the first tick.
	if n, err := sweeper.CountProvisionalStale(ctx, threshold); err == nil {
		if metrics.ProvisionalUsersStale != nil {
			metrics.ProvisionalUsersStale.Set(float64(n))
		}
	} else {
		log.Warn("provisional stale exporter initial query failed", map[string]any{"error": err.Error()})
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := sweeper.CountProvisionalStale(ctx, threshold)
			if err != nil {
				log.Warn("provisional stale exporter query failed", map[string]any{"error": err.Error()})
				continue
			}
			if metrics.ProvisionalUsersStale != nil {
				metrics.ProvisionalUsersStale.Set(float64(n))
			}
		}
	}
}

// runSignatureErasurePendingExporter mirrors the reconciler-side gauges from
// the long-running server pods. LLD §11.2 K2 requires the pending and
// pending-stale gauges to be scrapable by Prometheus on the same 5-minute
// cadence; the CronJob-only path is unreliable because the pod exits between
// scrapes, leaving both gauges as "no data" and breaking the compliance
// alert. This exporter reads both counts from the users table so operator
// dashboards see a stable series regardless of reconciler cadence.
//
// stale threshold defaults to 15 min — anything pending longer than one
// reconciler cycle should be considered stuck and paged on.
func runSignatureErasurePendingExporter(ctx context.Context, users *pgadapter.UserRepository, log consumer.Logger) {
	const (
		interval       = 5 * time.Minute
		staleThreshold = 15 * time.Minute
	)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	emit := func() {
		if n, err := users.CountSignatureErasurePending(ctx); err == nil {
			if metrics.SignatureErasurePending != nil {
				metrics.SignatureErasurePending.Set(float64(n))
			}
		} else {
			log.Warn("signature erasure pending exporter query failed", map[string]any{"error": err.Error()})
		}
		if n, err := users.CountSignatureErasurePendingStale(ctx, staleThreshold); err == nil {
			if metrics.SignatureErasurePendingStale != nil {
				metrics.SignatureErasurePendingStale.Set(float64(n))
			}
		} else {
			log.Warn("signature erasure pending-stale exporter query failed", map[string]any{"error": err.Error()})
		}
	}
	emit() // one immediate call so the gauge is populated before the first tick
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			emit()
		}
	}
}

func runOOOSweep(ctx context.Context, availSvc *service.AvailabilityService, log consumer.Logger) {
	interval, _ := strconv.Atoi(envOr("OOO_SWEEP_INTERVAL_SECONDS", "60"))
	if interval <= 0 {
		interval = 60 // guard: time.NewTicker panics on non-positive duration
	}
	base := time.Duration(interval) * time.Second
	const maxBackoff = 10 * time.Minute

	backoff := base
	ticker := time.NewTicker(base)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := availSvc.SweepExpiredOOO(ctx)
			if err != nil {
				log.Error("OOO sweep error", map[string]any{"error": err.Error(), "next_retry": backoff.String()})
				if backoff < maxBackoff {
					backoff = min(backoff*2, maxBackoff)
					ticker.Reset(backoff)
				}
			} else {
				if backoff != base {
					backoff = base
					ticker.Reset(backoff)
				}
				log.Info("OOO sweep completed", map[string]any{"reset_count": n})
			}
		}
	}
}
