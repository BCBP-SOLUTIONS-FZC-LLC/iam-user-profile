package consumer

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/glueformat"
	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
)

// tenantOffboardedEventType is the wire-format `type` field on a
// TenantOffboarded envelope, published by iam-realm-provisioner onto the
// tenant-lifecycle queue this service consumes from.
const tenantOffboardedEventType = "TenantOffboarded"

// UserEventConsumer handles the inbound SQS subscription. TenantOffboarded
// is the only event type with a real handler (GAP-02); every other type is
// silently acked into processed_events (realm-provisioner ackUnknown).
//
// ScrubTenant writes Postgres (and S3) itself — there is no single local
// projection to be atomic with — so MarkProcessed still goes through
// TxRunner.RunInTx after success (matching realm MembershipConsumer). A
// crash between the scrub and the mark replays the handler; ScrubTenant is
// idempotent so replay is a no-op.
type UserEventConsumer struct {
	scrubber *service.ProvisioningService
	dedup    port.ProcessedEventsStore
	tx       port.TxRunner
	log      port.Logger
}

// NewUserEventConsumer constructs the inbound handler.
func NewUserEventConsumer(scrubber *service.ProvisioningService, dedup port.ProcessedEventsStore, tx port.TxRunner, log port.Logger) *UserEventConsumer {
	return &UserEventConsumer{scrubber: scrubber, dedup: dedup, tx: tx, log: log}
}

// Handle implements events.Handler.
func (c *UserEventConsumer) Handle(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	return handleWithMetrics(domain.ConsumerTenantLifecycle, env.Type, func() error {
		if env.ID == "" {
			c.log.Error("envelope has invalid or missing id — cannot dedup, acknowledging to prevent redelivery loop", map[string]interface{}{
				"event_type": env.Type,
			})
			return nil
		}
		if _, err := uuid.Parse(env.ID); err != nil {
			c.log.Error("envelope has invalid or missing id — cannot dedup, acknowledging to prevent redelivery loop", map[string]interface{}{
				"event_type": env.Type,
				"event_id":   env.ID,
			})
			return nil //nolint:nilerr // deliberate: malformed id can never be fixed by redelivery
		}

		if env.Type != tenantOffboardedEventType {
			if err := ackUnknown(ctx, c.tx, c.dedup, c.log, domain.ConsumerTenantLifecycle, env); err != nil {
				return err
			}
			return nil
		}

		processed, err := skipDuplicate(ctx, c.dedup, domain.ConsumerTenantLifecycle, env.Type, env.ID)
		if err != nil {
			return err
		}
		if processed {
			c.log.Info("duplicate event delivery, skipping", map[string]interface{}{
				"event_type": env.Type,
				"event_id":   env.ID,
			})
			return nil
		}

		if err := handleTenantOffboarded(ctx, env, c.log, c.scrubber); err != nil {
			return err
		}
		return markProcessedInTx(ctx, c.tx, c.dedup, domain.ConsumerTenantLifecycle, env.ID)
	})
}

// New creates a platform-events–backed SQS consumer.
//
// sqsEnv comes from config.LoadSQS (queue URL, region, concurrency,
// visibility timeout). When QueueURL is empty the returned consumer idles
// until the context is cancelled — suitable for dev/test without a live queue.
func New(client events.SQSClientLike, sqsEnv eventcfg.SQSConfigEnv, log port.Logger, dedup port.ProcessedEventsStore, tx port.TxRunner, scrubber *service.ProvisioningService) (events.Consumer, error) {
	if sqsEnv.QueueURL == "" {
		return &idleConsumer{log: log}, nil
	}

	handler := NewUserEventConsumer(scrubber, dedup, tx, log)
	opts := append(eventcfg.SQSConsumerOptions(sqsEnv), events.WithConsumerCodec(glueformat.DecodeCodec{}))
	return events.NewSQSConsumerWithClient(
		eventcfg.SQSConfigFromEnv(sqsEnv, log),
		client,
		handler.Handle,
		opts...,
	)
}

// handleTenantOffboarded dispatches a TenantOffboarded envelope to
// ScrubTenant. Returns an error (leaving the message on the queue for
// redelivery) whenever the scrub did not fully succeed.
func handleTenantOffboarded(ctx context.Context, env events.Envelope[json.RawMessage], log port.Logger, scrubber *service.ProvisioningService) error {
	tenantID, err := uuid.Parse(env.TenantID)
	if err != nil || tenantID == uuid.Nil {
		log.Error("TenantOffboarded envelope has invalid or missing tenant_id — cannot scrub, acknowledging to prevent redelivery loop", map[string]interface{}{
			"event_id":  env.ID,
			"tenant_id": env.TenantID,
		})
		return nil //nolint:nilerr // deliberate: malformed tenant_id can never be fixed by redelivery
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
type idleConsumer struct{ log port.Logger }

func (c *idleConsumer) Start(ctx context.Context) error {
	c.log.Info("SQS queue URL not configured — consumer idle (MVP mode)", nil)
	<-ctx.Done()
	return nil
}

func (c *idleConsumer) Stop() error { return nil }
