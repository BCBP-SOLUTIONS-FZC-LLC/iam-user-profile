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

// Validator validates an event payload against its registered JSON Schema
// before it is written to the outbox. Publisher depends on this narrow
// interface (rather than the concrete *SchemaValidator) so tests can supply
// a lightweight double without constructing real compiled schemas.
type Validator interface {
	Validate(ctx context.Context, eventType string, payload json.RawMessage) error
}

// Publisher implements port.EventPublisher. It JSON-marshals the event payload,
// validates it against its registered JSON Schema, wraps it in an
// events.Envelope, and enqueues it in the transactional outbox within the
// caller's active pgx.Tx — atomically with the business write. Wire-format
// encoding (e.g. AWS Glue Schema Registry) is not performed here — it happens
// later, at SNS-publish time, via an events.Codec configured through
// events.WithCodec (see cmd/server/main.go).
type Publisher struct {
	source    string
	validator Validator
}

// New creates a Publisher with the given source label and Validator.
func New(source string, validator Validator) *Publisher {
	return &Publisher{source: source, validator: validator}
}

func (p *Publisher) Enqueue(ctx context.Context, tx pgx.Tx, event *domain.DomainEvent) error {
	raw, err := json.Marshal(event.Data)
	if err != nil {
		return fmt.Errorf("marshal event payload: %w", err)
	}
	if err := p.validator.Validate(ctx, event.Type, raw); err != nil {
		return fmt.Errorf("validate event %s: %w", event.Type, err)
	}
	opts := []events.EnvelopeOpt{
		events.WithTenantID(event.TenantID.String()),
		events.WithSubject(event.Subject),
		events.WithActor(event.Actor),
		events.WithSchemaVersion("1"),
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
	env := events.NewEnvelope(event.Type, p.source, json.RawMessage(raw), opts...)
	return insertEnvelope(ctx, tx, env)
}

// insertEnvelope writes the envelope to outbox_events using json.RawMessage for the
// JSONB payload parameter. platform-events/outbox.Enqueue passes the marshalled bytes
// as []byte, which pgx encodes as bytea hex (\x...) in simple-protocol mode (required
// for PgBouncer transaction pooling). Bytea hex is not valid JSONB. Passing
// json.RawMessage causes pgx to use the JSON text encoder regardless of protocol,
// so the insert works with both direct Postgres and PgBouncer connections.
func insertEnvelope(ctx context.Context, tx pgx.Tx, env events.Envelope[json.RawMessage]) error {
	// json.Marshal validates env.Payload's bytes as part of encoding the
	// json.RawMessage field — a non-JSON payload (e.g. a Glue-header-prefixed
	// []byte reaching this function) makes Marshal itself fail here, before
	// any bytes reach Postgres.
	b, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("marshal envelope: %w", err)
	}
	const maxEnvelopeBytes = 240 * 1024
	if len(b) > maxEnvelopeBytes {
		return fmt.Errorf("outbox: envelope is %d bytes — exceeds SNS limit (%d bytes); reduce payload size", len(b), maxEnvelopeBytes)
	}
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
