package postgres

import (
	"context"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/jackc/pgx/v5"
)

// ProcessedEventsRepository implements port.ProcessedEventsStore against the
// processed_events table (created by migration 000001). event_id is stored
// as text, not uuid — matching every other IAM consumer's ledger shape.
//
// This table is a LOCAL consumer dedup ledger following the pattern documented
// in platform-events pkg/events: use Envelope.ID (UUID v7) as the idempotency
// key, implemented as INSERT ON CONFLICT DO NOTHING. platform-events v1.4.0
// has no API for this table; its lifecycle is owned entirely by this service.
// The outbox_events table (transactional outbox) is managed exclusively by
// platform-events' outbox.Enqueue and outbox.Runner — never touched here.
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

// MarkProcessedInTx records eventID as processed for consumer inside the
// caller-supplied pgx.Tx. This is NOT part of port.ProcessedEventsStore — it
// is an adapter-internal helper exposed for the postgres integration test suite
// (test/postgres/processed_events_repository_test.go) so that tests can verify
// error propagation from a cancelled context against an already-open tx.
// Production callers must use MarkProcessed (context-driven, joins ambient tx
// via withPool).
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
