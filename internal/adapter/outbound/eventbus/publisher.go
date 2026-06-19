package eventbus

import (
	"context"
	"encoding/json"
	"fmt"

	"go.opentelemetry.io/otel/trace"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/outbox"
	"github.com/jackc/pgx/v5"
)

// Publisher implements port.EventPublisher. It JSON-marshals the event payload,
// encodes it with the configured Codec (Glue wire format in production, noop in dev),
// wraps it in an events.Envelope, and enqueues it in the transactional outbox
// within the caller's active pgx.Tx — atomically with the business write.
type Publisher struct {
	source string
	codec  Codec
}

// New creates a Publisher with the given source label and Codec.
func New(source string, codec Codec) *Publisher {
	return &Publisher{source: source, codec: codec}
}

func (p *Publisher) Enqueue(ctx context.Context, tx pgx.Tx, event *domain.DomainEvent) error {
	raw, err := json.Marshal(event.Payload)
	if err != nil {
		return fmt.Errorf("marshal event payload: %w", err)
	}
	encoded, schemaVersionID, err := p.codec.Encode(ctx, event.Type, raw)
	if err != nil {
		return fmt.Errorf("encode event %s: %w", event.Type, err)
	}
	opts := []events.EnvelopeOpt{
		events.WithTenantID(event.TenantID.String()),
		events.WithSubject(event.Subject),
		events.WithActor(event.Actor),
	}
	// Echo the Glue schema version UUID into the envelope so the JSON body carries
	// the same version identifier already present in the 18-byte wire-format header.
	// Empty for NoopCodec (dev/test) — schema_version is omitted from the envelope.
	if schemaVersionID != "" {
		opts = append(opts, events.WithSchemaVersion(schemaVersionID))
	}
	// Propagate the OTel trace ID from the calling request context so the event
	// can be correlated with the originating HTTP span in distributed traces.
	if spanCtx := trace.SpanFromContext(ctx).SpanContext(); spanCtx.IsValid() {
		opts = append(opts, events.WithTraceID(spanCtx.TraceID().String()))
	}
	env := events.NewEnvelope(event.Type, p.source, json.RawMessage(encoded), opts...)
	return outbox.Enqueue(ctx, tx, env)
}
