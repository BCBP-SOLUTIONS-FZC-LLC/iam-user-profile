package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
	"github.com/jackc/pgx/v5"
)

// ProcessedEventsRepository implements port.IdempotencyStore against the
// processed_events table (created by migration 000001). event_id is stored
// as text, not uuid — matching every other IAM consumer's ledger shape.
type ProcessedEventsRepository struct {
	pool *pgcommon.Pool
}

var _ port.IdempotencyStore = (*ProcessedEventsRepository)(nil)

// NewProcessedEventsRepository builds a ProcessedEventsRepository.
func NewProcessedEventsRepository(pool *pgcommon.Pool) *ProcessedEventsRepository {
	return &ProcessedEventsRepository{pool: pool}
}

// IsProcessed reports whether eventID has already been recorded as
// successfully processed by consumer.
func (r *ProcessedEventsRepository) IsProcessed(ctx context.Context, consumer, eventID string) (bool, error) {
	var exists bool
	err := withPool(ctx, r.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM processed_events WHERE event_id = $1 AND consumer = $2)`,
			eventID, consumer,
		).Scan(&exists)
	})
	if err != nil {
		return false, fmt.Errorf("check processed_events: %w", err)
	}
	return exists, nil
}

// MarkProcessed records eventID as processed by consumer. It goes through
// withPool, so when the caller is already inside a TxRunner.RunInTx block
// the dedup insert joins that transaction.
func (r *ProcessedEventsRepository) MarkProcessed(ctx context.Context, consumer, eventID string) error {
	return withPool(ctx, r.pool, func(tx pgx.Tx) error {
		return r.MarkProcessedInTx(ctx, tx, consumer, eventID)
	})
}

// MarkProcessedInTx records eventID as processed by consumer inside tx.
func (r *ProcessedEventsRepository) MarkProcessedInTx(ctx context.Context, tx pgx.Tx, consumer, eventID string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO processed_events (event_id, consumer, processed_at)
		VALUES ($1, $2, now())
		ON CONFLICT (event_id, consumer) DO NOTHING`,
		eventID, consumer,
	)
	if err != nil {
		return fmt.Errorf("mark processed_events: %w", err)
	}
	return nil
}

// CleanupExpired deletes rows older than olderThan in LIMIT batches
// (DefaultHousekeepingBatchLimit). Default TTL must be strictly greater
// than the 7-day SQS main-queue lifetime (PE-1).
func (r *ProcessedEventsRepository) CleanupExpired(ctx context.Context, olderThan time.Duration) (int64, error) {
	cutoff := time.Now().UTC().Add(-olderThan)
	var total int64
	for {
		var batch int64
		err := withPool(ctx, r.pool, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `
				DELETE FROM processed_events
				WHERE (event_id, consumer) IN (
					SELECT event_id, consumer FROM processed_events
					WHERE processed_at < $1
					LIMIT $2
				)`, cutoff, DefaultHousekeepingBatchLimit)
			if err != nil {
				return err
			}
			batch = tag.RowsAffected()
			return nil
		})
		if err != nil {
			return total, err
		}
		total += batch
		if batch < int64(DefaultHousekeepingBatchLimit) {
			return total, nil
		}
	}
}

// DefaultProcessedEventsConsumer is the consumer key used by the sole inbound
// SQS subscription today. Exposed for tests and metrics label consistency.
func DefaultProcessedEventsConsumer() domain.ProcessedEventsConsumer {
	return domain.ConsumerTenantLifecycle
}
