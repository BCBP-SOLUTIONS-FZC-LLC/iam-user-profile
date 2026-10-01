package consumer

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/glueformat"
	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
)

const delegationEndedEventType = "DelegationEnded"

// delegationEndedPayload is the subset of iam-delegation's DelegationEndedPayload
// that User Profile needs — only delegator_id to clear the stale pointer.
// Other fields are silently ignored — the decoder uses lenient (non-strict) mode.
type delegationEndedPayload struct {
	DelegatorID string `json:"delegator_id"`
}

// DelegationEventConsumer handles inbound events from iam.delegation.events.
// Today it only reacts to DelegationEnded; every other type is silently acked
// (forward-compat ackUnknown path).
//
// Why this consumer exists (Gap 7 Option C): when the cascade service ends a
// delegation it also fires a fire-and-forget HTTP call to clear the delegator's
// delegate pointer in user_availability. If that call fails (User Profile is
// down, timeout, 5xx), the pointer stays stale until the delegator manually
// fixes it. This consumer is the self-healing path — it clears the pointer via
// the event bus, which is durable and retried automatically.
type DelegationEventConsumer struct {
	avail *service.AvailabilityService
	dedup port.ProcessedEventsStore
	tx    port.TxRunner
	log   port.Logger
}

// NewDelegationEventConsumer constructs the inbound handler.
func NewDelegationEventConsumer(avail *service.AvailabilityService, dedup port.ProcessedEventsStore, tx port.TxRunner, log port.Logger) *DelegationEventConsumer {
	return &DelegationEventConsumer{avail: avail, dedup: dedup, tx: tx, log: log}
}

// Handle implements events.Handler.
func (c *DelegationEventConsumer) Handle(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	return handleWithMetrics(domain.ConsumerDelegationEvents, env.Type, func() error {
		if env.ID == "" {
			c.log.Error("delegation event envelope has missing id — acknowledging to prevent redelivery loop", map[string]interface{}{
				"event_type": env.Type,
			})
			return nil
		}
		if _, err := uuid.Parse(env.ID); err != nil {
			c.log.Error("delegation event envelope has invalid id — acknowledging to prevent redelivery loop", map[string]interface{}{
				"event_type": env.Type,
				"event_id":   env.ID,
			})
			return nil //nolint:nilerr // deliberate: malformed id can never be fixed by redelivery
		}

		if env.Type != delegationEndedEventType {
			return ackUnknown(ctx, c.tx, c.dedup, c.log, domain.ConsumerDelegationEvents, env)
		}

		processed, err := skipDuplicate(ctx, c.dedup, domain.ConsumerDelegationEvents, env.Type, env.ID)
		if err != nil {
			return err
		}
		if processed {
			c.log.Info("duplicate DelegationEnded delivery, skipping", map[string]interface{}{
				"event_id": env.ID,
			})
			return nil
		}

		if err := c.handleDelegationEnded(ctx, env); err != nil {
			return err
		}
		return markProcessedInTx(ctx, c.tx, c.dedup, domain.ConsumerDelegationEvents, env.ID)
	})
}

func (c *DelegationEventConsumer) handleDelegationEnded(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	tenantID, err := uuid.Parse(env.TenantID)
	if err != nil || tenantID == uuid.Nil {
		c.log.Error("DelegationEnded envelope has invalid or missing tenant_id — acknowledging to prevent redelivery loop", map[string]interface{}{
			"event_id":  env.ID,
			"tenant_id": env.TenantID,
		})
		return nil //nolint:nilerr // deliberate: malformed tenant_id can never be fixed by redelivery
	}

	var payload delegationEndedPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		c.log.Error("DelegationEnded payload decode failed — acknowledging to prevent redelivery loop", map[string]interface{}{
			"event_id": env.ID,
			"error":    err.Error(),
		})
		return nil //nolint:nilerr // deliberate: malformed payload can never be fixed by redelivery
	}

	delegatorID, err := uuid.Parse(payload.DelegatorID)
	if err != nil || delegatorID == uuid.Nil {
		c.log.Error("DelegationEnded payload has invalid delegator_id — acknowledging", map[string]interface{}{
			"event_id":     env.ID,
			"delegator_id": payload.DelegatorID,
		})
		return nil //nolint:nilerr // deliberate
	}

	gucCtx := withTenantGUC(ctx, tenantID)

	if err := c.avail.ClearDelegatePointer(gucCtx, tenantID, delegatorID); err != nil {
		// ErrUserNotFound: delegator has no UP profile (deleted since delegation was
		// created) — nothing to clear, safe to ack.
		if errors.Is(err, domain.ErrUserNotFound) {
			c.log.Info("DelegationEnded: delegator has no UP profile — nothing to clear", map[string]interface{}{
				"event_id":     env.ID,
				"tenant_id":    tenantID.String(),
				"delegator_id": delegatorID.String(),
			})
			return nil
		}
		c.log.Error("DelegationEnded: failed to clear delegate pointer — leaving on queue for retry", map[string]interface{}{
			"event_id":     env.ID,
			"tenant_id":    tenantID.String(),
			"delegator_id": delegatorID.String(),
			"error":        err.Error(),
		})
		return err
	}

	c.log.Info("DelegationEnded: delegate pointer cleared", map[string]interface{}{
		"event_id":     env.ID,
		"tenant_id":    tenantID.String(),
		"delegator_id": delegatorID.String(),
	})
	return nil
}

// NewDelegationConsumer creates a platform-events–backed SQS consumer for
// iam.delegation.events. When queueURL is empty the consumer idles until
// ctx is cancelled (suitable for dev/test without a live queue).
func NewDelegationConsumer(client events.SQSClientLike, sqsEnv eventcfg.SQSConfigEnv, log port.Logger, dedup port.ProcessedEventsStore, tx port.TxRunner, avail *service.AvailabilityService) (events.Consumer, error) {
	if sqsEnv.QueueURL == "" {
		return &idleConsumer{log: log}, nil
	}

	handler := NewDelegationEventConsumer(avail, dedup, tx, log)
	opts := append(eventcfg.SQSConsumerOptions(sqsEnv), events.WithConsumerCodec(glueformat.DecodeCodec{}))
	return events.NewSQSConsumerWithClient(
		eventcfg.SQSConfigFromEnv(sqsEnv, log),
		client,
		handler.Handle,
		opts...,
	)
}
