package consumer

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	sqstypes "github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

// Logger is the structured logging interface required by this consumer.
// It matches the platform-gincommon port.Logger signature.
type Logger interface {
	Info(msg string, fields map[string]interface{})
	Error(msg string, fields map[string]interface{})
	Warn(msg string, fields map[string]interface{})
}

type HandlerFunc func(ctx context.Context, body json.RawMessage) error

// UserEventConsumer is wired but carries an empty subscription at MVP.
// It is forward-compatible for future billing.events locale/currency projections.
type UserEventConsumer struct {
	sqsClient *sqs.Client
	queueURL  string
	log       Logger
	handlers  map[string]HandlerFunc
}

func New(sqsClient *sqs.Client, queueURL string, log Logger) *UserEventConsumer {
	return &UserEventConsumer{
		sqsClient: sqsClient,
		queueURL:  queueURL,
		log:       log,
		handlers:  make(map[string]HandlerFunc),
	}
}

func (c *UserEventConsumer) Register(eventType string, fn HandlerFunc) {
	c.handlers[eventType] = fn
}

const (
	sqsBackoffInitial = 1 * time.Second
	sqsBackoffMax     = 30 * time.Second
)

// Run polls SQS until ctx is cancelled. At MVP the handler map is empty.
// On persistent receive errors the loop backs off exponentially (1 s → 30 s)
// to avoid spinning at full CPU and flooding logs during outages.
// Panics from registered handlers are recovered so the goroutine never dies silently.
func (c *UserEventConsumer) Run(ctx context.Context) {
	if c.queueURL == "" {
		c.log.Info("SQS queue URL not configured — consumer idle (MVP mode)", nil)
		<-ctx.Done()
		return
	}
	backoff := sqsBackoffInitial
	for {
		select {
		case <-ctx.Done():
			return
		default:
			if err := c.receiveWithRecovery(ctx); err != nil {
				c.log.Error("sqs receive error", map[string]interface{}{
					"error":      err.Error(),
					"backoff_ms": backoff.Milliseconds(),
				})
				select {
				case <-ctx.Done():
					return
				case <-time.After(backoff):
				}
				if backoff < sqsBackoffMax {
					backoff *= 2
					if backoff > sqsBackoffMax {
						backoff = sqsBackoffMax
					}
				}
			} else {
				backoff = sqsBackoffInitial
			}
		}
	}
}

// receiveWithRecovery wraps receive with a panic handler so a misbehaving
// registered handler cannot kill the consumer goroutine.
func (c *UserEventConsumer) receiveWithRecovery(ctx context.Context) (err error) {
	defer func() {
		if r := recover(); r != nil {
			c.log.Error("panic in sqs message handler — recovered", map[string]interface{}{
				"panic": fmt.Sprintf("%v", r),
			})
			err = fmt.Errorf("handler panic: %v", r)
		}
	}()
	return c.receive(ctx)
}

func (c *UserEventConsumer) receive(ctx context.Context) error {
	out, err := c.sqsClient.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl:            aws.String(c.queueURL),
		MaxNumberOfMessages: 10,
		WaitTimeSeconds:     20,
	})
	if err != nil {
		return fmt.Errorf("receive messages: %w", err)
	}
	for _, msg := range out.Messages {
		if err := c.process(ctx, msg); err != nil {
			c.log.Error("process message error", map[string]interface{}{
				"message_id": aws.ToString(msg.MessageId),
				"error":      err.Error(),
			})
			// Best-effort delete after a process failure so the message does not
			// re-deliver indefinitely. Configure an SQS Dead Letter Queue (maxReceiveCount)
			// on the queue for true dead-lettering of messages that keep failing.
			if delErr := c.delete(ctx, msg); delErr != nil {
				c.log.Error("failed to delete unprocessable message", map[string]interface{}{
					"message_id": aws.ToString(msg.MessageId),
					"error":      delErr.Error(),
				})
			}
		}
	}
	return nil
}

func (c *UserEventConsumer) process(ctx context.Context, msg sqstypes.Message) error {
	var envelope struct {
		EventType string          `json:"event_type"`
		Body      json.RawMessage `json:"payload"`
	}
	if err := json.Unmarshal([]byte(aws.ToString(msg.Body)), &envelope); err != nil {
		return fmt.Errorf("unmarshal envelope: %w", err)
	}
	handler, ok := c.handlers[envelope.EventType]
	if !ok {
		c.log.Warn("unknown event type — no handler registered, deleting from queue", map[string]interface{}{
			"event_type": envelope.EventType,
			"message_id": aws.ToString(msg.MessageId),
		})
		return c.delete(ctx, msg)
	}
	if err := handler(ctx, envelope.Body); err != nil {
		return err
	}
	return c.delete(ctx, msg)
}

func (c *UserEventConsumer) delete(ctx context.Context, msg sqstypes.Message) error {
	_, err := c.sqsClient.DeleteMessage(ctx, &sqs.DeleteMessageInput{
		QueueUrl:      aws.String(c.queueURL),
		ReceiptHandle: msg.ReceiptHandle,
	})
	return err
}
