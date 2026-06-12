package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/consumer"
	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	s3adapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/s3"
	valkeyAdapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/valkey"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/logger"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/migrate"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
)

func main() {
	appEnv := envOr("APP_ENV", "dev")
	if appEnv != "dev" {
		gin.SetMode(gin.ReleaseMode)
	}

	// 1. Logger — Zap adapter implementing port.Logger
	log, err := logger.NewLogger(appEnv)
	if err != nil {
		panic("failed to init logger: " + err.Error())
	}

	// 2. Tracing — initialise OTLP export before the router handles any traffic.
	//    shutdownTracing flushes buffered spans; called after srv.Shutdown() below.
	shutdownTracing := gincommon.InitTracingFromEnv()

	cfg := gincommon.Config{
		Logger:       log,
		ServiceName:  envOr("APP_NAME", "iam-user-profile"),
		BuildVersion: envOr("BUILD_VERSION", "dev"),
	}

	// 3. Database
	dsn := pgadapter.DSNFromEnv()
	maxConns, _ := strconv.Atoi(envOr("PG_MAX_CONNS", "10"))

	pool, err := pgcommon.NewPool(context.Background(), pgcommon.Config{
		DSN:           dsn,
		MaxConns:      int32(maxConns),
		MinConns:      0,
		PGBouncerMode: true,
		GUCProvider:   pgcommon.GUCSetFromContext,
	})
	if err != nil {
		panic(fmt.Sprintf("connect to postgres: %v", err))
	}
	defer pool.Close()

	ctx := context.Background()
	if err := pgadapter.RunMigrations(ctx, dsn); err != nil {
		panic(fmt.Sprintf("domain migrations: %v", err))
	}
	if err := outbox.ApplySchema(ctx, &pgmigrate.Runner{DSN: dsn}); err != nil {
		panic(fmt.Sprintf("outbox schema: %v", err))
	}

	txRunner := pgadapter.NewTxRunner(pool)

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
	if ep := os.Getenv("AWS_ENDPOINT_URL"); ep != "" {
		s3Opts = append(s3Opts, func(o *s3.Options) { o.BaseEndpoint = &ep; o.UsePathStyle = true })
		sqsOpts = append(sqsOpts, func(o *sqs.Options) { o.BaseEndpoint = &ep })
	}
	s3Client := s3.NewFromConfig(awsCfg, s3Opts...)
	sqsClient := sqs.NewFromConfig(awsCfg, sqsOpts...)

	// 6. Events publisher + outbox runner
	snsPublisher, err := events.NewSNSPublisher(events.SNSConfig{
		TopicARN:    os.Getenv("SNS_TOPIC_ARN"),
		Region:      envOr("AWS_REGION", "us-east-1"),
		EndpointURL: os.Getenv("AWS_ENDPOINT_URL"),
	})
	if err != nil {
		panic(fmt.Sprintf("create SNS publisher: %v", err))
	}

	outboxRunner, err := outbox.NewRunner(outbox.Config{
		Pool:         pool,
		Publisher:    snsPublisher,
		PollInterval: 500 * time.Millisecond,
		BatchSize:    50,
		MaxAttempts:  5,
	})
	if err != nil {
		panic(fmt.Sprintf("create outbox runner: %v", err))
	}

	// 7. Repositories and services
	userRepo := pgadapter.NewUserRepository(pool)
	availRepo := pgadapter.NewAvailabilityRepository(pool)
	prefsRepo := pgadapter.NewPreferencesRepository(pool)
	objectStore := s3adapter.New(s3Client, envOr("S3_BUCKET", "user-profile-signatures"), 5*time.Minute)

	allowedModels := startModelFetcher(ctx)

	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, nil, txRunner)
	prefsSvc := service.NewPreferencesService(prefsRepo, cache, txRunner, allowedModels)
	llmCtxSvc := service.NewLLMContextService(userRepo, availRepo, prefsRepo, cache)
	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)

	// 8. Background workers
	go func() {
		if err := outboxRunner.Start(ctx); err != nil {
			log.Error("outbox runner stopped", map[string]interface{}{"error": err.Error()})
		}
	}()
	go runOOOSweep(ctx, availRepo, log)
	go consumer.New(sqsClient, os.Getenv("SQS_QUEUE_URL"), log).Run(ctx)

	// 9. Router — follow the middleware order from platform-gincommon README:
	//    TimeoutMiddleware → ObservabilityMiddlewares → public routes
	//    → ProtectedMiddlewares → GUCBridgeMiddleware → API routes
	r := gin.New()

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
			c.JSON(http.StatusOK, gin.H{"status": "degraded", "cache": "down"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})
	// Prometheus scrape endpoint (restrict via NetworkPolicy in production).
	r.GET("/metrics", gin.WrapH(promhttp.Handler()))

	// Protected API routes — RequireAuth + ContextMiddleware + GUC bridge.
	userH := httpadapter.NewUserHandler(userSvc)
	availH := httpadapter.NewAvailabilityHandler(availSvc)
	prefsH := httpadapter.NewPreferencesHandler(prefsSvc)
	llmH := httpadapter.NewLLMContextHandler(llmCtxSvc)
	sigH := httpadapter.NewSignatureHandler(userSvc, objectStore)
	internalH := httpadapter.NewInternalHandler(provSvc)

	protected := append(
		gincommon.ProtectedMiddlewares(cfg),
		httpadapter.GUCBridgeMiddleware(),
	)

	v1 := r.Group("/api/v1", protected...)
	{
		u := v1.Group("/users")
		u.GET("/:id", userH.GetUser)
		u.POST(":batch", userH.BatchGetUsers)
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
		i := v1.Group("/internal")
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
		Addr:         ":" + envOr("APP_PORT", "8080"),
		Handler:      r,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		log.Info("server listening", map[string]interface{}{"addr": srv.Addr})
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", map[string]interface{}{"error": err.Error()})
		}
	}()

	<-quit
	log.Info("shutdown signal received — draining", nil)

	// Give in-flight requests up to 30 s to finish.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("HTTP server shutdown error", map[string]interface{}{"error": err.Error()})
	}

	// Stop outbox runner (drains current poll cycle up to DrainTimeout).
	if err := outboxRunner.Stop(); err != nil {
		log.Error("outbox runner drain error", map[string]interface{}{"error": err.Error()})
	}

	// Flush OTel spans and buffered Zap logs — called AFTER the server has stopped
	// accepting requests so all span data from in-flight requests is already queued.
	shutdownTracing()
	_ = gincommon.Shutdown(log)
}

// ── helpers ──────────────────────────────────────────────────────────────────

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func startModelFetcher(ctx context.Context) func() []string {
	ragURL := envOr("RAG_SERVICE_URL", "http://localhost:8081")
	models := []string{"claude-sonnet-4-6", "claude-opus-4-7"}
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if fetched, err := fetchModels(ctx, ragURL); err == nil {
					models = fetched
				}
			}
		}
	}()
	return func() []string { return models }
}

func fetchModels(ctx context.Context, ragURL string) ([]string, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ragURL+"/api/internal/models", nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck
	var result struct {
		Models []string `json:"models"`
	}
	return result.Models, json.NewDecoder(resp.Body).Decode(&result)
}

func runOOOSweep(ctx context.Context, availRepo *pgadapter.AvailabilityRepository, log consumer.Logger) {
	interval, _ := strconv.Atoi(envOr("OOO_SWEEP_INTERVAL_SECONDS", "60"))
	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := availRepo.ResetExpiredOOO(ctx)
			if err != nil {
				log.Error("OOO sweep error", map[string]interface{}{"error": err.Error()})
			} else if n > 0 {
				log.Info("OOO sweep reset", map[string]interface{}{"count": n})
			}
		}
	}
}
