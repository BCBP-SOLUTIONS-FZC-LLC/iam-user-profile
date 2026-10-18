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
	"github.com/prometheus/client_golang/prometheus/push"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	s3adapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/s3"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/logger"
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
	serviceName := envOr("APP_NAME", "iam-user-profile")
	buildVersion := envOr("BUILD_VERSION", "dev")
	appEnv := envOr("APP_ENV", "dev")
	// Same TracerProvider and identity as cmd/server so spans from this job
	// export through gincommon's OTLP pipeline when the collector is set.
	shutdownTracing, err := gincommon.InitTracingWithConfig(gincommon.TracingConfig{
		ServiceName:  serviceName,
		BuildVersion: buildVersion,
		Domain:       metrics.ObservabilityDomain,
		Environment:  appEnv,
		Logger:       log,
	})
	if err != nil {
		die("init tracing: %v", err)
	}
	defer shutdownTracing()
	defer func() { _ = gincommon.Shutdown(log) }()

	// Prime gincommon's metrics-init API so Register() picks up the
	// {domain, service, environment} const labels, matching cmd/server and
	// iam-org-membership's reconciler. The service identity is the same as
	// cmd/server's ("iam-user-profile"): gincommon only accepts Tier 3 names
	// under the service's own iam_user_profile_ prefix, and the job is told
	// apart by its span name, not by a second service label. There is no
	// /metrics listener on this CronJob; the collectors still have to exist
	// because the job increments them.
	_ = gincommon.ObservabilityMiddlewares(gincommon.Config{
		Logger:       log,
		ServiceName:  serviceName,
		BuildVersion: buildVersion,
		Domain:       metrics.ObservabilityDomain,
		Environment:  appEnv,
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

	// SYSTEM_DATABASE_URL unset means the sysPool silently reuses the
	// RLS-scoped app DSN, so ListSignatureErasurePending RLS-filters to zero
	// rows and pending GDPR erasures are never processed — with no error and
	// no alert. Fail fast outside dev; mirrors cmd/server's
	// validateRequiredEnv entry (and iam-org-membership's reconciler).
	if os.Getenv("SYSTEM_DATABASE_URL") == "" && !isDevLikeEnv(appEnv) {
		die("SYSTEM_DATABASE_URL is required outside dev (APP_ENV=%s) — must be the BYPASSRLS role, or the signature-erasure sweep silently RLS-filters to zero rows", appEnv)
	}
	// A CronJob is never scraped: without the Pushgateway its failure counter
	// goes nowhere and the erasure-failing alert can never fire.
	if os.Getenv("PROMETHEUS_PUSHGATEWAY_URL") == "" && !isDevLikeEnv(appEnv) {
		die("PROMETHEUS_PUSHGATEWAY_URL is required outside dev (APP_ENV=%s) — the reconciler's metrics are pushed, never scraped", appEnv)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ctx, jobSpan := gincommon.NewTracer(serviceName).Start(ctx, "reconciler.signature-erasure")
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
	// PG_STATEMENT_TIMEOUT / PG_LOCK_TIMEOUT are already on pgCfg
	// (StatementTimeout / LockTimeout): pgcommon applies them per transaction
	// with SET LOCAL, so they also hold behind PgBouncer.
	pgCfg.DSN = pgadapter.DSNFromEnv()
	pgCfg.GUCProvider = pgcommon.GUCSetFromContext
	pgCfg.Logger = pgadapter.NewLoggerAdapter(log)
	// Same TracerProvider as cmd/server so db.query spans from this job
	// export through gincommon's OTLP pipeline when the collector is set.
	queryTracer := gincommon.NewSpanTracer(serviceName)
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
	// role (checked above outside dev). Falls back to DSNFromEnv() in dev;
	// the list query is then RLS-filtered and returns 0 rows.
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
	// The erasure list is cross-tenant: without BYPASSRLS it RLS-filters to
	// zero rows and pending GDPR erasures are never processed, silently.
	if posture, err := pgadapter.PoolRolePosture(ctx, sysPool); err != nil {
		drainPools()
		die("read system pool role attributes: %v", err)
	} else if !posture.BypassesRLS() && !isDevLikeEnv(appEnv) {
		drainPools()
		die("system database role %q cannot bypass row-level security — point SYSTEM_DATABASE_URL at the BYPASSRLS role", posture.Role)
	} else if !posture.CanWrite && !isDevLikeEnv(appEnv) {
		drainPools()
		die("system database role %q lacks UPDATE on users — erasures would never clear their pending flag; use a BYPASSRLS role that can write (not the read-only admin_readonly)", posture.Role)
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

	// Record this run's outcome. A CronJob pod is never scraped, so the
	// collectors are pushed to the Pushgateway below (pushMetrics); without
	// PROMETHEUS_PUSHGATEWAY_URL only the server pods' own
	// iam_user_profile_signature_erasure_pending{,_stale} gauges reach
	// Prometheus.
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
	pushMetrics(log)
	drainPools()
}

// pushGroupingJob is the cronjob grouping label of this job's Pushgateway
// group (the service label stays "iam-user-profile", from gincommon).
const pushGroupingJob = "signature-erasure"

// pushMetrics pushes this run's metrics to the Prometheus Pushgateway at
// PROMETHEUS_PUSHGATEWAY_URL, grouped by cronjob, replacing the previous
// run's group — the only way a CronJob's counters (e.g.
// iam_user_profile_signature_erasure_failed_total, which
// IAMUserProfileSignatureErasureFailing alerts on) reach Prometheus. An unset
// URL skips the push (local runs). A failed push is logged and never fails
// the job. Its own timeout is independent of the run's context, so a run
// that used up its budget still reports.
func pushMetrics(log port.Logger) {
	url := os.Getenv("PROMETHEUS_PUSHGATEWAY_URL")
	if url == "" {
		return
	}
	pushCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := push.New(url, "iam-user-profile-reconciler").
		Grouping("cronjob", pushGroupingJob).
		Gatherer(gincommon.MetricsGatherer()).
		PushContext(pushCtx)
	if err != nil {
		log.Warn("pushgateway push failed — this run's metrics are lost", map[string]interface{}{"error": err.Error()})
	}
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

// isDevLikeEnv reports whether appEnv is a developer environment (local,
// dev, test), where a single-role Postgres without BYPASSRLS is normal.
func isDevLikeEnv(appEnv string) bool {
	switch appEnv {
	case "local", "dev", "test":
		return true
	}
	return false
}
