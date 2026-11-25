package postgres

import (
	"context"
	"errors"
	"net"
	"os"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/txcontext"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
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
//
// PG_STATEMENT_TIMEOUT / PG_LOCK_TIMEOUT are not part of the DSN:
// ConfigFromEnv reads them into Config.StatementTimeout / LockTimeout and
// pgcommon applies them per transaction (SET LOCAL), which — unlike a DSN
// startup option — holds behind PgBouncer transaction pooling.
func DSNFromEnv() string {
	cfg, _ := pgcommon.ConfigFromEnv()
	return cfg.DSN
}

// SystemPoolName is the pool metric label of the BYPASSRLS system pool, so
// its platform_db_* series stay separate from the app pool's ("default").
const SystemPoolName = "system"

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
// Pool sizing, lifetimes, SlowQueryThreshold and Statement/LockTimeout are
// copied from ConfigFromEnv so sysPool and the app pool share one
// env-driven source of truth. PoolName is always SystemPoolName. Tracer is
// left unset — call sites wire gincommon.NewSpanTracer so db.query spans
// export through gincommon's TracerProvider.
func SystemPoolConfig(dsn string, log port.Logger) pgcommon.Config {
	cfg, _ := pgcommon.ConfigFromEnv()
	cfg.DSN = dsn
	cfg.PoolName = SystemPoolName
	cfg.GUCProvider = nil
	cfg.PGBouncerMode = true
	// ConfigFromEnv chose its MinConns default (2) for the PG_BOUNCER_MODE
	// it read, before PgBouncer mode was forced on here. Unless PG_MIN_CONNS
	// was set deliberately, zero it so NewPool applies the PgBouncer default
	// (0 — let PgBouncer manage backends) instead of pinning 2 idle
	// connections per replica through the pooler.
	if _, set := os.LookupEnv("PG_MIN_CONNS"); !set {
		cfg.MinConns = 0
	}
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

// MigrationDSNFromEnv returns the DSN for schema migrations:
// MIGRATION_DATABASE_URL when set, else the app DSN (pgcommon's own
// MigrationDSNFromEnv). Migrations MUST bypass PgBouncer because the
// migration runner uses pg_advisory_lock, which is session-scoped and
// breaks under transaction pooling, so MIGRATION_DATABASE_URL must be set
// whenever PG_BOUNCER_MODE is on (validateRequiredEnv). No statement timeout
// is applied: long DDL and the advisory-lock wait must not be cut short.
func MigrationDSNFromEnv() string {
	return pgcommon.MigrationDSNFromEnv()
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
	return wrapConnErr(pgcommon.RunInTxWithRetryOpts(ctx, r.pool, pgcommon.TxOptions{}, writeRetryOpts, func(ctx context.Context, tx pgcommon.Tx) error {
		txCtx := txcontext.WithTx(ctx, tx)
		if r.events != nil {
			txCtx = port.WithEventPublisher(txCtx, r.events)
		}
		return fn(txCtx)
	}))
}

// WithTx stores tx in ctx via pkg/txcontext so repository helpers and
// EventPublisher.Enqueue join the same pgcommon transaction.
func WithTx(ctx context.Context, tx pgcommon.Tx) context.Context {
	return txcontext.WithTx(ctx, tx)
}

// TxFromContext retrieves the active pgcommon.Tx set by WithTx, if any.
func TxFromContext(ctx context.Context) (pgcommon.Tx, bool) {
	return txcontext.TxFromContext(ctx)
}

// withPool runs fn inside a transaction, joining an existing one if present
// in ctx. Used by repository helpers so a read outside a service tx still
// binds RLS via pgcommon.RunInTx's checkout hook.
func withPool(ctx context.Context, pool *pgcommon.Pool, fn func(pgcommon.Tx) error) error {
	if tx, ok := txcontext.TxFromContext(ctx); ok {
		return wrapConnErr(fn(tx))
	}
	return wrapConnErr(pgcommon.RunInTx(ctx, pool, pgcommon.TxOptions{}, func(ctx context.Context, tx pgcommon.Tx) error {
		return fn(tx)
	}))
}

// wrapConnErr converts database availability failures into
// ErrDependencyUnavailable. SQL-protocol errors (*pgconn.PgError) that are
// not availability classes pass through so the service layer can
// distinguish an integrity violation from a network outage.
//
// The classification is platform-pgcommon's: SQLSTATE class 08 (connection
// exception), 53 (insufficient resources), 57 (operator intervention, plus
// 57014 query_canceled — a statement_timeout here is still surfaced as a
// 503, as before), 55P03 lock_not_available (PG_LOCK_TIMEOUT expired — the
// same "database too slow right now" class) and 58 (system error), and a closed pool
// (pgcommon.IsPoolClosed — pgcommon's own sentinel or pgxpool's), so HTTP
// handleError never needs to inspect a raw *pgconn.PgError.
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
	if isDBUnavailable(err) {
		return domain.NewError(domain.ErrDependencyUnavailable, "database unavailable")
	}
	return err
}

// isDBUnavailable reports whether err is a database availability failure.
func isDBUnavailable(err error) bool {
	return pgcommon.IsConnectionException(err) || pgcommon.IsInsufficientResources(err) ||
		pgcommon.IsOperatorIntervention(err) || pgcommon.IsQueryCanceled(err) || pgcommon.IsLockNotAvailable(err) ||
		pgcommon.IsSystemError(err) || pgcommon.IsPoolClosed(err) || isNetworkError(err)
}

// isNetworkError reports a network-level failure reaching Postgres/PgBouncer,
// e.g. a refused or unreachable connection. pgx reports it as a
// *pgconn.ConnectError wrapping a *net.OpError; it carries no SQLSTATE, so the
// pgcommon class checks above miss it (GAP-6: it surfaced as a 500). Detected
// via the stdlib type so this package needs no direct pgx import.
func isNetworkError(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr)
}

// isNoRows reports whether err is the pgx "no rows" sentinel.
// pgcommon.ErrNoRows aliases pgx.ErrNoRows so this package needs no pgx import.
func isNoRows(err error) bool {
	return errors.Is(err, pgcommon.ErrNoRows)
}

// RolePosture is how the role a pool connects as relates to row-level
// security: a superuser or BYPASSRLS role is not subject to the tenant
// policies (FORCE ROW LEVEL SECURITY does not apply to them).
type RolePosture struct {
	Role      string
	Superuser bool
	BypassRLS bool
	// CanWrite: UPDATE on users and rls_violation_log, which every system
	// pool writer needs. True before the first migration creates them.
	CanWrite bool
}

// BypassesRLS reports whether queries on this role skip the RLS policies.
func (p RolePosture) BypassesRLS() bool { return p.Superuser || p.BypassRLS }

// PoolRolePosture reads the attributes of the role pool connects as. The
// app pool must NOT bypass RLS (tenant isolation would rest on application
// code alone); the system pool MUST (its cross-tenant sweeps would otherwise
// see zero rows). cmd/server and cmd/reconciler check both at startup.
func PoolRolePosture(ctx context.Context, pool *pgcommon.Pool) (RolePosture, error) {
	var p RolePosture
	err := wrapConnErr(pgcommon.RunInTx(ctx, pool, pgcommon.TxOptions{AccessMode: "READ ONLY"}, func(ctx context.Context, tx pgcommon.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT current_user, rolsuper, rolbypassrls,
			        CASE WHEN to_regclass('public.users') IS NULL THEN true
			             ELSE has_table_privilege('public.users', 'UPDATE') END
			    AND CASE WHEN to_regclass('public.rls_violation_log') IS NULL THEN true
			             ELSE has_table_privilege('public.rls_violation_log', 'UPDATE') END
			 FROM pg_roles WHERE rolname = current_user`,
		).Scan(&p.Role, &p.Superuser, &p.BypassRLS, &p.CanWrite)
	}))
	return p, err
}
