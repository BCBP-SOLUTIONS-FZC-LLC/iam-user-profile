// Package main is the signature-erasure reconciler entry point (LLD §8.7 K2, §13).
//
// Invoked periodically by a Kubernetes CronJob. Each run enumerates users
// with signature_erasure_pending=true, deletes every S3 version + delete
// marker of their signature object (primary + CRR replica via bucket
// replication), and clears the flag. Exits 0 on completion regardless of
// per-row failures — those are surfaced via the iam_user_profile_signature_erasure_failed_total
// counter and re-attempted on the next tick.
package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"go.opentelemetry.io/otel"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	s3adapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/s3"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/logger"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgmetrics"
)

func main() {
	// Same Zap-backed logger the main server builds via platform-gincommon,
	// so reconciler logs land in the same sink/format as everything else.
	log, err := logger.NewLogger(envOr("APP_ENV", "dev"))
	if err != nil {
		die("failed to init logger: %v", err)
	}
	// Same TracerProvider as cmd/server so spans from this job export through
	// gincommon's OTLP pipeline when the collector is set.
	shutdownTracing := gincommon.InitTracingFromEnv()
	defer shutdownTracing()
	defer func() { _ = gincommon.Shutdown(log) }()

	serviceName := envOr("APP_NAME", "iam-user-profile-reconciler")
	buildVersion := envOr("BUILD_VERSION", "dev")
	// Prime gincommon's metrics-init API so Register() picks up the
	// {domain, service, environment} const labels, matching cmd/server and
	// iam-org-membership's reconciler. There is no /metrics listener
	// on this CronJob; the collectors still have to exist because the
	// job increments them.
	_ = gincommon.ObservabilityMiddlewares(gincommon.Config{
		Logger:       log,
		ServiceName:  serviceName,
		BuildVersion: buildVersion,
		Domain:       metrics.ObservabilityDomain,
		Environment:  envOr("APP_ENV", "dev"),
	})
	metrics.Register()
	// pgcommon pool/query metrics share gincommon's registerer and identity
	// (same as cmd/server). Initialised before NewPool so the pool gauges
	// register.
	metricWarnings, err := pgmetrics.InitWithIdentity(
		pgmetrics.IdentityFromLabels(gincommon.MetricsConstLabels()), gincommon.MetricsRegisterer())
	if err != nil {
		die("init platform-pgcommon metrics: %v", err)
	}
	for _, w := range metricWarnings {
		log.Warn("platform-pgcommon metric not registered", map[string]interface{}{"metric": w.Metric, "error": w.Error()})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ctx, jobSpan := otel.Tracer(serviceName).Start(ctx, "reconciler.signature-erasure")
	defer jobSpan.End()

	batchSize, _ := strconv.Atoi(envOr("SIGNATURE_ERASURE_RECONCILE_BATCH", "100"))
	if batchSize <= 0 {
		batchSize = 100
	}

	// pgcommon.ConfigFromEnv reads DATABASE_URL/PG_* directly — same source
	// cmd/server/main.go uses — so pool sizing and DSN assembly have exactly
	// one implementation instead of a second one hand-rolled here (this used
	// to hardcode MaxConns: 4 independently of PG_MAX_CONNS).
	pgCfg, pgWarnings := pgcommon.ConfigFromEnv()
	for _, w := range pgWarnings {
		log.Warn("postgres config warning", map[string]interface{}{"key": w.Key, "reason": w.Reason})
	}
	// DSNFromEnv (not a bare ApplyStatementTimeout(pgCfg.DSN)) so the
	// DATABASE_URL bypass applies here too: PG_STATEMENT_TIMEOUT must be
	// ignored when DATABASE_URL is set verbatim, per ApplyStatementTimeout's
	// own contract.
	pgCfg.DSN = pgadapter.DSNFromEnv()
	pgCfg.GUCProvider = pgcommon.GUCSetFromContext
	pgCfg.Logger = pgadapter.NewLoggerAdapter(log)
	// Same TracerProvider as cmd/server so db.query spans from this job
	// export through gincommon's OTLP pipeline when the collector is set.
	queryTracer := pgadapter.NewOTelTracer(serviceName)
	pgCfg.Tracer = queryTracer
	pool, err := pgcommon.NewPool(ctx, pgCfg)
	if err != nil {
		die("connect to postgres: %v", err)
	}

	// DrainAndClose is pgcommon's graceful path (wait for in-flight
	// WithConn/RunInTx, then close). A CronJob is short-lived and
	// os.Exit(1) on failure skips defers, so drain is also invoked
	// explicitly on those paths. sync.Once keeps DrainAndClose and a
	// later defer from running concurrently (pgcommon forbids that).
	var sysPool *pgcommon.Pool
	var drainOnce sync.Once
	drainPools := func() {
		drainOnce.Do(func() {
			drainCtx, cancelDrain := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancelDrain()
			if err := pool.DrainAndClose(drainCtx); err != nil {
				log.Error("app pool drain error", map[string]interface{}{"error": err.Error()})
			}
			if sysPool != nil {
				if err := sysPool.DrainAndClose(drainCtx); err != nil {
					log.Error("sysPool drain error", map[string]interface{}{"error": err.Error()})
				}
			}
		})
	}
	defer drainPools()

	// LLD §4.4: reconciler enumerates users across every tenant, which
	// requires BYPASSRLS. SYSTEM_DATABASE_URL must point to that privileged
	// role in production. Falls back to DSNFromEnv() in dev; the list query
	// will then be RLS-filtered and return 0 rows (safe no-op).
	//
	// *pgcommon.Pool via SystemPoolConfig — same helper as cmd/server
	// (no GUCProvider, PGBouncerMode forced true, ConfigFromEnv pool
	// sizing). Tracer is wired separately so db.query spans export
	// through gincommon's TracerProvider.
	sysCfg := pgadapter.SystemPoolConfig(pgadapter.SystemDSNFromEnv(), log)
	sysCfg.Tracer = queryTracer
	sysPool, err = pgcommon.NewPool(ctx, sysCfg)
	if err != nil {
		drainPools()
		die("connect sysPool: %v", err)
	}

	awsCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(envOr("AWS_REGION", "ap-south-1")))
	if err != nil {
		drainPools()
		die("load aws config: %v", err)
	}
	var s3Opts []func(*s3.Options)
	if ep := os.Getenv("AWS_ENDPOINT_URL"); ep != "" {
		s3Opts = append(s3Opts, func(o *s3.Options) { o.BaseEndpoint = &ep; o.UsePathStyle = true })
	}
	s3Client := s3.NewFromConfig(awsCfg, s3Opts...)
	presignExpiry := 5 * time.Minute
	store := s3adapter.New(s3Client, envOr("S3_BUCKET", "user-profile-signatures"), presignExpiry)

	// LLD §8.7 K2: when a CRR replica is configured, purge both primary and
	// replica before clearing signature_erasure_pending. Reconciler and server
	// share the same env var contract so a single deployment config drives both.
	if replicaBucket := os.Getenv("S3_REPLICA_BUCKET"); replicaBucket != "" {
		replicaClient := s3Client
		if replicaRegion := os.Getenv("S3_REPLICA_REGION"); replicaRegion != "" {
			replicaCfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(replicaRegion))
			if err != nil {
				drainPools()
				die("load aws config for replica region: %v", err)
			}
			replicaClient = s3.NewFromConfig(replicaCfg, s3Opts...)
		}
		store.WithReplica(replicaClient, replicaBucket)
	}

	users := pgadapter.NewUserRepository(pool).WithSysPool(sysPool)

	svc := service.NewSignatureErasureService(users, store).WithLogger(log)
	res, err := svc.Reconcile(ctx, batchSize)

	// Emit metrics so the CronJob's success shows up on the dashboard even
	// when Prometheus scrapes only the long-running server pods (Push Gateway
	// is out of scope here — operators track via kube state + counters
	// published on the next server-side gauge refresh).
	if metrics.SignatureErasurePending != nil {
		if remaining, cErr := users.CountSignatureErasurePending(ctx); cErr == nil {
			metrics.SignatureErasurePending.Set(float64(remaining))
		}
	}
	if metrics.SignatureErasureFailed != nil {
		for reason, count := range res.FailuresByReason {
			if count > 0 {
				metrics.SignatureErasureFailed.WithLabelValues(reason).Add(float64(count))
			}
		}
	}

	log.Info("signature erasure reconcile complete", map[string]interface{}{
		"attempted": res.Attempted, "cleared": res.Cleared, "failed": res.Failed,
	})
	if err != nil {
		// Non-fatal: individual row failures do not fail the CronJob.
		log.Warn("signature erasure reconcile encountered errors", map[string]interface{}{"error": err.Error()})
	}
	drainPools()
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
	os.Exit(1)
}
