package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/gin-gonic/gin"

	_ "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/docs/swagger"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/consumer"
	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	eventbusadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	s3adapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/s3"
	valkeyAdapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/valkey"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"

	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/logger"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgmetrics"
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

	serviceName := envOr("APP_NAME", "iam-user-profile")
	buildVersion := envOr("BUILD_VERSION", "dev")
	cfg := gincommon.Config{
		Logger:       log,
		ServiceName:  serviceName,
		BuildVersion: buildVersion,
		// Observability identity (Enterprise Platform Observability Standard):
		// every collector carries {domain, service, environment}. Domain is
		// fixed for every IAM service; Environment must be one of
		// local/dev/test/staging/prod, or ObservabilityMiddlewares panics.
		Domain:      metrics.ObservabilityDomain,
		Environment: appEnv,
	}

	// 2. Tracing — always install gincommon's TracerProvider so in-process
	// spans get valid trace IDs even when OTEL_EXPORTER_OTLP_ENDPOINT is unset
	// (dev; OTEL_EXPORTER_OTLP_ENDPOINT=none disables export entirely), with
	// the SAME identity as metrics (service, version, domain, environment).
	// ObservabilityMiddlewares' EnsureInitTelemetry is then a no-op.
	shutdownTracing, err := gincommon.InitTracingWithConfig(gincommon.TracingConfig{
		ServiceName:  cfg.ServiceName,
		BuildVersion: cfg.BuildVersion,
		Domain:       cfg.Domain,
		Environment:  cfg.Environment,
		Logger:       log,
	})
	if err != nil {
		panic("init tracing: " + err.Error())
	}
	// Warn when tracing export is disabled in production/staging so operators
	// notice missing spans without waiting for an on-call incident.
	if (appEnv == "prod" || appEnv == "staging") && os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT") == "" {
		log.Warn("OTEL_EXPORTER_OTLP_ENDPOINT is unset — OTel spans will be dropped in "+appEnv, nil)
	}
	// ObservabilityMiddlewares is gincommon's public metrics-init API. Call
	// it here (before any collector registration) so business / events /
	// pgcommon metrics land on gincommon.MetricsRegisterer with matching
	// {domain, service, environment} const labels. NewRouter applies the same
	// middleware slice to the Gin engine; metrics.Init is sync.Once.
	_ = gincommon.ObservabilityMiddlewares(cfg)

	// Business metrics BEFORE events.InitMetrics: the registry-shared
	// collectors (platform_duplicate_messages_total) are created here and
	// platform-events adopts them instead of registering its own.
	metrics.Register()

	// platform-events outbox/publish/consume metrics and platform-pgcommon
	// query/pool metrics share gincommon's registerer so a single /metrics
	// scrape serves HTTP + business + outbox + pg collectors together. Both
	// libraries take the identity gincommon resolved, so all three report the
	// same {domain, service, environment}. pgmetrics must be initialised before
	// any pgcommon.NewPool call: NewPool registers the pool gauges only when
	// the metrics are already initialised.
	metricsReg := gincommon.MetricsRegisterer()
	identity := gincommon.MetricsConstLabels()
	eventWarnings, err := events.InitMetrics(events.MetricsIdentityFromLabels(identity), metricsReg)
	if err != nil {
		panic(fmt.Sprintf("init platform-events metrics: %v", err))
	}
	for _, w := range eventWarnings {
		log.Warn("platform-events metric not registered", map[string]interface{}{"metric": w.Metric, "error": w.Error()})
	}
	pgWarningsReg, err := pgmetrics.InitWithIdentity(pgmetrics.IdentityFromLabels(identity), metricsReg)
	if err != nil {
		panic(fmt.Sprintf("init platform-pgcommon metrics: %v", err))
	}
	for _, w := range pgWarningsReg {
		log.Warn("platform-pgcommon metric not registered", map[string]interface{}{"metric": w.Metric, "error": w.Error()})
	}

	// 3. Database — pgcommon.ConfigFromEnv reads DATABASE_URL/PG_* directly so
	// pool sizing, PgBouncer mode, and DSN assembly have exactly one
	// implementation instead of a second one hand-rolled here.
	pgCfg, pgWarnings := pgcommon.ConfigFromEnv()
	for _, w := range pgWarnings {
		log.Warn("postgres config warning", map[string]interface{}{"key": w.Key, "reason": w.Reason})
	}
	// PG_STATEMENT_TIMEOUT / PG_LOCK_TIMEOUT are already on pgCfg
	// (StatementTimeout / LockTimeout): pgcommon applies them per transaction
	// with SET LOCAL, so they also hold behind PgBouncer.
	dsn := pgadapter.DSNFromEnv()
	// Migrations must bypass PgBouncer (transaction pooling) because golang-migrate
	// uses pg_advisory_lock which is session-scoped and breaks in transaction pooling.
	// MIGRATION_DATABASE_URL points directly at Postgres; falls back to dsn when unset.
	migrationDSN := pgadapter.MigrationDSNFromEnv()

	pgCfg.DSN = dsn
	pgCfg.GUCProvider = pgcommon.GUCSetFromContext
	// pgcommon v1.2.0 retyped Config.Logger against a public domain.Logger
	// (previously typed against an internal, externally-unimplementable
	// interface) — slow-query warnings now route through the same
	// Zap-backed sink as everything else, at the SlowQueryThreshold already
	// resolved by ConfigFromEnv above.
	pgCfg.Logger = pgadapter.NewLoggerAdapter(log)
	// db.query spans export through the TracerProvider
	// gincommon.InitTracingWithConfig installed above — same OTLP pipeline as
	// HTTP spans from ObservabilityMiddlewares. Shared across app + sys
	// pools so both use one instrumentation scope.
	queryTracer := gincommon.NewSpanTracer(serviceName)
	pgCfg.Tracer = queryTracer
	pool, err := pgcommon.NewPool(context.Background(), pgCfg)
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
	// *pgcommon.Pool (not a raw pgxpool.Pool), deliberately with no
	// GUCProvider — a BYPASSRLS role must see across every tenant — but
	// still wired with the same Logger as the app pool above, so slow
	// cross-tenant queries are traced through the same structured logger
	// instead of nowhere, and this pool gets a real Health() for /readyz.
	// Tracer is wired separately so db.query spans export through gincommon.
	sysCfg := pgadapter.SystemPoolConfig(sysDSN, log)
	sysCfg.Tracer = queryTracer
	sysPool, err := pgcommon.NewPool(context.Background(), sysCfg)
	if err != nil {
		panic(fmt.Sprintf("connect sysPool: %v", err))
	}
	defer sysPool.Close()
	if sysDSN == dsn {
		log.Warn("SYSTEM_DATABASE_URL not set — sysPool reuses app DSN; cross-tenant queries will be RLS-filtered", nil)
	}
	roleCtx, cancelRoleCheck := context.WithTimeout(context.Background(), 10*time.Second)
	checkPoolRoles(roleCtx, pool, sysPool, sysDSN != dsn, appEnv, log)
	cancelRoleCheck()

	// Create a cancellable root context for background goroutines (OOO sweep,
	// model fetcher, SQS consumer). Cancelled during graceful shutdown after the
	// HTTP server has drained, so goroutines exit cleanly rather than being
	// force-killed by Kubernetes at terminationGracePeriodSeconds.
	ctx, cancelBackgroundWork := context.WithCancel(context.Background())
	defer cancelBackgroundWork() // safety net — cancel() is also called explicitly in shutdown

	// The outbox tables are platform-events'; after a rollback to an image
	// with an older platform-events their recorded version is newer than the
	// library's — keep running (its migrations are additive) instead of
	// crash-looping the rollback, as RunMigrations does for the domain schema.
	if err := outbox.ApplySchema(ctx, &pgmigrate.Runner{DSN: migrationDSN}); errors.Is(err, pgmigrate.ErrVersionNotInSource) {
		log.Warn("outbox schema is newer than this image's platform-events — continuing (rollback)", map[string]interface{}{"error": err.Error()})
	} else if err != nil {
		panic(fmt.Sprintf("outbox schema: %v", err))
	}
	if err := pgadapter.RunMigrations(ctx, migrationDSN, log); err != nil {
		panic(fmt.Sprintf("domain migrations: %v", err))
	}

	// 4. Cache — wire the metrics observer after Register() so the counters exist.
	// cacheObs implements port.CacheObserver here (not in the metrics package) to
	// keep the observability component free of core/port imports per go-arch-lint.
	cache := valkeyAdapter.New(envOr("VALKEY_URL", "localhost:6379")).
		WithObserver(cacheObs{})

	// 5. AWS
	awsCfg, err := awsconfig.LoadDefaultConfig(ctx,
		awsconfig.WithRegion(envOr("AWS_REGION", "ap-south-1")),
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

	// Enqueue-time codec: platform-events NoopCodec + local ValidatingCodec
	// (JSON Schema fail-closed). Glue wire encoding is applied later on the
	// SNS publish path via events.WithCodec — outbox stores plain JSON.
	enqueueCodec, err := eventbusadapter.NewValidatingCodec(events.NoopCodec{})
	if err != nil {
		panic(fmt.Sprintf("init validating codec: %v", err))
	}
	outboxPublisher := eventbusadapter.New("iam-user-profile", enqueueCodec).WithLogger(log)
	txRunner := pgadapter.NewTxRunner(pool, outboxPublisher)

	schemaNames := make([]string, 0, len(eventschemaByType()))
	for name := range eventschemaByType() {
		schemaNames = append(schemaNames, name)
	}
	// Bounded: the startup schema lookup runs before the pod is ready, inside
	// the startup probe's budget. A degraded Glue API fails this pod's start
	// in 20 s with a clear panic instead of hanging until the probe kills it.
	glueCtx, cancelGlue := context.WithTimeout(ctx, 20*time.Second)
	snsCodec, err := buildGlueCodec(glueCtx, glueClient, os.Getenv("GLUE_REGISTRY_NAME"), schemaNames)
	cancelGlue()
	if err != nil {
		panic(fmt.Sprintf("init glue codec: %v", err))
	}
	snsPublisher, err := buildSNSPublisher(snsCodec, log)
	if err != nil {
		panic(fmt.Sprintf("build sns publisher: %v", err))
	}

	outboxEnv := eventcfg.LoadOutbox()
	eventcfg.LogWarningsTo(log, outboxEnv.Warnings)
	outboxRunner, err := outbox.NewRunner(eventcfg.RunnerConfigFromEnv(outboxEnv, pool, snsPublisher, log))
	if err != nil {
		panic(fmt.Sprintf("create outbox runner: %v", err))
	}

	// 7. Repositories and services
	if s := os.Getenv("CACHE_TTL_SECONDS"); s != "" && validateCacheTTL(log) {
		n, _ := strconv.Atoi(s) // validateCacheTTL already confirmed it's a valid integer in [60,3600]
		service.CacheBaseTTL = time.Duration(n) * time.Second
	}
	// LLD §4.4: attach sysPool to the two repositories that run cross-tenant
	// under BYPASSRLS (compliance reconciler + OOO expiry sweep).
	userRepo := pgadapter.NewUserRepository(pool).WithSysPool(sysPool)
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPool)
	prefsRepo := pgadapter.NewPreferencesRepository(pool)
	presignExpiry := 5 * time.Minute
	if s := os.Getenv("S3_PRESIGN_EXPIRY_SECONDS"); s != "" {
		// Bounded: a presigned URL is a bearer credential for the signature
		// image (GET) or an upload slot (PUT); an hours-long one outlives
		// any reason to hold it.
		n, err := strconv.Atoi(s)
		if err != nil || n < 30 || n > 900 {
			panic(fmt.Sprintf("S3_PRESIGN_EXPIRY_SECONDS must be an integer between 30 and 900, got %q", s))
		}
		presignExpiry = time.Duration(n) * time.Second
	}
	objectStore := s3adapter.New(s3Client, envOr("S3_BUCKET", "user-profile-signatures"), presignExpiry)

	// No CRR replica wiring here: the server only presigns uploads/reads and
	// hashes uploaded objects. Version-aware erasure in the primary and
	// replica buckets is cmd/reconciler's job, under its own least-privilege
	// IAM role (deploy/iam/reconciler-policy.json).

	allowedModels := startModelFetcher(ctx, log)

	// WithLogger routes every core-service degraded-path warning (cache
	// failures, missing tx-bound publishers, etc.) through the same
	// Zap-backed sink the HTTP and consumer layers use — see logCtx.
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner).WithLogger(log)
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, outboxPublisher, txRunner).WithLogger(log)
	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, allowedModels).WithLogger(log).WithUserLock(userRepo)
	llmCtxSvc := service.NewLLMContextService(userRepo, availRepo, prefsRepo, cache).WithLogger(log)
	notifCtxSvc := service.NewNotificationContextService(userRepo, prefsRepo)
	// WithTenantScrubbing wires GAP-02's TenantOffboarded → ScrubTenant path:
	// userRepo also implements port.TenantUserLister (ListActiveUserIDs),
	// letting ScrubTenant enumerate a tenant's users without a second
	// repository.
	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, objectStore, txRunner).
		WithLogger(log).
		WithTenantScrubbing(userRepo)

	// 8. Background workers — probe the queue before creating the consumer.
	// A missing queue (floci not yet initialised, wrong URL) would cause the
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
				// floci surfaces this as a generic smithy error with a legacy code.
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
	// Consumer dedup ledgers (IDEMP-2 / PE-1): platform-events' inbox, one
	// Store per consumer name over the shared processed_events table.
	tenantLifecycleInbox := mustInbox(pool, domain.ConsumerTenantLifecycle)
	delegationEventsInbox := mustInbox(pool, domain.ConsumerDelegationEvents)
	sqsEnv := eventcfg.LoadSQS()
	eventcfg.LogWarningsTo(log, sqsEnv.Warnings)
	// Probe may have cleared the URL; keep that override so a missing
	// floci queue idles instead of spinning.
	sqsEnv.QueueURL = sqsQueueURL
	// dlqPublisher is platform-events' DLQ forwarder over the same SQS client.
	// It resolves each queue's DLQ from the queue's own RedrivePolicy (cached),
	// and the consumers use it (WithDLQForwarding) for malformed messages and
	// for messages past SQS_MAX_RECEIVE_COUNT deliveries.
	dlqPublisher, err := events.NewSQSDLQPublisherWithClient(events.DLQConfig{
		Region:       sqsEnv.Region,
		ConsumerName: serviceName,
		Logger:       log,
	}, sqsClient)
	if err != nil {
		panic(fmt.Sprintf("build DLQ publisher: %v", err))
	}
	sqsConsumer, err := consumer.New(sqsClient, sqsEnv, log, dlqPublisher, tenantLifecycleInbox, provSvc)
	if err != nil {
		panic(fmt.Sprintf("create SQS consumer: %v", err))
	}

	// Gap 7 Option C — DelegationEnded consumer (delegation-ended-user-profile-q).
	// Clears stale delegate pointers when iam-delegation ends a delegation,
	// regardless of whether Delegation's own fire-and-forget DEL-6 call succeeded.
	// Same SQS settings (region, concurrency, visibility timeout) as the
	// tenant-lifecycle consumer, on its own queue.
	delEventsEnv := sqsEnv
	delEventsEnv.QueueURL = os.Getenv("DELEGATION_EVENTS_QUEUE_URL")
	delegationConsumer, err := consumer.NewDelegationConsumer(sqsClient, delEventsEnv, log, dlqPublisher, delegationEventsInbox, availSvc)
	if err != nil {
		panic(fmt.Sprintf("create delegation events consumer: %v", err))
	}
	// DLQ preflight: a consumed queue with no usable RedrivePolicy is a
	// deployment error — dead-lettered messages would be lost.
	for _, url := range []string{sqsEnv.QueueURL, delEventsEnv.QueueURL} {
		if err := consumer.RequireDLQ(ctx, dlqPublisher, url, log); err != nil {
			panic(fmt.Sprintf("DLQ preflight: %v", err))
		}
	}

	// outboxRunnerHealthy tracks whether the runner is still active. It starts
	// true and flips to false on an unexpected exit (non-context-cancelled error).
	// The /readyz Outbox pinger reads this so a permanently-stopped runner
	// removes the pod from load-balancing rather than silently losing events.
	var outboxRunnerHealthy atomic.Bool
	outboxRunnerHealthy.Store(true)
	go func() {
		defer goroutineRecover("outbox-runner", log)
		if err := outboxRunner.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Error("outbox runner stopped unexpectedly", map[string]interface{}{"error": err.Error()})
			outboxRunnerHealthy.Store(false)
		}
	}()
	processedEventsTTL := 8 * 24 * time.Hour
	if s := os.Getenv("PROCESSED_EVENTS_TTL_DAYS"); s != "" {
		if n, err := strconv.Atoi(s); err != nil || n <= 0 {
			log.Warn("PROCESSED_EVENTS_TTL_DAYS is not a positive integer; using default 8 days", map[string]interface{}{"value": s})
		} else {
			processedEventsTTL = time.Duration(n) * 24 * time.Hour
		}
	}
	// Outbox prune retention is independent of the consumer dedup ledger
	// (matches iam-org-membership OUTBOX_RETENTION_DAYS → PrunePublished).
	outboxRetention := 8 * 24 * time.Hour
	if s := os.Getenv("OUTBOX_RETENTION_DAYS"); s != "" {
		if n, err := strconv.Atoi(s); err != nil || n <= 0 {
			log.Warn("OUTBOX_RETENTION_DAYS is not a positive integer; using default 8 days", map[string]interface{}{"value": s})
		} else {
			outboxRetention = time.Duration(n) * 24 * time.Hour
		}
	}
	go runOOOSweep(ctx, availSvc, log)
	sweeper := pgadapter.NewMaintenanceSweeper(pool).WithSysPool(sysPool)
	go runMaintenanceSweep(ctx, sweeper, outboxRunner, []*inbox.Store{tenantLifecycleInbox, delegationEventsInbox}, processedEventsTTL, outboxRetention, log)
	go runRLSViolationExporter(ctx, sweeper, log)
	go runProvisionalStaleExporter(ctx, sweeper, log)
	go runSignatureErasurePendingExporter(ctx, userRepo, log)
	// Only start the SQS consumer goroutine when a queue URL is configured.
	// An empty URL means MVP idle mode — no goroutine, no queue probe spam.
	if sqsQueueURL != "" {
		go func() {
			defer goroutineRecover("sqs-tenant-lifecycle-consumer", log)
			if err := sqsConsumer.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("SQS consumer stopped", map[string]interface{}{"error": err.Error()})
			}
		}()
	}
	// Gap 7 Option C: start the DelegationEnded consumer when the queue URL is set.
	if os.Getenv("DELEGATION_EVENTS_QUEUE_URL") != "" {
		go func() {
			defer goroutineRecover("sqs-delegation-events-consumer", log)
			if err := delegationConsumer.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("delegation events consumer stopped", map[string]interface{}{"error": err.Error()})
			}
		}()
	}

	// 9. Router — follow the middleware order from platform-gincommon README:
	//    ObservabilityMiddlewares (RequestTimeout innermost) → docs + public routes
	//    → ProtectedMiddlewares → GUCBridgeMiddleware → API routes
	userH := httpadapter.NewUserHandler(userSvc, availSvc, log)
	availH := httpadapter.NewAvailabilityHandler(availSvc, log)
	prefsH := httpadapter.NewPreferencesHandler(prefsSvc, userSvc, log)
	llmH := httpadapter.NewLLMContextHandler(llmCtxSvc, log)
	sigH := httpadapter.NewSignatureHandler(userSvc, objectStore, cache, log)
	internalH := httpadapter.NewInternalHandler(provSvc, cache, log)
	notifCtxH := httpadapter.NewNotificationContextHandler(notifCtxSvc, log)

	// Rate-limiter sweep evicts idle per-user entries on a 1 h timer alongside
	// the existing size-threshold sweep, preventing unbounded memory growth.
	// (Presign rate limiting is now enforced via a shared Valkey counter — no sweep needed.)
	userH.StartRateLimiterSweep(ctx)

	router := httpadapter.NewRouter(httpadapter.RouterConfig{
		GinConfig: cfg,
		Docs: httpadapter.DocsConfig{
			Environment: appEnv,
			Enabled:     os.Getenv("DOCS_ENABLED") == "true",
			AuthToken:   os.Getenv("DOCS_AUTH_TOKEN"),
		},

		UserHandler:                userH,
		AvailabilityHandler:        availH,
		PreferencesHandler:         prefsH,
		LLMContextHandler:          llmH,
		SignatureHandler:           sigH,
		InternalHandler:            internalH,
		NotificationContextHandler: notifCtxH,

		Postgres: pingerFunc(func(ctx context.Context) error {
			if hs := pool.Health(ctx); !hs.Healthy {
				return errors.New("database down")
			}
			return nil
		}),
		// sysPool is a separate physical connection (BYPASSRLS role) from the
		// app pool above — Health (not Ping) so /readyz uses pgcommon's
		// pool-stats check, matching the app pool and iam-realm-provisioner.
		SysPostgres: pingerFunc(func(ctx context.Context) error {
			if hs := sysPool.Health(ctx); !hs.Healthy {
				return errors.New("sys database not healthy")
			}
			return nil
		}),
		Cache: cache,
		Outbox: pingerFunc(func(context.Context) error {
			// First check the liveness flag: if the runner goroutine exited
			// after startup, mark unhealthy so the pod drains from load-balancing.
			if !outboxRunnerHealthy.Load() {
				return errors.New("outbox runner stopped unexpectedly — events not publishing")
			}
			select {
			case <-outboxRunner.Ready():
				return nil
			default:
				return errors.New("outbox initialising")
			}
		}),
	})
	r := router.Handler()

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

	// Metrics on a dedicated port/listener, separate from the API server
	// above — so a NetworkPolicy can grant the monitoring namespace scrape
	// access without also granting it access to the tenant-facing/gateway
	// API surface. Mirrors iam-org-membership's and iam-tender-acl's
	// identical split.
	//
	// gincommon.MetricsHandler serves everything registered on
	// gincommon.MetricsRegisterer() — gincommon's HTTP metrics, business
	// metrics (metrics.Register), pgcommon and platform-events — and keeps
	// serving the rest if one collector fails during a scrape
	// (promhttp.ContinueOnError, rate-limited error log). This is the "pass
	// through platform-gincommon" contract for metric serving.
	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", gincommon.MetricsHandler())
	metricsServer := &http.Server{
		Addr:              ":" + envOr("METRICS_PORT", "9090"),
		Handler:           metricsMux,
		ReadHeaderTimeout: 5 * time.Second,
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
		defer goroutineRecover("http-server", log)
		log.Info("server listening", map[string]interface{}{"addr": srv.Addr})
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", map[string]interface{}{"error": err.Error()})
		}
	}()
	go func() {
		defer goroutineRecover("metrics-server", log)
		log.Info("metrics server starting", map[string]interface{}{"addr": metricsServer.Addr})
		if err := metricsServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("metrics server error", map[string]interface{}{"error": err.Error()})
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
	//   5. Close caches
	//   6. DrainAndClose pools — wait for in-flight WithConn/RunInTx
	//   7. Flush tracing + logs

	// 1. Stop accepting new requests; drain in-flight ones (30 s max).
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("HTTP server shutdown error", map[string]interface{}{"error": err.Error()})
	}
	if err := metricsServer.Shutdown(shutdownCtx); err != nil {
		log.Error("metrics server shutdown error", map[string]interface{}{"error": err.Error()})
	}

	// 2. Drain outbox BEFORE cancelling the background ctx — Stop() honours
	//    the runner's DrainTimeout only while its Start() ctx is still live.
	if err := outboxRunner.Stop(); err != nil {
		log.Error("outbox runner drain error", map[string]interface{}{"error": err.Error()})
	}

	// 3. Cancel background goroutines (OOO sweep, model fetcher, exporters).
	cancelBackgroundWork()

	// 4. Drain SQS consumers — wait for any in-flight handlers to finish.
	//    Both Stop() calls run in parallel; each internally honours
	//    SQS_DRAIN_TIMEOUT via events.WithDrainTimeout. The outer select adds a
	//    hard ceiling so a deadlocked handler (e.g. waiting on a DB that's
	//    already draining) cannot block pod shutdown past the grace period budget.
	var consumersStopped sync.WaitGroup
	for name, c := range map[string]events.Consumer{"SQS consumer": sqsConsumer, "delegation events consumer": delegationConsumer} {
		consumersStopped.Go(func() {
			if err := c.Stop(); err != nil {
				log.Error(name+" stop error", map[string]interface{}{"error": err.Error()})
			}
		})
	}
	sqsDrainBudget := 10 * time.Second // matches the grace-period budget comment below
	if s := os.Getenv("SQS_DRAIN_TIMEOUT"); s != "" {
		if d, err := time.ParseDuration(s); err != nil || d <= 0 {
			log.Warn("SQS_DRAIN_TIMEOUT is not a valid positive duration; using default 10s", map[string]interface{}{"value": s})
		} else {
			sqsDrainBudget = d + 2*time.Second // small buffer above Stop()'s own timeout
		}
	}
	consumerStopDone := make(chan struct{})
	go func() { consumersStopped.Wait(); close(consumerStopDone) }()
	select {
	case <-consumerStopDone:
	case <-time.After(sqsDrainBudget):
		log.Warn("SQS consumer drain timed out; proceeding with shutdown", nil)
	}

	// 5. Close Valkey client — drains the connection pool after all cache reads
	//    from in-flight requests have completed (HTTP server already shut down).
	if err := cache.Close(); err != nil {
		log.Error("valkey client close error", map[string]interface{}{"error": err.Error()})
	}

	// 6. DrainAndClose waits for in-flight WithConn/RunInTx callbacks then
	//    force-closes — pgcommon's documented graceful path. defer Close()
	//    above remains a safety net for panic/early-return and is idempotent
	//    after DrainAndClose returns (must not run concurrently).
	//    Its own deadline: shutdownCtx (step 1's 30 s) has normally expired by
	//    now — HTTP, outbox and SQS drains ran in between — and an expired ctx
	//    would force-close without waiting. 5 s is the remaining
	//    budget: 5 s preStop + 30 HTTP + 30 outbox + 10 SQS + 5 pool = 80 s,
	//    inside terminationGracePeriodSeconds (85, deploy/helm values); the
	//    request, outbox and consumer work that opens transactions has
	//    already stopped, so only stragglers are waited for.
	poolDrainCtx, cancelPoolDrain := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelPoolDrain()
	if err := pool.DrainAndClose(poolDrainCtx); err != nil {
		log.Error("app pool drain error", map[string]interface{}{"error": err.Error()})
	}
	if err := sysPool.DrainAndClose(poolDrainCtx); err != nil {
		log.Error("sysPool drain error", map[string]interface{}{"error": err.Error()})
	}

	// Flush OTel spans and buffered Zap logs — called AFTER the server has stopped
	// accepting requests so all span data from in-flight requests is already queued.
	shutdownTracing()
	if err := gincommon.Shutdown(log); err != nil {
		log.Error("logger/tracer flush error at shutdown", map[string]interface{}{"error": err.Error()})
	}
}

// ── helpers ──────────────────────────────────────────────────────────────────

// cacheObs implements port.CacheObserver by delegating to the Tier 3 cache
// hit/miss counters in the metrics package. It lives here (not in metrics/)
// because go-arch-lint restricts the observability component to vendor deps
// only — it must not import core/port.
type cacheObs struct{}

var _ port.CacheObserver = cacheObs{} // compile-time: cacheObs must satisfy port.CacheObserver

func (cacheObs) CacheHit(op string)  { metrics.RecordCacheHit(op) }
func (cacheObs) CacheMiss(op string) { metrics.RecordCacheMiss(op) }

// goroutineRecover is deferred at the entry of every long-running goroutine.
// A panic in the goroutine body is caught, logged, and the goroutine exits
// cleanly — the server process survives. The goroutine name is included in
// the log so operators can identify the affected worker.
func goroutineRecover(name string, log port.Logger) {
	if r := recover(); r != nil {
		log.Error("background goroutine panic — goroutine exiting", map[string]any{
			"goroutine": name,
			"panic":     fmt.Sprintf("%v", r),
		})
	}
}

// pingerFunc adapts a plain function to httpadapter.Pinger so /readyz checks
// (Postgres, outbox) can be wired without the http package importing the
// concrete pgcommon/outbox types.
type pingerFunc func(ctx context.Context) error

func (f pingerFunc) Health(ctx context.Context) error { return f(ctx) }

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

// validateCacheTTL checks CACHE_TTL_SECONDS and returns whether the value is
// usable. An unset variable is a no-op (service.CacheBaseTTL default applies).
// A set-but-invalid value is logged as a Warn and the default is used — cache
// TTL is not critical enough to block pod startup. Valid range: [60, 3600].
// Extracted so env_test.go can call it without starting the full server.
func validateCacheTTL(log port.Logger) bool {
	s := os.Getenv("CACHE_TTL_SECONDS")
	if s == "" {
		return true
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 60 || n > 3600 {
		if log != nil {
			log.Warn("CACHE_TTL_SECONDS is not a valid integer in [60, 3600]; using default",
				map[string]interface{}{"value": s})
		}
		return false
	}
	return true
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func startModelFetcher(ctx context.Context, log port.Logger) func() []string {
	ragURL := envOr("RAG_SERVICE_URL", "http://localhost:8081")

	pollInterval := 5 * time.Minute
	if s := os.Getenv("RAG_MODELS_CACHE_TTL"); s != "" {
		if d, err := time.ParseDuration(s); err != nil || d <= 0 {
			log.Warn("RAG_MODELS_CACHE_TTL is not a valid positive duration; using default 5m", map[string]interface{}{"value": s})
		} else {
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
		defer goroutineRecover("model-fetcher", log)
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
// tlsSSLModes are the libpq sslmodes that refuse a plaintext connection.
var tlsSSLModes = map[string]bool{"require": true, "verify-ca": true, "verify-full": true}

// dsnRequiresTLS reports whether a URL or keyword/value Postgres DSN sets an
// sslmode that refuses plaintext. A missing sslmode counts as insecure.
func dsnRequiresTLS(dsn string) bool {
	if u, err := url.Parse(dsn); err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql") {
		return tlsSSLModes[u.Query().Get("sslmode")]
	}
	for _, field := range strings.Fields(dsn) {
		if v, ok := strings.CutPrefix(field, "sslmode="); ok {
			return tlsSSLModes[strings.Trim(v, "'")]
		}
	}
	return false
}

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
		// Unset falls back to the RLS-scoped app DSN (SystemDSNFromEnv) —
		// the OOO expiry sweep, the delegate sweeps and the compliance gauge
		// exporters then RLS-filter to zero rows instead of erroring, so no
		// alert fires. devOK: local dev commonly runs one Postgres role.
		{"SYSTEM_DATABASE_URL", true, "BYPASSRLS DSN for the system pool; without it cross-tenant sweeps and exporters silently RLS-filter to zero rows with no alert"},
		{"RAG_SERVICE_URL", true, "RAG service URL required for LLM model allow-list; service starts on built-in defaults without it"},
		// Empty in dev/local/test: the check is skipped and the consumer
		// goroutine is never started (see "Only start the SQS consumer
		// goroutine" below), so nothing is consumed and nothing is logged —
		// no idle line, no error. TenantOffboarded GDPR scrubs and
		// DelegationEnded pointer clears would never run, and no consumer
		// alert can fire. In prod/staging an empty value panics at startup.
		{"SQS_QUEUE_URL", true, "TenantOffboarded queue; without it tenant offboarding never scrubs this service's PII"},
		{"DELEGATION_EVENTS_QUEUE_URL", true, "DelegationEnded queue; without it ended delegations leave stale delegate pointers"},
	}

	var missing []string
	for _, r := range reqs {
		if os.Getenv(r.key) != "" {
			continue
		}
		if r.devOK && (appEnv == "dev" || appEnv == "local" || appEnv == "test") {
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

	// MIGRATION_DATABASE_URL is required with PG_BOUNCER_MODE=true, in every
	// environment: migrations take a session-scoped advisory lock, which
	// transaction pooling silently breaks, and the fallback would be the
	// PgBouncer DSN. DATABASE_URL being set is no exemption — it is the app
	// DSN and points at PgBouncer too (platform-pgcommon's own migrate CLI
	// refuses the same fallback). Exact "true", matching pgcommon's own
	// PG_BOUNCER_MODE parsing.
	if os.Getenv("MIGRATION_DATABASE_URL") == "" && os.Getenv("PG_BOUNCER_MODE") == "true" {
		missing = append(missing, "MIGRATION_DATABASE_URL: required when PG_BOUNCER_MODE=true — migrations must bypass PgBouncer (use the direct Postgres port 5432)")
	}

	// Enforce TLS on the Valkey connection in production/staging. A plaintext
	// connection exposes session tokens and idempotency keys on the network.
	isProd := appEnv == "prod" || appEnv == "staging"
	if isProd {
		if valkeyURL := os.Getenv("VALKEY_URL"); valkeyURL != "" && !strings.HasPrefix(valkeyURL, "rediss://") {
			missing = append(missing, "VALKEY_URL: must use rediss:// scheme in production/staging for TLS — got a plaintext URL")
		}
		// Same for Postgres. pgcommon only warns about a DSN without
		// sslmode, and pgx then uses "prefer", which silently falls back to
		// plaintext; SYSTEM_DATABASE_URL is the BYPASSRLS role.
		for _, key := range []string{"DATABASE_URL", "MIGRATION_DATABASE_URL", "SYSTEM_DATABASE_URL"} {
			if dsn := os.Getenv(key); dsn != "" && !dsnRequiresTLS(dsn) {
				missing = append(missing, key+": must set sslmode=require, verify-ca or verify-full in production/staging")
			}
		}
		if mode := os.Getenv("PG_SSLMODE"); mode != "" && !tlsSSLModes[mode] {
			missing = append(missing, "PG_SSLMODE: must be require, verify-ca or verify-full in production/staging — got "+mode)
		}
	}

	// AWS_REGION must be a valid AWS region name. An invalid value is not caught
	// at startup by the SDK (it defaults silently) but causes all AWS API calls
	// to route to the wrong endpoint, producing confusing runtime failures.
	if region := os.Getenv("AWS_REGION"); region != "" {
		// AWS regions follow the pattern <geo>-<direction>-<number>, e.g. ap-south-1.
		if !strings.HasPrefix(region, "us-") && !strings.HasPrefix(region, "eu-") &&
			!strings.HasPrefix(region, "ap-") && !strings.HasPrefix(region, "ca-") &&
			!strings.HasPrefix(region, "sa-") && !strings.HasPrefix(region, "af-") &&
			!strings.HasPrefix(region, "me-") && !strings.HasPrefix(region, "il-") &&
			!strings.HasPrefix(region, "mx-") {
			missing = append(missing, fmt.Sprintf("AWS_REGION: %q does not look like a valid AWS region (expected prefix like us-, eu-, ap-)", region))
		}
	}

	if len(missing) > 0 {
		msg := "startup aborted — required environment variables are not set or are misconfigured:\n"
		for _, m := range missing {
			msg += "  • " + m + "\n"
		}
		panic(msg)
	}
}

func runMaintenanceSweep(ctx context.Context, sweeper *pgadapter.MaintenanceSweeper, runner *outbox.Runner, inboxes []*inbox.Store, processedEventsTTL, outboxRetention time.Duration, log port.Logger) {
	defer goroutineRecover("maintenance-sweep", log)
	const interval = 24 * time.Hour
	// First pass shortly after start (jittered so a rollout's replicas do not
	// all prune at once), then daily. Without it a pod restarted more often
	// than every 24 h — routine rollouts, HPA churn — never pruned at all.
	select {
	case <-ctx.Done():
		return
	case <-time.After(time.Minute + time.Duration(rand.Int64N(int64(4*time.Minute)))):
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		runMaintenancePass(ctx, sweeper, runner, inboxes, processedEventsTTL, outboxRetention, log)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// runMaintenancePass prunes each housekeeping table until it is caught up.
func runMaintenancePass(ctx context.Context, sweeper *pgadapter.MaintenanceSweeper, runner *outbox.Runner, inboxes []*inbox.Store, processedEventsTTL, outboxRetention time.Duration, log port.Logger) {
	const (
		rlsLogTTL        = 30 * 24 * time.Hour
		outboxPruneLimit = 1000 // rows per DELETE; keeps each statement's lock hold short
		inboxPruneBatch  = 1000
		// maxOutboxPruneBatches bounds one pass (1M rows); the rest waits for
		// the next pass rather than holding this goroutine indefinitely.
		maxOutboxPruneBatches = 1000
	)
	rlsDel, err := sweeper.CleanOldRows(ctx, rlsLogTTL)
	if err != nil {
		log.Error("maintenance sweep error", map[string]any{"error": err.Error()})
	} else {
		log.Info("maintenance sweep completed", map[string]any{"rls_log_deleted": rlsDel})
	}
	// platform-events owns the processed_events ledger — prune it through
	// each consumer's inbox.Store (which loops batches itself), never a
	// hand-rolled DELETE.
	for _, store := range inboxes {
		peDel, err := store.Prune(ctx, processedEventsTTL, inboxPruneBatch)
		if err != nil {
			log.Error("processed_events prune error", map[string]any{"consumer": store.Consumer(), "error": err.Error()})
		} else {
			log.Info("processed_events prune completed", map[string]any{"consumer": store.Consumer(), "rows_deleted": peDel})
		}
	}
	// platform-events owns outbox prune — never hand-roll DELETE FROM
	// outbox_events. PrunePublished deletes ONE batch per call, so loop until
	// a short batch: one call a day (1000 rows) is far below the rate every
	// write enqueues events, and outbox_events would grow without bound.
	var pruned int64
	for i := 0; i < maxOutboxPruneBatches; i++ {
		n, err := runner.PrunePublished(ctx, outboxRetention, outboxPruneLimit)
		pruned += n
		if err != nil {
			log.Error("outbox prune error", map[string]any{"error": err.Error(), "rows_deleted": pruned})
			return
		}
		if n < outboxPruneLimit {
			break
		}
	}
	log.Info("outbox prune completed", map[string]any{"rows_deleted": pruned})
}

// runRLSViolationExporter claims new rls_violation_log rows every minute and
// adds them to iam_rls_violations_total. Every replica runs it, but each row
// is claimed (stamped exported_at) by exactly one replica, so sum() across
// pods is the true count rather than count × replicas. The counter is
// monotone, so alerts use rate()/increase(); the audit table stays the
// source of truth. A pod that dies between the claim's commit and the Add
// loses that batch from the counter (at-most-once) — the rows remain in
// rls_violation_log for forensics.
func runRLSViolationExporter(ctx context.Context, sweeper *pgadapter.MaintenanceSweeper, log port.Logger) {
	defer goroutineRecover("rls-violation-exporter", log)
	const interval = time.Minute
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			counts, err := sweeper.ClaimRLSViolations(ctx, pgadapter.DefaultRLSViolationClaimLimit)
			if err != nil {
				log.Warn("rls violation exporter claim failed", map[string]any{"error": err.Error()})
			}
			// Rows from batches that committed before an error are claimed —
			// record them, or they would never be counted.
			for vType, n := range counts {
				if n > 0 {
					metrics.AddRLSViolations(vType, float64(n))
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
func runProvisionalStaleExporter(ctx context.Context, sweeper *pgadapter.MaintenanceSweeper, log port.Logger) {
	defer goroutineRecover("provisional-stale-exporter", log)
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
func runSignatureErasurePendingExporter(ctx context.Context, users *pgadapter.UserRepository, log port.Logger) {
	defer goroutineRecover("signature-erasure-pending-exporter", log)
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

func runOOOSweep(ctx context.Context, availSvc *service.AvailabilityService, log port.Logger) {
	defer goroutineRecover("ooo-sweep", log)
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
			// Wrap tick body in a closure with its own panic recovery: a nil
			// dereference or unexpected DB error in one tick must not kill the
			// goroutine — only the outer defer goroutineRecover handles that
			// case (exits cleanly), but here we want the loop to survive and
			// apply backoff instead of stopping OOO processing until pod restart.
			var activated, n int64
			var activateErr, sweepErr error
			func() {
				defer func() {
					if r := recover(); r != nil {
						log.Error("OOO sweep tick panic — loop continuing", map[string]any{
							"goroutine": "ooo-sweep-tick",
							"panic":     fmt.Sprintf("%v", r),
						})
						if activateErr == nil {
							activateErr = fmt.Errorf("tick panic: %v", r)
						}
					}
				}()
				// Activation runs before expiry each tick: a row whose ooo_from
				// and ooo_until both already elapsed (e.g. after a long outage)
				// is handled by ActivatePendingOOO's own missed-window branch,
				// not SweepExpiredOOO — which only ever sees status='ooo' rows,
				// so ordering here doesn't cause a row to be double-handled.
				activated, activateErr = availSvc.ActivatePendingOOO(ctx)
				n, sweepErr = availSvc.SweepExpiredOOO(ctx)
			}()
			if activateErr != nil {
				log.Error("OOO activation sweep error", map[string]any{"error": activateErr.Error()})
			} else {
				log.Info("OOO activation sweep completed", map[string]any{"activated_count": activated})
			}
			if sweepErr != nil {
				log.Error("OOO sweep error", map[string]any{"error": sweepErr.Error(), "next_retry": backoff.String()})
			} else {
				log.Info("OOO sweep completed", map[string]any{"reset_count": n})
			}
			if sweepErr != nil || activateErr != nil {
				if backoff < maxBackoff {
					backoff = min(backoff*2, maxBackoff)
					ticker.Reset(backoff)
				}
			} else if backoff != base {
				backoff = base
				ticker.Reset(backoff)
			}
		}
	}
}

// mustInbox builds the platform-events inbox.Store recording under consumer.
func mustInbox(pool *pgcommon.Pool, consumer domain.ProcessedEventsConsumer) *inbox.Store {
	store, err := inbox.NewStore(pool, string(consumer))
	if err != nil {
		panic(fmt.Sprintf("create inbox store %s: %v", consumer, err))
	}
	return store
}

// checkPoolRoles enforces the row-level-security posture of the two pools at
// startup (pgadapter.PoolRolePosture):
//
//   - The app pool must NOT bypass RLS, in every environment. A superuser or
//     BYPASSRLS app role ignores the FORCE ROW LEVEL SECURITY tenant policies,
//     so tenant isolation would rest on application code alone — and a local
//     setup like that hides RLS bugs instead of exercising them.
//   - The system pool MUST bypass RLS outside dev (it serves the cross-tenant
//     sweeps, exporters and the erasure reconciler, which otherwise silently
//     see zero rows). In dev without SYSTEM_DATABASE_URL it shares the app
//     role, which is reported, not fatal.
func checkPoolRoles(ctx context.Context, appPool, sysPool *pgcommon.Pool, sysConfigured bool, appEnv string, log port.Logger) {
	app, err := pgadapter.PoolRolePosture(ctx, appPool)
	if err != nil {
		panic(fmt.Sprintf("read app pool role attributes: %v", err))
	}
	if app.BypassesRLS() {
		panic(fmt.Sprintf("app database role %q bypasses row-level security (superuser=%t, bypassrls=%t): tenant isolation would not be enforced by the database. "+
			"Connect DATABASE_URL / PG_USER as a NOSUPERUSER NOBYPASSRLS role (locally: user_profile_app — run `make docker-reset` if your volume predates scripts/init-db.sql's role split)",
			app.Role, app.Superuser, app.BypassRLS))
	}
	sys, err := pgadapter.PoolRolePosture(ctx, sysPool)
	if err != nil {
		panic(fmt.Sprintf("read system pool role attributes: %v", err))
	}
	devLike := appEnv == "dev" || appEnv == "local" || appEnv == "test"
	if !sys.BypassRLS && !sys.Superuser {
		msg := fmt.Sprintf("system database role %q cannot bypass row-level security: cross-tenant sweeps, compliance gauges and signature erasure will see zero rows", sys.Role)
		if !devLike || sysConfigured {
			panic(msg + " — point SYSTEM_DATABASE_URL at the BYPASSRLS role")
		}
		log.Warn(msg+" (dev, SYSTEM_DATABASE_URL unset)", nil)
	}
	if !sys.CanWrite {
		// e.g. the read-only admin_readonly compliance role: the reconciler's
		// erasure clear, the OOO sweeps and the RLS export all UPDATE through
		// this pool and would fail on every run.
		msg := fmt.Sprintf("system database role %q lacks UPDATE on users / rls_violation_log", sys.Role)
		if !devLike || sysConfigured {
			panic(msg + " — SYSTEM_DATABASE_URL needs a BYPASSRLS role that can write (the migrator role), not a read-only one")
		}
		log.Warn(msg+" (dev, SYSTEM_DATABASE_URL unset)", nil)
	}
	log.Info("database role posture verified", map[string]interface{}{
		"app_role": app.Role, "system_role": sys.Role, "system_bypassrls": sys.BypassRLS,
	})
}
