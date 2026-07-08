package eventbus

import (
	"context"
	"encoding/json"
	"fmt"

	"go.opentelemetry.io/otel/trace"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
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
	raw, err := json.Marshal(event.Data)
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
		events.WithSchemaVersion("1"),
	}
	// Echo the Glue schema version UUID as SchemaID so the JSON body carries the
	// same registry pointer already present in the 18-byte Glue wire-format header.
	// SchemaID is the technical registry pointer (UUID); SchemaVersion ("1") is the
	// human-readable semantic version consumers use to gate business logic.
	// Both are omitted for NoopCodec (dev/test) — schemaVersionID is empty.
	if schemaVersionID != "" {
		opts = append(opts, events.WithSchemaID(schemaVersionID))
	}
	// Populate ip_address and user_agent for user-initiated events only.
	// helpers.ipAddressFromContext / userAgentFromContext return "" for
	// iam-system callers and background workers (LLD §7.3 population rule).
	if event.IPAddress != "" {
		opts = append(opts, events.WithIPAddress(event.IPAddress))
	}
	if event.UserAgent != "" {
		opts = append(opts, events.WithUserAgent(event.UserAgent))
	}
	// Propagate OTel trace and span IDs from the calling request context.
	// trace_id links this event to the originating request across all services.
	// correlation_id (= OTel span ID) identifies the specific handler span that
	// produced the event — consumers can use it to correlate all events emitted
	// within the same request span without parsing the full trace.
	if spanCtx := trace.SpanFromContext(ctx).SpanContext(); spanCtx.IsValid() {
		opts = append(opts, events.WithTraceID(spanCtx.TraceID().String()))
		opts = append(opts, events.WithCorrelationID(spanCtx.SpanID().String()))
	}
	env := events.NewEnvelope(event.Type, p.source, json.RawMessage(encoded), opts...)
	return insertEnvelope(ctx, tx, env)
}

// insertEnvelope writes the envelope to outbox_events using json.RawMessage for the
// JSONB payload parameter. platform-events/outbox.Enqueue passes the marshalled bytes
// as []byte, which pgx encodes as bytea hex (\x...) in simple-protocol mode (required
// for PgBouncer transaction pooling). Bytea hex is not valid JSONB. Passing
// json.RawMessage causes pgx to use the JSON text encoder regardless of protocol,
// so the insert works with both direct Postgres and PgBouncer connections.
func insertEnvelope(ctx context.Context, tx pgx.Tx, env events.Envelope[json.RawMessage]) error {
	// json.Marshal on events.Envelope[json.RawMessage] never returns error:
	// all fields are string/UUID/time.Time/json.RawMessage — all are serialisable.
	b, _ := json.Marshal(env)
	const maxEnvelopeBytes = 240 * 1024
	if len(b) > maxEnvelopeBytes {
		return fmt.Errorf("outbox: envelope is %d bytes — exceeds SNS limit (%d bytes); reduce payload size", len(b), maxEnvelopeBytes)
	}
	var err error
	_, err = tx.Exec(ctx, `
		INSERT INTO outbox_events
			(id, event_type, payload, tenant_id, trace_id, created_at, scheduled_at)
		VALUES ($1, $2, $3, $4, $5, NOW(), NOW())
	`,
		env.ID,
		env.Type,
		json.RawMessage(b),
		env.TenantID,
		env.TraceID,
	)
	return err
}
