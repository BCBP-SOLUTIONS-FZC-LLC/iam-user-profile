package postgres

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/puddle/v2"
)

// DSNFromEnv builds a PostgreSQL connection URL for the application pool by
// delegating host/port/user/password/dbname/sslmode parsing and DSN
// assembly to pgcommon.ConfigFromEnv() — the same env vars
// (DATABASE_URL/PG_HOST/PG_PORT/PG_USER/PG_PASSWORD/PG_DBNAME/PG_SSLMODE)
// platform-pgcommon itself reads to build the pool Config used by main.go,
// so there is exactly one DSN-assembly implementation instead of two drifting
// in parallel. Warnings from ConfigFromEnv (invalid/insecure settings
// replaced by defaults) are surfaced at the call site that owns a logger
// (see main.go); this helper only returns the DSN string.
//
// URL format is required because the migration runner (pgmigrate.Runner)
// calls url.Parse on the DSN after prepending "pgx5://"; a keyword/value DSN
// would produce invalid URL escapes (%20 for spaces) and fail at startup.
// pgcommon builds the DSN via net/url, which already produces this format.
func DSNFromEnv() string {
	cfg, _ := pgcommon.ConfigFromEnv()
	if os.Getenv("DATABASE_URL") != "" {
		// DATABASE_URL is returned verbatim by pgcommon.ConfigFromEnv — set
		// statement_timeout via its own query string, not appended here.
		return cfg.DSN
	}
	return ApplyStatementTimeout(cfg.DSN)
}

// ApplyStatementTimeout appends a server-side statement_timeout option to dsn
// so hung queries release pool connections instead of holding them for the
// full 30 s HTTP deadline. PG_STATEMENT_TIMEOUT accepts a Go duration string
// (e.g. "5s", "500ms"). This has no pgcommon equivalent — pgcommon.Config has
// no statement-timeout field — so it remains a small extension layered on
// top of the pgcommon-built DSN rather than a full DSN builder. Ignored when
// dsn is empty, PG_STATEMENT_TIMEOUT is unset, or statement_timeout is
// already present (idempotent).
func ApplyStatementTimeout(dsn string) string {
	if dsn == "" {
		return dsn
	}
	if strings.Contains(dsn, "statement_timeout") {
		return dsn
	}
	if t := os.Getenv("PG_STATEMENT_TIMEOUT"); t != "" {
		if d, err := time.ParseDuration(t); err == nil && d > 0 {
			// PostgreSQL expects milliseconds as an integer.
			dsn += fmt.Sprintf("&options=-c%%20statement_timeout%%3D%d", d.Milliseconds())
		}
	}
	return dsn
}

// SystemPoolConfig returns pgcommon.Config for the BYPASSRLS system pool
// (LLD §4.4), matching iam-org-membership. The system pool deliberately has
// no GUCProvider — cross-tenant reconciler/sweep queries run under a
// BYPASSRLS role — but still connects through PgBouncer in production, so
// PGBouncerMode is forced true unconditionally (SimpleProtocol + MinConns:0).
// A bare pgcommon.Config{DSN, Logger} literal would leave PGBouncerMode at
// the Go zero-value false and drop ConfigFromEnv pool sizing, breaking
// transaction-pooling deployments even when the app pool correctly reads
// PG_BOUNCER_MODE.
//
// Pool sizing, lifetimes, and SlowQueryThreshold are copied from
// ConfigFromEnv so sysPool and the app pool share one env-driven source
// of truth. Tracer is left unset — call sites wire NewOTelTracer so
// db.query spans export through gincommon's TracerProvider.
func SystemPoolConfig(dsn string, log port.Logger) pgcommon.Config {
	cfg, _ := pgcommon.ConfigFromEnv()
	cfg.DSN = ApplyStatementTimeout(dsn)
	cfg.GUCProvider = nil
	cfg.PGBouncerMode = true
	cfg.Tracer = nil
	if log != nil {
		cfg.Logger = NewLoggerAdapter(log)
	} else {
		cfg.Logger = nil
	}
	return cfg
}

// SystemDSNFromEnv returns the DSN to use for privileged cross-tenant reads
// and updates (LLD §4.4 sysPool caller). This must be a role with BYPASSRLS
// so the reconciler, the OOO sweep, and the compliance-metric exporters can
// enumerate/mutate all tenants regardless of any request-scoped GUC.
//
// Falls back to DSNFromEnv() when SYSTEM_DATABASE_URL is unset — safe for
// local dev where RLS is not enforced. In production the two DSNs MUST differ
// so the app pool remains scoped to the RLS-enforced role.
func SystemDSNFromEnv() string {
	if dsn := os.Getenv("SYSTEM_DATABASE_URL"); dsn != "" {
		return dsn
	}
	return DSNFromEnv()
}

// MigrationDSNFromEnv returns the DSN to use for schema migrations.
// Migrations must bypass PgBouncer (transaction pooling) because golang-migrate
// uses pg_advisory_lock which is session-scoped and breaks across pooled
// connections. MIGRATION_DATABASE_URL overrides to a direct Postgres connection;
// falls back to DSNFromEnv() when not set (safe for direct-Postgres setups).
func MigrationDSNFromEnv() string {
	if dsn := os.Getenv("MIGRATION_DATABASE_URL"); dsn != "" {
		return ApplyStatementTimeout(dsn)
	}
	return DSNFromEnv()
}

// TxRunner wraps pgcommon.Pool to implement port.TxRunner.
// When a port.EventPublisher is provided it is injected into the transaction
// context so services can call port.EventPublisherFromContext(txCtx).
type TxRunner struct {
	pool   *pgcommon.Pool
	events port.EventPublisher
}

func NewTxRunner(pool *pgcommon.Pool, events port.EventPublisher) *TxRunner {
	return &TxRunner{pool: pool, events: events}
}

// writeRetryOpts is pgcommon's documented high-throughput OLTP preset.
// Deadlock (40P01) and serialization failure (40001) retry with exponential
// backoff + jitter. Nested withPool joins (already inside a tx) do not
// retry — the outer TxRunner owns the attempt.
var writeRetryOpts = pgcommon.RetryOptions{
	MaxAttempts:    3,
	InitialWait:    10 * time.Millisecond,
	MaxWait:        500 * time.Millisecond,
	Multiplier:     2.0,
	JitterFraction: 0.25,
}

// RunInTx runs fn inside a transaction, injects the event publisher into
// the ctx (tx is attached via WithTx so Enqueue reads it from context), and
// maps low-level connection errors into
// domain.ErrDependencyUnavailable (503) so handlers get a consistent 5xx
// shape. SQL-level errors (unique violation, FK, check) bubble up
// unchanged for service-layer classification. Contended writes retry via
// pgcommon.RunInTxWithRetryOpts on deadlock / serialization failure.
func (r *TxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return wrapConnErr(pgcommon.RunInTxWithRetryOpts(ctx, r.pool, pgx.TxOptions{}, writeRetryOpts, func(ctx context.Context, tx pgx.Tx) error {
		txCtx := WithTx(ctx, tx)
		if r.events != nil {
			txCtx = port.WithEventPublisher(txCtx, r.events)
		}
		return fn(txCtx)
	}))
}

// WithTx re-exports port.WithTx for existing call sites in this package.
func WithTx(ctx context.Context, tx pgx.Tx) context.Context {
	return port.WithTx(ctx, tx)
}

// TxFromContext re-exports port.TxFromContext for existing call sites in
// this package's tests. New code should call port.TxFromContext directly.
func TxFromContext(ctx context.Context) (pgx.Tx, bool) {
	return port.TxFromContext(ctx)
}

// withPool runs fn inside a transaction, joining an existing one if present
// in ctx. Used by repository helpers so a read outside a service tx still
// binds RLS via pgcommon.RunInTx's checkout hook.
func withPool(ctx context.Context, pool *pgcommon.Pool, fn func(pgx.Tx) error) error {
	if tx, ok := TxFromContext(ctx); ok {
		return wrapConnErr(fn(tx))
	}
	return wrapConnErr(pgcommon.RunInTx(ctx, pool, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		return fn(tx)
	}))
}

// wrapConnErr converts non-protocol database errors into
// ErrDependencyUnavailable. SQL-protocol errors (*pgconn.PgError) that are
// not connectivity/resource classes pass through so the service layer can
// distinguish an integrity violation from a network outage.
//
// SQLSTATE class 08 (connection exception), 53 (insufficient resources),
// 57 (operator intervention) and 58 (system error) are remapped to
// domain.ErrDependencyUnavailable here so HTTP handleError never needs to
// inspect a raw *pgconn.PgError — those classes are availability failures
// (503). puddle.ErrClosedPool (surfaced by pgxpool.Pool.BeginTx/Acquire on a
// closed pool — pgcommon's own equivalent sentinel is unexported outside
// that module, so puddle's is the one this package can actually check) is
// the other positively-identifiable connectivity failure.
//
// Everything else — including a plain Go error a caller's own RunInTx/
// withPool callback returns for its own business reasons — passes through
// completely unchanged. Defaulting unrecognized errors to
// ErrDependencyUnavailable (as this used to) silently discarded the
// caller's real error under a misleading "database unavailable" 503 —
// the bug fixed in iam-realm-provisioner / iam-org-membership.
func wrapConnErr(err error) error {
	if err == nil {
		return nil
	}
	var de *domain.DomainError
	if errors.As(err, &de) {
		return err
	}
	if pgcommon.IsConnectionException(err) || pgcommon.IsInsufficientResources(err) || isOperatorOrSystemErrorSQLState(err) || isClosedPool(err) {
		return domain.NewError(domain.ErrDependencyUnavailable, "database unavailable")
	}
	return err
}

// isOperatorOrSystemErrorSQLState reports whether err is a Postgres error
// in SQLSTATE class 57 or 58. pgcommon v1.3.0 has dedicated helpers for
// 08/53 but not these two; we classify via the pgconn Error() text
// ("… (SQLSTATE 57P01)") so callers never import pgconn.
func isOperatorOrSystemErrorSQLState(err error) bool {
	if !pgcommon.IsPgError(err) {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "SQLSTATE 57") || strings.Contains(msg, "SQLSTATE 58")
}

// isNoRows reports whether err is the pgx "no rows" sentinel.
//
// pgcommon v1.3.0 does not re-export pgx.ErrNoRows, so this thin wrapper
// lives here to keep the pgx import confined to the postgres adapter package.
// No code outside internal/adapter/outbound/postgres/ should import pgx
// directly; call sites within this package use isNoRows instead of
// errors.Is(err, pgx.ErrNoRows) so the pgx dependency boundary is visible
// in one place.
func isNoRows(err error) bool {
	return errors.Is(err, pgx.ErrNoRows)
}

// isClosedPool reports whether err is the puddle "closed pool" sentinel.
//
// puddle.ErrClosedPool is surfaced by pgcommon's Pool when Acquire/BeginTx
// is called after the pool has been closed (e.g. during graceful shutdown
// or after a test teardown). pgcommon v1.3.0 does not expose a public
// IsClosedPool helper, so this wrapper keeps the puddle import isolated to
// this file. puddle/v2 is a direct module dependency (go.mod, without
// //indirect) because pgcommon's pool management exposes it at the package
// boundary via the sentinel error.
func isClosedPool(err error) bool {
	return errors.Is(err, puddle.ErrClosedPool)
}
