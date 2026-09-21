package consumer

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
)

// consumerMeta pairs a domain ProcessedEventsConsumer with its Tier 1
// platform_* metric label values: the stable `queue` identifier and the small
// bounded set of `event_type` values wired to a real handler. Any envelope
// Type outside `knownTypes` collapses to "unknown" via eventTypeLabel so
// cardinality on platform_messages_* stays bounded — see the pre-init in
// metrics.Register.
type consumerMeta struct {
	queue      string
	knownTypes map[string]struct{}
}

var consumerRegistry = map[domain.ProcessedEventsConsumer]consumerMeta{
	domain.ConsumerTenantLifecycle: {
		queue:      "tenant_lifecycle",
		knownTypes: map[string]struct{}{tenantOffboardedEventType: {}},
	},
	domain.ConsumerDelegationEvents: {
		queue:      "delegation_events",
		knownTypes: map[string]struct{}{delegationEndedEventType: {}},
	},
}

// queueLabel returns the stable Tier 1 `queue` label value for this consumer.
// Unregistered consumers report "unknown" rather than allowing an unbounded
// string in through the label.
func queueLabel(consumer domain.ProcessedEventsConsumer) string {
	if meta, ok := consumerRegistry[consumer]; ok {
		return meta.queue
	}
	return "unknown"
}

// eventTypeLabel collapses an envelope Type into the small bounded label set
// pre-initialised in metrics.Register — either the wired event type verbatim,
// or "unknown" for anything the consumer does not have a real handler for.
func eventTypeLabel(consumer domain.ProcessedEventsConsumer, envType string) string {
	meta, ok := consumerRegistry[consumer]
	if !ok {
		return "unknown"
	}
	if _, ok := meta.knownTypes[envType]; ok {
		return envType
	}
	return "unknown"
}

// handleWithMetrics wraps a per-consumer Handle body with the Tier 1
// platform_* counters:
//
//   - platform_messages_received_total  — incremented once per envelope on entry
//   - platform_messages_processed_total — incremented on nil-error return
//     (includes ack-and-move-on paths: dedup hit, malformed id, unknown type)
//   - platform_messages_failed_total    — incremented on non-nil-error return
//     with reason="handler_error"
//
// Handlers must funnel through this so the {queue, event_type} label vocab
// stays synchronised with the pre-init in metrics.Register.
func handleWithMetrics(consumer domain.ProcessedEventsConsumer, envType string, fn func() error) error {
	q := queueLabel(consumer)
	et := eventTypeLabel(consumer, envType)
	if metrics.MessagesReceived != nil {
		metrics.MessagesReceived.WithLabelValues(q, et).Inc()
	}
	err := fn()
	if err != nil {
		if metrics.MessagesFailed != nil {
			metrics.MessagesFailed.WithLabelValues(q, et, "handler_error").Inc()
		}
		return err
	}
	if metrics.MessagesProcessed != nil {
		metrics.MessagesProcessed.WithLabelValues(q, et).Inc()
	}
	return nil
}

// skipDuplicate is the cheap processed_events probe every known-type
// handler runs before doing work. A hit increments the Tier 1
// platform_duplicate_messages_total counter (and, during the parallel-emit
// compatibility window, the legacy Tier 3 iam_user_profile_processed_events_duplicates_total)
// and short-circuits.
func skipDuplicate(ctx context.Context, dedup port.ProcessedEventsStore, consumer domain.ProcessedEventsConsumer, envType, eventID string) (bool, error) {
	processed, err := dedup.IsProcessed(ctx, consumer, eventID)
	if err != nil {
		return false, err
	}
	if processed {
		if metrics.DuplicateMessages != nil {
			metrics.DuplicateMessages.WithLabelValues(queueLabel(consumer), eventTypeLabel(consumer, envType)).Inc()
		}
		if metrics.ProcessedEventsDuplicates != nil {
			metrics.ProcessedEventsDuplicates.WithLabelValues(string(consumer)).Inc()
		}
		return true, nil
	}
	return false, nil
}

// ackUnknown is the forward-compat path: an event type with no wired
// handler is logged, counted, and recorded in processed_events inside a
// RunInTx so redelivery does not storm the same unknown type. platform-events
// has no processed-events API — Envelope.ID + INSERT ON CONFLICT DO NOTHING
// is the library's documented consumer pattern.
func ackUnknown(ctx context.Context, tx port.TxRunner, dedup port.ProcessedEventsStore, log port.Logger, consumer domain.ProcessedEventsConsumer, env events.Envelope[json.RawMessage]) error {
	if metrics.UnknownEventAcknowledged != nil {
		metrics.UnknownEventAcknowledged.WithLabelValues(string(consumer), env.Type).Inc()
	}
	log.Info("unknown event type — silently acknowledging", map[string]interface{}{
		"event_type": env.Type, "event_id": env.ID, "consumer": string(consumer),
	})
	return markProcessedInTx(ctx, tx, dedup, consumer, env.ID)
}

// markProcessedInTx records eventID on the caller's TxRunner so the dedup
// insert joins withPool's ambient transaction (or opens its own when the
// handler has no local write to be atomic with).
func markProcessedInTx(ctx context.Context, tx port.TxRunner, dedup port.ProcessedEventsStore, consumer domain.ProcessedEventsConsumer, eventID string) error {
	return tx.RunInTx(ctx, func(txCtx context.Context) error {
		if err := dedup.MarkProcessed(txCtx, consumer, eventID); err != nil {
			return fmt.Errorf("mark processed: %w", err)
		}
		return nil
	})
}
