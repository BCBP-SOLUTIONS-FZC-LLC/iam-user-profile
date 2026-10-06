package consumer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
)

// Consumer dedup (IDEMP-2 / PE-1) is platform-events' inbox: every handler is
// wrapped in inbox.Handler over an inbox.Store (one per consumer name, sharing
// the processed_events table). inbox.Handler checks the ledger, runs the
// handler, and records the envelope ID only after the handler returns nil —
// the check-then-act, mark-last pattern both handlers rely on. ScrubTenant and
// ClearDelegatePointer run their own transactions (ScrubTenant also deletes S3
// objects), so there is no single local projection for Store.Process to make
// atomic with the claim; a crash between the handler and the record replays
// the handler, which is idempotent.
//
// The consumer-lifecycle metrics (platform_messages_received/processed/
// failed_total, in-flight, processing duration) are recorded by platform-events'
// SQS consumer per message; a duplicate is counted by the inbox in
// platform_duplicate_messages_total{queue,event_type}.

// countingLedger keeps the Tier 3 iam_user_profile_processed_events_duplicates_total
// counter — this repo's authoritative duplicate signal until the Tier 1
// platform_duplicate_messages_total (Proposed) is ratified — on top of the
// inbox ledger.
type countingLedger struct {
	inbox.Ledger
}

// IsProcessed implements inbox.Ledger.
func (l countingLedger) IsProcessed(ctx context.Context, eventID uuid.UUID) (bool, error) {
	seen, err := l.Ledger.IsProcessed(ctx, eventID)
	if err == nil && seen && metrics.ProcessedEventsDuplicates != nil {
		metrics.ProcessedEventsDuplicates.WithLabelValues(l.Consumer()).Inc()
	}
	return seen, err
}

// withDedup wraps h in the inbox. A malformed or missing envelope ID is
// returned as an error by inbox.Handler, so the message is retried and then
// dead-lettered (WithDLQForwarding past SQS_MAX_RECEIVE_COUNT, or the queue's
// RedrivePolicy) rather than processed without a dedup key.
func withDedup(ledger inbox.Ledger, h events.Handler) events.Handler {
	return inbox.Handler(countingLedger{Ledger: ledger}, h)
}

// unknownTypeLabels caps the event_type label of UnknownEventAcknowledged.
// The value comes from the message, so a misrouted or hostile producer could
// otherwise mint a new time series per message. The first
// maxUnknownTypeLabels distinct well-formed types keep their name (enough to
// see which new event types are arriving); the rest are counted as "other",
// and the log line always carries the real type.
var unknownTypeLabels sync.Map

const maxUnknownTypeLabels = 20

var unknownTypeLabelCount atomic.Int32

func unknownTypeLabel(eventType string) string {
	if _, ok := unknownTypeLabels.Load(eventType); ok {
		return eventType
	}
	if !wellFormedEventType(eventType) || unknownTypeLabelCount.Load() >= maxUnknownTypeLabels {
		return "other"
	}
	if _, loaded := unknownTypeLabels.LoadOrStore(eventType, struct{}{}); !loaded {
		unknownTypeLabelCount.Add(1)
	}
	return eventType
}

// wellFormedEventType accepts PascalCase / dotted names up to 64 characters.
func wellFormedEventType(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, r := range s {
		switch {
		case r == '.', r == '_', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		default:
			return false
		}
	}
	return true
}

// ackUnknown is the forward-compat path: an event type with no wired
// handler is logged and counted, then returned as handled so the inbox
// records it and redelivery does not storm the same unknown type.
func ackUnknown(log port.Logger, consumer domain.ProcessedEventsConsumer, env events.Envelope[json.RawMessage]) error {
	if metrics.UnknownEventAcknowledged != nil {
		metrics.UnknownEventAcknowledged.WithLabelValues(string(consumer), unknownTypeLabel(env.Type)).Inc()
	}
	log.Info("unknown event type — silently acknowledging", map[string]interface{}{
		"event_type": env.Type, "event_id": env.ID, "consumer": string(consumer),
	})
	return nil
}

// rejectPermanent handles a message that can never succeed (a malformed
// tenant_id, an undecodable or contract-violating payload): it forwards the
// original transport message — body and attributes unchanged, so a redrive
// after the fix replays it as-is — to the queue's DLQ under reason, and
// returns nil. platform-events counts the forward in
// platform_dlq_messages_total (IAMUserProfileInboundDeadLettered alerts on
// it), and the inbox does not record a dead-lettered message, so the redrive
// is processed. Acking it silently instead would drop a tenant scrub or a
// pointer clear with only a log line.
//
// Without a DLQ publisher (dev/tests) or a source message, it logs and acks,
// the previous behaviour. A failed DLQ send returns the error, so SQS
// redelivers and the consumer's own SQS_MAX_RECEIVE_COUNT forwarding remains
// the backstop.
func rejectPermanent(ctx context.Context, dlq events.DLQPublisher, log port.Logger, env events.Envelope[json.RawMessage], reason, detail string) error {
	fields := map[string]interface{}{"event_id": env.ID, "event_type": env.Type, "reason": reason, "detail": detail}
	if dlq == nil {
		log.Error("permanently invalid message acknowledged (no DLQ wired)", fields)
		return nil
	}
	src, ok := events.SourceMessageFromContext(ctx)
	if !ok {
		log.Error("permanently invalid message acknowledged (no source message to dead-letter)", fields)
		return nil
	}
	if err := dlq.SendToDLQ(ctx, src.QueueURL, src.Body, maps.Clone(src.Attributes), reason); err != nil {
		log.Warn("DLQ send failed — message stays on the queue for retry", map[string]interface{}{
			"event_id": env.ID, "event_type": env.Type, "reason": reason, "error": err.Error(),
		})
		return fmt.Errorf("dead-letter %s: %w", env.ID, err)
	}
	log.Error("permanently invalid message dead-lettered", fields)
	return nil
}

// newSQSConsumer builds a platform-events SQS consumer for handler. Messages
// published with a Glue Schema Registry codec are unframed by platform-events'
// own decode-only GlueDecodeCodec. When dlq is non-nil, platform-events
// forwards a malformed message, or one past SQS_MAX_RECEIVE_COUNT deliveries,
// to the queue's DLQ itself (WithDLQForwarding) instead of redelivering it
// until the RedrivePolicy moves it. An empty QueueURL returns a consumer that
// idles until its context is cancelled (dev/test without a live queue).
func newSQSConsumer(client events.SQSClientLike, sqsEnv eventcfg.SQSConfigEnv, log port.Logger, dlq events.DLQPublisher, handler events.Handler) (events.Consumer, error) {
	if sqsEnv.QueueURL == "" {
		return &idleConsumer{log: log}, nil
	}
	opts := append(eventcfg.SQSConsumerOptions(sqsEnv), events.WithConsumerCodec(events.GlueDecodeCodec{}))
	if dlq != nil {
		opts = append(opts, events.WithDLQForwarding(dlq))
	}
	return events.NewSQSConsumerWithClient(
		eventcfg.SQSConfigFromEnv(sqsEnv, log),
		client,
		handler,
		opts...,
	)
}

// dlqStartupTimeout bounds the startup DLQ preflight per queue.
const dlqStartupTimeout = 5 * time.Second

// RequireDLQ is the startup preflight for one inbound queue. platform-events'
// DLQPublisher resolves the DLQ from the queue's own RedrivePolicy, so the
// target can never drift from the infra-configured one.
//
//   - A queue with no usable RedrivePolicy is a deployment error: it returns
//     an error and the caller stops startup. Without a DLQ, forwarded
//     malformed and over-threshold messages would have nowhere to go.
//   - A transient failure (throttling, network) is logged and startup
//     continues; the publisher resolves again on the first forward.
//
// An empty queueURL (idle consumer) needs no DLQ and returns nil.
func RequireDLQ(ctx context.Context, dlq events.DLQPublisher, queueURL string, log port.Logger) error {
	if queueURL == "" {
		return nil
	}
	rctx, cancel := context.WithTimeout(ctx, dlqStartupTimeout)
	defer cancel()
	dlqURL, err := dlq.ResolveDLQ(rctx, queueURL)
	switch {
	case err == nil:
		log.Info("DLQ forwarding wired", map[string]interface{}{"queue_url": queueURL, "dlq_url": dlqURL})
		return nil
	case errors.Is(err, events.ErrDLQNotConfigured), errors.Is(err, events.ErrDLQInvalidRedrivePolicy):
		return fmt.Errorf("queue %s has no usable RedrivePolicy, so dead-lettered messages would be lost: %w", queueURL, err)
	default:
		log.Warn("could not resolve DLQ at startup; forwards will resolve it again", map[string]interface{}{
			"queue_url": queueURL, "error": err.Error(),
		})
		return nil
	}
}

// idleConsumer is returned when no queue URL is configured (dev/MVP mode).
type idleConsumer struct{ log port.Logger }

func (c *idleConsumer) Start(ctx context.Context) error {
	c.log.Info("SQS queue URL not configured — consumer idle (MVP mode)", nil)
	<-ctx.Done()
	return nil
}

func (c *idleConsumer) Stop() error { return nil }
