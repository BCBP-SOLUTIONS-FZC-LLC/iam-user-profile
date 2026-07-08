package consumer

import (
	"context"
	"encoding/json"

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
// At MVP the consumer has no registered handlers; it acknowledges all messages
// immediately (no-op) to prevent the queue filling up with undelivered retries.
// Wire handlers by swapping in a dispatch function before the first Start() call.
//
// When queueURL is empty the returned consumer idles until the context is
// cancelled — suitable for dev/test environments without a live SQS queue.
func New(client events.SQSClientLike, queueURL string, log Logger) (events.Consumer, error) {
	if queueURL == "" {
		return &idleConsumer{log: log}, nil
	}
	handler := func(_ context.Context, env events.Envelope[json.RawMessage]) error {
		log.Warn("no handler registered for event type — acknowledging to prevent re-delivery", map[string]interface{}{
			"event_type": env.Type,
			"event_id":   env.ID,
		})
		return nil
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
