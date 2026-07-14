package postgres

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// DSNFromEnv builds a PostgreSQL connection URL for the application pool.
// When PG_BOUNCER_MODE=true this should point at PgBouncer (typically port 5433).
// URL format is required because the migration runner (pgmigrate.Runner) calls
// url.Parse on the DSN after prepending "pgx5://"; a keyword/value DSN would
// produce invalid URL escapes (%20 for spaces) and fail at startup.
func DSNFromEnv() string {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		return dsn
	}
	host := envOrDB("PG_HOST", "localhost")
	port := envOrDB("PG_PORT", "5432")
	user := os.Getenv("PG_USER")
	pass := os.Getenv("PG_PASSWORD")
	dbname := envOrDB("PG_DBNAME", "user_profile")
	sslmode := envOrDB("PG_SSLMODE", "require")
	// url.PathEscape encodes special chars (@ : / ?) in user/pass so that
	// passwords containing those chars don't break the URL structure.
	dsn := fmt.Sprintf("postgres://%s:%s@%s:%s/%s?sslmode=%s",
		url.PathEscape(user), url.PathEscape(pass), host, port, dbname, sslmode)

	// Apply a server-side statement timeout so hung queries release pool
	// connections instead of holding them for the full 30 s HTTP deadline.
	// PG_STATEMENT_TIMEOUT accepts a Go duration string (e.g. "5s", "500ms").
	// Ignored when DATABASE_URL is used — set options there instead.
	if t := os.Getenv("PG_STATEMENT_TIMEOUT"); t != "" {
		if d, err := time.ParseDuration(t); err == nil && d > 0 {
			// PostgreSQL expects milliseconds as an integer.
			dsn += fmt.Sprintf("&options=-c%%20statement_timeout%%3D%d", d.Milliseconds())
		}
	}
	return dsn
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
		return dsn
	}
	return DSNFromEnv()
}

func envOrDB(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// TxRunner wraps pgcommon.Pool to implement service.TxRunner.
// When a port.EventPublisher is provided it is injected into the transaction
// context so services can call port.EventPublisherFromContext(txCtx).
type TxRunner struct {
	pool   *pgcommon.Pool
	events port.EventPublisher
}

func NewTxRunner(pool *pgcommon.Pool, events port.EventPublisher) *TxRunner {
	return &TxRunner{pool: pool, events: events}
}

func (r *TxRunner) RunInTx(ctx context.Context, fn func(ctx context.Context) error) error {
	return wrapConnErr(pgcommon.RunInTx(ctx, r.pool, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		txCtx := withTx(ctx, tx)
		if r.events != nil {
			// Inject a ContextEventPublisher that uses the active transaction so
			// services can enqueue events atomically without importing this package.
			txCtx = port.WithEventPublisher(txCtx, &txBoundPublisher{pub: r.events, tx: tx})
		}
		return fn(txCtx)
	}))
}

// txBoundPublisher adapts port.EventPublisher (requires pgx.Tx) to
// port.ContextEventPublisher (used by service layer via context lookup).
type txBoundPublisher struct {
	pub port.EventPublisher
	tx  pgx.Tx
}

func (p *txBoundPublisher) EnqueueCtx(ctx context.Context, event *domain.DomainEvent) error {
	return p.pub.Enqueue(ctx, p.tx, event)
}

// txKey stores an active pgx.Tx in context so repository methods can join it.
type txKey struct{}

func withTx(ctx context.Context, tx pgx.Tx) context.Context {
	return context.WithValue(ctx, txKey{}, tx)
}

func TxFromContext(ctx context.Context) (pgx.Tx, bool) {
	tx, ok := ctx.Value(txKey{}).(pgx.Tx)
	return tx, ok
}

// withPool runs fn inside a transaction, joining an existing one if present in ctx.
func withPool(ctx context.Context, pool *pgcommon.Pool, fn func(pgx.Tx) error) error {
	if tx, ok := TxFromContext(ctx); ok {
		return wrapConnErr(fn(tx))
	}
	return wrapConnErr(pgcommon.RunInTx(ctx, pool, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		return fn(tx)
	}))
}

// wrapConnErr converts non-protocol database errors to dependency_unavailable.
// Errors that reach this function without a *pgconn.PgError wrapper are connectivity
// failures (network unreachable, pool exhausted, TLS handshake) rather than SQL errors
// returned by the server, so 503 is the correct HTTP classification for callers.
func wrapConnErr(err error) error {
	if err == nil {
		return nil
	}
	var de *domain.DomainError
	if errors.As(err, &de) {
		return err
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return err // server responded with a SQL error — not a connectivity failure
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err // request-level cancellation, not a dependency outage
	}
	return domain.NewError(domain.ErrDependencyUnavailable, "database unavailable")
}
