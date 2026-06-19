package postgres

import (
	"context"
	"fmt"
	"os"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
	"github.com/jackc/pgx/v5"
)

// DSNFromEnv builds a PostgreSQL DSN from environment variables.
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
	return fmt.Sprintf("host=%s port=%s user=%s password=%s dbname=%s sslmode=%s",
		host, port, user, pass, dbname, sslmode)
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
	return pgcommon.RunInTx(ctx, r.pool, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		txCtx := withTx(ctx, tx)
		if r.events != nil {
			// Inject a ContextEventPublisher that uses the active transaction so
			// services can enqueue events atomically without importing this package.
			txCtx = port.WithEventPublisher(txCtx, &txBoundPublisher{pub: r.events, tx: tx})
		}
		return fn(txCtx)
	})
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
		return fn(tx)
	}
	return pgcommon.RunInTx(ctx, pool, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		return fn(tx)
	})
}
