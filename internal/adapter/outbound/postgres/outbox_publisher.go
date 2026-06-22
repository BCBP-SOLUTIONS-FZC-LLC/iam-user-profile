package postgres

import (
	"context"
	"encoding/json"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/outbox"
	"github.com/jackc/pgx/v5"
)

// OutboxPublisher enqueues domain events into the transactional outbox within
// the caller's active transaction.
type OutboxPublisher struct {
	source string
}

func NewOutboxPublisher(source string) *OutboxPublisher {
	return &OutboxPublisher{source: source}
}

func (p *OutboxPublisher) Enqueue(ctx context.Context, tx pgx.Tx, event *domain.DomainEvent) error {
	payload, err := json.Marshal(event.Payload)
	if err != nil {
		return err
	}

	env := events.NewEnvelope(
		event.Type,
		p.source,
		json.RawMessage(payload),
		events.WithTenantID(event.TenantID.String()),
		events.WithSchemaVersion("1"),
		events.WithSubject(event.Subject),
		events.WithActor(event.Actor),
	)
	return outbox.Enqueue(ctx, tx, env)
}
