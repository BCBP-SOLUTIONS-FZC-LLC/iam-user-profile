package postgres

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
)

// consumerName identifies this service's one inbound SQS consumer in
// processed_events' composite (event_id, consumer) key. Hardcoded, not a
// constructor parameter, because this service has exactly one consumer
// today — adding a second is exactly the case the composite key (rather
// than a bare UNIQUE(event_id)) exists to support without a schema change.
const consumerName = "user_event_consumer"

// ProcessedEventsRepository implements port.IdempotencyStore against the
// processed_events table (created by migration 000001, indexed by 000002 —
// pre-dates this repository; see MaintenanceSweeper.CleanOldRows, which
// already prunes it). event_id is stored as text, not uuid: this table
// predates this repository and its column shape matches every other IAM
// consumer's own processed_events table.
type ProcessedEventsRepository struct {
	pool *pgcommon.Pool
}

var _ port.IdempotencyStore = (*ProcessedEventsRepository)(nil)

// NewProcessedEventsRepository builds a ProcessedEventsRepository.
func NewProcessedEventsRepository(pool *pgcommon.Pool) *ProcessedEventsRepository {
	return &ProcessedEventsRepository{pool: pool}
}

// IsProcessed reports whether eventID has already been recorded as
// successfully processed by this consumer.
func (r *ProcessedEventsRepository) IsProcessed(ctx context.Context, eventID uuid.UUID) (bool, error) {
	var exists bool
	err := withPool(ctx, r.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM processed_events WHERE event_id = $1 AND consumer = $2)`,
			eventID.String(), consumerName,
		).Scan(&exists)
	})
	if err != nil {
		return false, fmt.Errorf("check processed_events: %w", err)
	}
	return exists, nil
}

// MarkProcessed records eventID as successfully processed by this
// consumer. It is safe to call more than once for the same eventID: a
// concurrent duplicate insert is silently ignored via ON CONFLICT DO
// NOTHING against the (event_id, consumer) primary key.
func (r *ProcessedEventsRepository) MarkProcessed(ctx context.Context, eventID uuid.UUID) error {
	err := withPool(ctx, r.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO processed_events (event_id, consumer, processed_at)
			VALUES ($1, $2, now())
			ON CONFLICT (event_id, consumer) DO NOTHING`,
			eventID.String(), consumerName,
		)
		return err
	})
	if err != nil {
		return fmt.Errorf("mark processed_events: %w", err)
	}
	return nil
}
