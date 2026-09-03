package eventbus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"go.opentelemetry.io/otel/trace"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/outbox"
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
	log       Logger // optional — see WithLogger
}

// New creates a Publisher with the given source label and Validator.
func New(source string, validator Validator) *Publisher {
	return &Publisher{source: source, validator: validator}
}

// WithLogger routes per-enqueue debug/error traces through the shared
// gincommon-backed sink instead of leaving them silent.
func (p *Publisher) WithLogger(log Logger) *Publisher {
	p.log = log
	return p
}

func (p *Publisher) Enqueue(ctx context.Context, event *domain.DomainEvent) error {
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
	if p.log != nil {
		if envBytes, err := json.Marshal(env); err == nil {
			p.log.Debug("outbox.Enqueue", map[string]interface{}{"type": event.Type, "envelope": string(envBytes)})
		}
	}
	tx, ok := pgadapter.TxFromContext(ctx)
	if !ok {
		return errors.New("event enqueue requires an open RunInTx transaction")
	}
	if err := outbox.Enqueue(ctx, tx, env); err != nil {
		if p.log != nil {
			p.log.Error("outbox.Enqueue failed", map[string]interface{}{
				"type":  event.Type,
				"error": err.Error(),
			})
		}
		return err
	}
	return nil
}
