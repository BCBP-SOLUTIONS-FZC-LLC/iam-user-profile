package fixtures

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/txcontext"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
)

// OutboxPublisher is a test-only helper that enqueues domain events into the
// transactional outbox on the transaction attached to ctx (via txcontext.WithTx /
// TxRunner) WITHOUT JSON Schema validation. Production composition MUST use
// eventbus.Publisher (ValidatingCodec → outbox.Enqueue) — this helper exists
// only so integration tests can exercise the outbox path without compiling
// every eventschema asset.
//
// Superseded in production by internal/adapter/outbound/eventbus.Publisher.
type OutboxPublisher struct {
	source string
}

// NewOutboxPublisher returns an OutboxPublisher for test use.
func NewOutboxPublisher(source string) *OutboxPublisher {
	return &OutboxPublisher{source: source}
}

// Enqueue marshals the event payload and inserts it into outbox_events on the
// pgcommon transaction stored in ctx via txcontext.WithTx.
func (p *OutboxPublisher) Enqueue(ctx context.Context, event *domain.DomainEvent) error {
	tx, ok := txcontext.TxFromContext(ctx)
	if !ok {
		return errors.New("event enqueue requires an open RunInTx transaction")
	}
	payload, err := json.Marshal(event.Data)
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
