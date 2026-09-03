package postgres

import (
	"context"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
	"github.com/jackc/pgx/v5"
)

// ProcessedEventsRepository implements port.ProcessedEventsStore against the
// processed_events table (created by migration 000001). event_id is stored
// as text, not uuid — matching every other IAM consumer's ledger shape.
type ProcessedEventsRepository struct {
	pool *pgcommon.Pool
}

var _ port.ProcessedEventsStore = (*ProcessedEventsRepository)(nil)

// NewProcessedEventsRepository builds a ProcessedEventsRepository.
func NewProcessedEventsRepository(pool *pgcommon.Pool) *ProcessedEventsRepository {
	return &ProcessedEventsRepository{pool: pool}
}

// IsProcessed reports whether eventID has already been recorded as
// processed for consumer. A standalone read outside any caller transaction
// — matching iam-realm-provisioner's ProcessedEventsRepository.IsProcessed.
func (r *ProcessedEventsRepository) IsProcessed(ctx context.Context, consumer domain.ProcessedEventsConsumer, eventID string) (bool, error) {
	var exists bool
	err := withPool(ctx, r.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM processed_events WHERE event_id = $1 AND consumer = $2)`,
			eventID, string(consumer),
		).Scan(&exists)
	})
	if err != nil {
		return false, fmt.Errorf("check processed_events: %w", err)
	}
	return exists, nil
}

// MarkProcessed records eventID as processed for consumer, idempotently.
// It goes through withPool, so when the caller is already inside a
// TxRunner.RunInTx block the dedup insert joins that transaction.
func (r *ProcessedEventsRepository) MarkProcessed(ctx context.Context, consumer domain.ProcessedEventsConsumer, eventID string) error {
	return withPool(ctx, r.pool, func(tx pgx.Tx) error {
		return r.MarkProcessedInTx(ctx, tx, consumer, eventID)
	})
}

// MarkProcessedInTx records eventID as processed for consumer inside tx.
func (r *ProcessedEventsRepository) MarkProcessedInTx(ctx context.Context, tx pgx.Tx, consumer domain.ProcessedEventsConsumer, eventID string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO processed_events (event_id, consumer, processed_at)
		VALUES ($1, $2, now())
		ON CONFLICT (event_id, consumer) DO NOTHING`,
		eventID, string(consumer),
	)
	if err != nil {
		return fmt.Errorf("mark processed_events: %w", err)
	}
	return nil
}

// DefaultProcessedEventsConsumer is the consumer key used by the sole inbound
// SQS subscription today. Exposed for tests and metrics label consistency.
func DefaultProcessedEventsConsumer() domain.ProcessedEventsConsumer {
	return domain.ConsumerTenantLifecycle
}
