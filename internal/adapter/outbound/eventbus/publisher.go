package eventbus

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	// otel/trace is imported solely to read the active OTel span installed by
	// platform-gincommon's ObservabilityMiddlewares and populate
	// events.WithTraceID / events.WithCorrelationID on outbound envelopes.
	// platform-events v1.4.0 TraceIDFromContext reads from the *consumer*
	// handler context (envelope-injected trace ID), not from the active span,
	// so it is not a drop-in replacement for the publisher side.
	// See traceEnvelopeOpts for where this import is used.
	"go.opentelemetry.io/otel/trace"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/txcontext"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
)

// Publisher implements port.EventPublisher. It JSON-marshals the event
// payload, validates it via the configured Codec (schema validation only —
// no wire encoding), wraps it as plain JSON in an events.Envelope, and
// inserts it into outbox_events on the transaction TxRunner attached to
// ctx — atomic with the business write.
//
// Glue/wire encoding is NOT performed here. It is deferred to the SNS
// publisher (outbox runner publish path) via events.WithCodec so the
// outbox stores human-readable plain JSON for observability and replay.
type Publisher struct {
	source string
	codec  events.Codec
	log    port.Logger
}

// New builds a Publisher that stamps source on every enqueued envelope and
// validates payloads via codec.
func New(source string, codec events.Codec) *Publisher {
	return &Publisher{source: source, codec: codec}
}

// WithLogger attaches a logger for enqueue diagnostics and returns the
// publisher for chaining.
func (p *Publisher) WithLogger(log port.Logger) *Publisher {
	p.log = log
	return p
}

var _ port.EventPublisher = (*Publisher)(nil)

// Enqueue validates and writes one plain-JSON envelope into outbox_events
// on the transaction TxRunner stored in ctx. Glue encoding is deferred to
// the outbox runner's SNS publisher (WithCodec).
func (p *Publisher) Enqueue(ctx context.Context, event *domain.DomainEvent) error {
	raw, err := json.Marshal(event.Data)
	if err != nil {
		return fmt.Errorf("marshal event payload: %w", err)
	}
	if _, _, err := p.codec.Encode(ctx, event.Type, raw); err != nil {
		return fmt.Errorf("validate event %s: %w", event.Type, err)
	}
	opts := []events.EnvelopeOpt{
		events.WithTenantID(event.TenantID.String()),
		events.WithSubject(event.Subject),
		events.WithActor(event.Actor),
		events.WithSchemaVersion("1"),
	}
	if event.IPAddress != "" {
		opts = append(opts, events.WithIPAddress(event.IPAddress))
	}
	if event.UserAgent != "" {
		opts = append(opts, events.WithUserAgent(event.UserAgent))
	}
	opts = append(opts, traceEnvelopeOpts(ctx)...)
	env := events.NewEnvelope(event.Type, p.source, json.RawMessage(raw), opts...)
	tx, ok := txcontext.TxFromContext(ctx)
	if !ok {
		return errors.New("event enqueue requires an open RunInTx transaction")
	}
	// Per-user ordering: every event is about one user (Subject), and
	// consumers (AuthZ Enrichment, Workflow, Delegation) apply them
	// last-write-wins — published concurrently (OUTBOX_PUBLISH_CONCURRENCY),
	// an ooo → available pair could arrive reversed and leave them on the
	// stale state. EnqueueOrdered publishes one key's records one at a time,
	// in enqueue order. The callers enqueue after their business write to
	// that user's row inside the same tx, which holds the row lock the
	// ordering contract requires.
	if key := orderingKey(event.TenantID.String(), event.Subject); key != "" {
		err = outbox.EnqueueOrdered(ctx, tx, env, key)
	} else {
		err = outbox.Enqueue(ctx, tx, env)
	}
	if err != nil {
		if p.log != nil {
			p.log.Error("outbox.Enqueue failed", map[string]interface{}{
				"type": event.Type, "error": err.Error(),
			})
		}
		return err
	}
	if p.log != nil {
		p.log.Debug("outbox.Enqueue", map[string]interface{}{
			"type": event.Type, "event_id": env.ID,
		})
	}
	return nil
}

// traceEnvelopeOpts reads the active OTel span installed by platform-gincommon's
// ObservabilityMiddlewares and returns platform-events envelope options that
// carry the trace ID and correlation ID (span ID) so downstream services and
// the event consumer can correlate events with originating HTTP requests.
//
// This is the only place in this package where the otel/trace package is used.
// The TraceID bridges gincommon's OTel TracerProvider into platform-events'
// envelope fields; events.TraceIDFromContext is NOT used here because it reads
// from a consumer handler context (envelope-injected trace ID), which is empty
// in the HTTP-handler → service → publisher call path.
func traceEnvelopeOpts(ctx context.Context) []events.EnvelopeOpt {
	spanCtx := trace.SpanFromContext(ctx).SpanContext()
	if !spanCtx.IsValid() {
		return nil
	}
	return []events.EnvelopeOpt{
		events.WithTraceID(spanCtx.TraceID().String()),
		events.WithCorrelationID(spanCtx.SpanID().String()),
	}
}

// orderingKey is the outbox ordering key of an event about subject in tenant
// ("" — unordered — when there is no subject).
func orderingKey(tenantID, subject string) string {
	if subject == "" {
		return ""
	}
	return "user/" + tenantID + "/" + subject
}
