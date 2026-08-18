package consumer

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
)

// Logger is the structured logging interface required by this consumer.
// It matches the platform-gincommon port.Logger signature.
type Logger interface {
	Debug(msg string, fields map[string]interface{})
	Info(msg string, fields map[string]interface{})
	Warn(msg string, fields map[string]interface{})
	Error(msg string, fields map[string]interface{})
}

// logAdapter satisfies the internal port.Logger used by SQSConfig.
type logAdapter struct{ inner Logger }

func (l logAdapter) Debug(msg string, fields map[string]interface{}) { l.inner.Debug(msg, fields) }
func (l logAdapter) Info(msg string, fields map[string]interface{})  { l.inner.Info(msg, fields) }
func (l logAdapter) Error(msg string, fields map[string]interface{}) { l.inner.Error(msg, fields) }
func (l logAdapter) Warn(msg string, fields map[string]interface{})  { l.inner.Warn(msg, fields) }

// New creates a platform-events–backed SQS consumer.
//
// At MVP no event type has an actual handler wired up — the dispatch below
// always takes the "no handler registered" branch. What IS wired is the
// processed_events idempotency ledger (port.IdempotencyStore): every
// delivery is checked against it before that branch runs, and marked
// processed after, exactly as a real handler would be expected to. This
// keeps repeated redeliveries of the same message from being re-logged on
// every retry, and means the dedup plumbing is already correct end-to-end
// (checked first, marked only after the "work" succeeds — see
// port.IdempotencyStore's doc comment for why that order matters) once a
// real handler replaces the no-op branch below.
//
// When queueURL is empty the returned consumer idles until the context is
// cancelled — suitable for dev/test environments without a live SQS queue.
func New(client events.SQSClientLike, queueURL string, log Logger, idempotency port.IdempotencyStore) (events.Consumer, error) {
	if queueURL == "" {
		return &idleConsumer{log: log}, nil
	}
	handler := func(ctx context.Context, env events.Envelope[json.RawMessage]) error {
		eventID, err := uuid.Parse(env.ID)
		if err != nil || eventID == uuid.Nil {
			log.Error("envelope has invalid or missing id — cannot dedup, acknowledging to prevent redelivery loop", map[string]interface{}{
				"event_type": env.Type,
				"event_id":   env.ID,
			})
			return nil //nolint:nilerr // deliberate: a malformed id can never be fixed by redelivery, so ack rather than loop
		}

		processed, err := idempotency.IsProcessed(ctx, eventID)
		if err != nil {
			return err
		}
		if processed {
			log.Info("duplicate event delivery, skipping", map[string]interface{}{
				"event_type": env.Type,
				"event_id":   env.ID,
			})
			return nil
		}

		log.Warn("no handler registered for event type — acknowledging to prevent re-delivery", map[string]interface{}{
			"event_type": env.Type,
			"event_id":   env.ID,
		})

		return idempotency.MarkProcessed(ctx, eventID)
	}
	return events.NewSQSConsumerWithClient(
		events.SQSConfig{
			QueueURL:    queueURL,
			MaxMessages: 10,
			WaitSeconds: 20,
			Logger:      logAdapter{log},
		},
		client,
		handler,
	)
}

// idleConsumer is returned when no queue URL is configured (dev/MVP mode).
// It logs once and blocks until the context is cancelled.
type idleConsumer struct{ log Logger }

func (c *idleConsumer) Start(ctx context.Context) error {
	c.log.Info("SQS queue URL not configured — consumer idle (MVP mode)", nil)
	<-ctx.Done()
	return nil
}

func (c *idleConsumer) Stop() error { return nil }
