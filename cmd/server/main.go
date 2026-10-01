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
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	_ "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/docs/swagger"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/consumer"
	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	eventbusadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	s3adapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/s3"
	valkeyAdapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/valkey"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"

	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/logger"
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

	// 2. Tracing — always install gincommon's TracerProvider so in-process
	// spans get valid trace IDs even when OTEL_EXPORTER_OTLP_ENDPOINT is unset
	// (dev). ObservabilityMiddlewares' EnsureInitTelemetry is then a no-op.
	shutdownTracing := gincommon.InitTracingFromEnv()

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
	// ObservabilityMiddlewares is gincommon's public metrics-init API. Call
	// it here (before any collector registration) so business / events /
	// pgcommon metrics land on gincommon.MetricsRegisterer with matching
	// {domain, service, environment} const labels. NewRouter applies the same
	// middleware slice to the Gin engine; metrics.Init is sync.Once.
	_ = gincommon.ObservabilityMiddlewares(cfg)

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
	// DSNFromEnv (not a bare ApplyStatementTimeout(pgCfg.DSN)) so the
	// DATABASE_URL bypass applies here too: PG_STATEMENT_TIMEOUT must be
	// ignored when DATABASE_URL is set verbatim, per ApplyStatementTimeout's
	// own contract.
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
	// gincommon.InitTracingFromEnv installed above — same OTLP pipeline as
	// HTTP spans from ObservabilityMiddlewares. Shared across app + sys
	// pools so both use one instrumentation scope, matching realm-provisioner.
	queryTracer := pgadapter.NewOTelTracer(serviceName)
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

	// Create a cancellable root context for background goroutines (OOO sweep,
	// model fetcher, SQS consumer). Cancelled during graceful shutdown after the
	// HTTP server has drained, so goroutines exit cleanly rather than being
	// force-killed by Kubernetes at terminationGracePeriodSeconds.
	ctx, cancelBackgroundWork := context.WithCancel(context.Background())
	defer cancelBackgroundWork() // safety net — cancel() is also called explicitly in shutdown

	if err := outbox.ApplySchema(ctx, &pgmigrate.Runner{DSN: migrationDSN}); err != nil {
		panic(fmt.Sprintf("outbox schema: %v", err))
	}
	if err := pgadapter.RunMigrations(ctx, migrationDSN, log); err != nil {
		panic(fmt.Sprintf("domain migrations: %v", err))
	}

	// 4. Cache
	cache := valkeyAdapter.New(envOr("VALKEY_URL", "localhost:6379"))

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
	snsCodec, err := buildGlueCodec(ctx, glueClient, os.Getenv("GLUE_REGISTRY_NAME"), schemaNames)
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
	// a different bucket name, or when running against floci).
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

	// WithLogger routes every core-service degraded-path warning (cache
	// failures, missing tx-bound publishers, etc.) through the same
	// Zap-backed sink the HTTP and consumer layers use — see logCtx.
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner).WithLogger(log)
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, outboxPublisher, txRunner).WithLogger(log)
	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, allowedModels).WithLogger(log)
	llmCtxSvc := service.NewLLMContextService(userRepo, availRepo, prefsRepo, cache).WithLogger(log)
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
	processedEventsRepo := pgadapter.NewProcessedEventsRepository(pool)
	sqsEnv := eventcfg.LoadSQS()
	eventcfg.LogWarningsTo(log, sqsEnv.Warnings)
	// Probe may have cleared the URL; keep that override so a missing
	// floci queue idles instead of spinning.
	sqsEnv.QueueURL = sqsQueueURL
	sqsConsumer, err := consumer.New(sqsClient, sqsEnv, log, processedEventsRepo, txRunner, provSvc)
	if err != nil {
		panic(fmt.Sprintf("create SQS consumer: %v", err))
	}

	// Gap 7 Option C — DelegationEnded consumer (delegation-ended-user-profile-q).
	// Clears stale delegate pointers when iam-delegation ends a delegation,
	// regardless of whether Delegation's own fire-and-forget DEL-6 call succeeded.
	delEventsEnv := eventcfg.SQSConfigEnv{
		QueueURL: os.Getenv("DELEGATION_EVENTS_QUEUE_URL"),
		Region:   envOr("AWS_REGION", "ap-south-1"),
	}
	delegationConsumer, err := consumer.NewDelegationConsumer(sqsClient, delEventsEnv, log, processedEventsRepo, txRunner, availSvc)
	if err != nil {
		panic(fmt.Sprintf("create delegation events consumer: %v", err))
	}

	go func() {
		if err := outboxRunner.Start(ctx); err != nil {
			log.Error("outbox runner stopped", map[string]interface{}{"error": err.Error()})
		}
	}()
	processedEventsTTL := 8 * 24 * time.Hour
	if n, err := strconv.Atoi(os.Getenv("PROCESSED_EVENTS_TTL_DAYS")); err == nil && n > 0 {
		processedEventsTTL = time.Duration(n) * 24 * time.Hour
	}
	// Outbox prune retention is independent of the consumer dedup ledger
	// (matches iam-org-membership OUTBOX_RETENTION_DAYS → PrunePublished).
	outboxRetention := 8 * 24 * time.Hour
	if n, err := strconv.Atoi(os.Getenv("OUTBOX_RETENTION_DAYS")); err == nil && n > 0 {
		outboxRetention = time.Duration(n) * 24 * time.Hour
	}
	go runOOOSweep(ctx, availSvc, log)
	sweeper := pgadapter.NewMaintenanceSweeper(pool).WithSysPool(sysPool)
	go runMaintenanceSweep(ctx, sweeper, outboxRunner, processedEventsTTL, outboxRetention, log)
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
	// Gap 7 Option C: start the DelegationEnded consumer when the queue URL is set.
	if os.Getenv("DELEGATION_EVENTS_QUEUE_URL") != "" {
		go func() {
			if err := delegationConsumer.Start(ctx); err != nil && !errors.Is(err, context.Canceled) {
				log.Error("delegation events consumer stopped", map[string]interface{}{"error": err.Error()})
			}
		}()
	}

	// 9. Router — follow the middleware order from platform-gincommon README:
	//    TimeoutMiddleware → ObservabilityMiddlewares → public routes
	//    → ProtectedMiddlewares → GUCBridgeMiddleware → API routes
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

	router := httpadapter.NewRouter(httpadapter.RouterConfig{
		GinConfig: cfg,
		Docs: httpadapter.DocsConfig{
			Environment: appEnv,
			Enabled:     os.Getenv("DOCS_ENABLED") == "true",
			AuthToken:   os.Getenv("DOCS_AUTH_TOKEN"),
		},

		UserHandler:         userH,
		AvailabilityHandler: availH,
		PreferencesHandler:  prefsH,
		LLMContextHandler:   llmH,
		SignatureHandler:    sigH,
		InternalHandler:     internalH,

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
	// HandlerFor uses gincommon.MetricsRegisterer() (cast to Gatherer — safe
	// because both prometheus.DefaultRegisterer and the isolated registry
	// gincommon installs in tests implement prometheus.Gatherer) so the
	// /metrics endpoint serves from the same registry that all business metrics
	// (metrics.Register), gincommon middleware metrics, pgcommon, and
	// platform-events all register into. This is the "pass through
	// platform-gincommon" contract for metric serving.
	metricsGatherer, ok := metricsReg.(prometheus.Gatherer)
	if !ok {
		panic("gincommon.MetricsRegisterer() does not implement prometheus.Gatherer — upgrade platform-gincommon")
	}
	metricsMux := http.NewServeMux()
	metricsMux.Handle("/metrics", promhttp.HandlerFor(
		metricsGatherer,
		promhttp.HandlerOpts{EnableOpenMetrics: true},
	))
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
		log.Info("server listening", map[string]interface{}{"addr": srv.Addr})
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", map[string]interface{}{"error": err.Error()})
		}
	}()
	go func() {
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
	if err := sqsConsumer.Stop(); err != nil {
		log.Error("SQS consumer stop error", map[string]interface{}{"error": err.Error()})
	}
	if err := delegationConsumer.Stop(); err != nil {
		log.Error("delegation events consumer stop error", map[string]interface{}{"error": err.Error()})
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
	if err := pool.DrainAndClose(shutdownCtx); err != nil {
		log.Error("app pool drain error", map[string]interface{}{"error": err.Error()})
	}
	if err := sysPool.DrainAndClose(shutdownCtx); err != nil {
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

	// MIGRATION_DATABASE_URL is optional — falls back to DSNFromEnv() when unset,
	// which is safe for direct-Postgres setups (no PgBouncer). Required when
	// PG_BOUNCER_MODE=true because advisory locks are session-scoped.
	if os.Getenv("MIGRATION_DATABASE_URL") == "" && os.Getenv("PG_BOUNCER_MODE") == "true" &&
		os.Getenv("DATABASE_URL") == "" {
		missing = append(missing, "MIGRATION_DATABASE_URL: required when PG_BOUNCER_MODE=true — migrations must bypass PgBouncer (use the direct Postgres port 5432)")
	}

	// Enforce TLS on the Valkey connection in production/staging. A plaintext
	// connection exposes session tokens and idempotency keys on the network.
	isProd := appEnv == "prod" || appEnv == "staging"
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
}

func runMaintenanceSweep(ctx context.Context, sweeper *pgadapter.MaintenanceSweeper, runner *outbox.Runner, processedEventsTTL, outboxRetention time.Duration, log port.Logger) {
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
			// platform-events owns outbox prune — never hand-roll DELETE FROM outbox_events.
			pruned, err := runner.PrunePublished(ctx, outboxRetention, outboxPruneLimit)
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
func runRLSViolationExporter(ctx context.Context, sweeper *pgadapter.MaintenanceSweeper, log port.Logger) {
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
func runProvisionalStaleExporter(ctx context.Context, sweeper *pgadapter.MaintenanceSweeper, log port.Logger) {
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
			// Activation runs before expiry each tick: a row whose ooo_from
			// and ooo_until both already elapsed (e.g. after a long outage)
			// is handled by ActivatePendingOOO's own missed-window branch,
			// not SweepExpiredOOO — which only ever sees status='ooo' rows,
			// so ordering here doesn't cause a row to be double-handled.
			activated, activateErr := availSvc.ActivatePendingOOO(ctx)
			if activateErr != nil {
				log.Error("OOO activation sweep error", map[string]any{"error": activateErr.Error()})
			} else {
				log.Info("OOO activation sweep completed", map[string]any{"activated_count": activated})
			}

			n, err := availSvc.SweepExpiredOOO(ctx)
			if err != nil {
				log.Error("OOO sweep error", map[string]any{"error": err.Error(), "next_retry": backoff.String()})
			} else {
				log.Info("OOO sweep completed", map[string]any{"reset_count": n})
			}

			if err != nil || activateErr != nil {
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
