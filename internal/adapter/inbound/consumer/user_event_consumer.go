package consumer

import (
	"context"
	"encoding/json"
	"os"
	"strconv"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
)

// tenantOffboardedEventType is the wire-format `type` field on a
// TenantOffboarded envelope, published by iam-realm-provisioner onto the
// tenant-lifecycle queue this service consumes from.
const tenantOffboardedEventType = "TenantOffboarded"

// Logger is the structured logging interface required by this consumer.
// It matches the platform-gincommon port.Logger signature.
type Logger interface {
	Debug(msg string, fields map[string]interface{})
	Info(msg string, fields map[string]interface{})
	Warn(msg string, fields map[string]interface{})
	Error(msg string, fields map[string]interface{})
}

// New creates a platform-events–backed SQS consumer.
//
// TenantOffboarded is the only event type with a real handler (GAP-02):
// it's dispatched to tenantScrubber.ScrubTenant. Every other event type
// still takes the "no handler registered" branch — the processed_events
// idempotency ledger (port.IdempotencyStore) is checked before either
// branch runs and marked processed only after it fully succeeds.
//
// When queueURL is empty the returned consumer idles until the context is
// cancelled — suitable for dev/test environments without a live SQS queue.
func New(client events.SQSClientLike, queueURL string, log Logger, idempotency port.IdempotencyStore, tenantScrubber *service.ProvisioningService) (events.Consumer, error) {
	if queueURL == "" {
		return &idleConsumer{log: log}, nil
	}

	consumerName := string(domain.ConsumerTenantLifecycle)
	region := os.Getenv("AWS_REGION")
	if region == "" {
		region = "ap-south-1"
	}
	concurrency := 2
	if n, err := strconv.Atoi(os.Getenv("SQS_CONCURRENCY")); err == nil && n > 0 {
		concurrency = n
	}

	handler := func(ctx context.Context, env events.Envelope[json.RawMessage]) error {
		if env.ID == "" {
			log.Error("envelope has invalid or missing id — cannot dedup, acknowledging to prevent redelivery loop", map[string]interface{}{
				"event_type": env.Type,
			})
			return nil //nolint:nilerr // deliberate: malformed id can never be fixed by redelivery
		}
		if _, err := uuid.Parse(env.ID); err != nil {
			log.Error("envelope has invalid or missing id — cannot dedup, acknowledging to prevent redelivery loop", map[string]interface{}{
				"event_type": env.Type,
				"event_id":   env.ID,
			})
			return nil //nolint:nilerr
		}

		processed, err := idempotency.IsProcessed(ctx, consumerName, env.ID)
		if err != nil {
			return err
		}
		if processed {
			if metrics.ProcessedEventsDuplicates != nil {
				metrics.ProcessedEventsDuplicates.WithLabelValues(consumerName).Inc()
			}
			log.Info("duplicate event delivery, skipping", map[string]interface{}{
				"event_type": env.Type,
				"event_id":   env.ID,
			})
			return nil
		}

		switch env.Type {
		case tenantOffboardedEventType:
			if err := handleTenantOffboarded(ctx, env, log, tenantScrubber); err != nil {
				return err
			}
		default:
			if metrics.UnknownEventAcknowledged != nil {
				metrics.UnknownEventAcknowledged.WithLabelValues(env.Type).Inc()
			}
			log.Info("no handler registered for event type — acknowledging to prevent re-delivery", map[string]interface{}{
				"event_type": env.Type,
				"event_id":   env.ID,
			})
		}

		return idempotency.MarkProcessed(ctx, consumerName, env.ID)
	}
	return events.NewSQSConsumerWithClient(
		events.SQSConfig{
			QueueURL:    queueURL,
			Region:      region,
			MaxMessages: 10,
			WaitSeconds: 20,
			Logger:      log,
		},
		client,
		handler,
		events.WithConsumerCodec(eventbus.GlueDecodeCodec{}),
		events.WithConcurrency(concurrency),
	)
}

// handleTenantOffboarded dispatches a TenantOffboarded envelope to
// ScrubTenant. Returns an error (leaving the message on the queue for
// redelivery) whenever the scrub did not fully succeed.
func handleTenantOffboarded(ctx context.Context, env events.Envelope[json.RawMessage], log Logger, scrubber *service.ProvisioningService) error {
	tenantID, err := uuid.Parse(env.TenantID)
	if err != nil || tenantID == uuid.Nil {
		log.Error("TenantOffboarded envelope has invalid or missing tenant_id — cannot scrub, acknowledging to prevent redelivery loop", map[string]interface{}{
			"event_id":  env.ID,
			"tenant_id": env.TenantID,
		})
		return nil //nolint:nilerr
	}

	gucCtx := withTenantGUC(ctx, tenantID)

	res, err := scrubber.ScrubTenant(gucCtx, tenantID)
	if err != nil {
		log.Error("TenantOffboarded scrub did not fully succeed — leaving on queue for retry", map[string]interface{}{
			"event_id":  env.ID,
			"tenant_id": tenantID.String(),
			"attempted": res.Attempted,
			"scrubbed":  res.Scrubbed,
			"error":     err.Error(),
		})
		return err
	}
	log.Info("TenantOffboarded scrub complete", map[string]interface{}{
		"event_id":  env.ID,
		"tenant_id": tenantID.String(),
		"attempted": res.Attempted,
		"scrubbed":  res.Scrubbed,
	})
	return nil
}

// idleConsumer is returned when no queue URL is configured (dev/MVP mode).
type idleConsumer struct{ log Logger }

func (c *idleConsumer) Start(ctx context.Context) error {
	c.log.Info("SQS queue URL not configured — consumer idle (MVP mode)", nil)
	<-ctx.Done()
	return nil
}

func (c *idleConsumer) Stop() error { return nil }
