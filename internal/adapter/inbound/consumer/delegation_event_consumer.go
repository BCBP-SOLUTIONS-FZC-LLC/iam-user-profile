package consumer

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
)

const delegationEndedEventType = "DelegationEnded"

// delegationEndedPayload is the subset of iam-delegation's DelegationEndedPayload
// that User Profile needs: delegator_id (whose pointer to clear) and the ended
// delegation's delegate. Other fields are silently ignored — the decoder uses
// lenient (non-strict) mode.
type delegationEndedPayload struct {
	DelegatorID string `json:"delegator_id"`
	// DelegateUserID is the delegate of the delegation that ended: the pointer
	// is cleared only while it still points there, so a late DelegationEnded for
	// an old delegation cannot wipe a newer delegate. Preferred name.
	DelegateUserID string `json:"delegate_user_id"`
	// LegacyDelegateID is the name iam-delegation sends today ("delegate_id").
	// Read only when delegate_user_id is absent; remove once iam-delegation
	// sends delegate_user_id.
	LegacyDelegateID string `json:"delegate_id"`
}

// endedDelegate returns the ended delegation's delegate and the JSON field it
// came from: delegate_user_id when present, else the legacy delegate_id. When
// both are present and differ, delegate_user_id wins and conflict is true.
func (p delegationEndedPayload) endedDelegate() (value, field string, conflict bool) {
	switch {
	case p.DelegateUserID != "":
		return p.DelegateUserID, "delegate_user_id", p.LegacyDelegateID != "" && p.LegacyDelegateID != p.DelegateUserID
	case p.LegacyDelegateID != "":
		return p.LegacyDelegateID, "delegate_id", false
	default:
		return "", "", false
	}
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
	avail  *service.AvailabilityService
	dlq    events.DLQPublisher
	log    port.Logger
	handle events.Handler
}

// NewDelegationEventConsumer constructs the inbound handler over ledger (an
// inbox.Store recording under domain.ConsumerDelegationEvents in production).
// dlq (nil in tests/dev) receives permanently invalid messages (rejectPermanent).
func NewDelegationEventConsumer(avail *service.AvailabilityService, ledger inbox.Ledger, dlq events.DLQPublisher, log port.Logger) *DelegationEventConsumer {
	c := &DelegationEventConsumer{avail: avail, dlq: dlq, log: log}
	c.handle = withDedup(ledger, c.dispatch)
	return c
}

// Handle implements events.Handler.
func (c *DelegationEventConsumer) Handle(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	return c.handle(ctx, env)
}

func (c *DelegationEventConsumer) dispatch(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	if env.Type != delegationEndedEventType {
		return ackUnknown(c.log, domain.ConsumerDelegationEvents, env)
	}
	return c.handleDelegationEnded(ctx, env)
}

func (c *DelegationEventConsumer) handleDelegationEnded(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	tenantID, err := uuid.Parse(env.TenantID)
	if err != nil || tenantID == uuid.Nil {
		return rejectPermanent(ctx, c.dlq, c.log, env, "invalid_tenant_id", "envelope tenant_id is missing or not a UUID: "+env.TenantID)
	}

	var payload delegationEndedPayload
	if err := json.Unmarshal(env.Payload, &payload); err != nil {
		return rejectPermanent(ctx, c.dlq, c.log, env, "consumed_schema_violation", "payload is not a DelegationEnded object: "+err.Error())
	}

	delegatorID, err := uuid.Parse(payload.DelegatorID)
	if err != nil || delegatorID == uuid.Nil {
		return rejectPermanent(ctx, c.dlq, c.log, env, "consumed_schema_violation", "delegator_id is missing or not a UUID: "+payload.DelegatorID)
	}
	// The ended delegation's delegate (delegate_user_id, or iam-delegation's
	// current delegate_id) makes the clear conditional; with neither the clear
	// falls back to unconditional (older producers).
	var endedDelegate *uuid.UUID
	if raw, field, conflict := payload.endedDelegate(); raw != "" {
		if conflict {
			c.log.Warn("DelegationEnded: delegate_user_id and delegate_id differ — using delegate_user_id", map[string]interface{}{
				"event_id":         env.ID,
				"tenant_id":        tenantID.String(),
				"delegate_user_id": payload.DelegateUserID,
				"delegate_id":      payload.LegacyDelegateID,
			})
		}
		d, err := uuid.Parse(raw)
		if err != nil {
			return rejectPermanent(ctx, c.dlq, c.log, env, "consumed_schema_violation", field+" is not a UUID: "+raw)
		}
		endedDelegate = &d
	}

	gucCtx := withTenantGUC(ctx, tenantID)

	if err := c.avail.ClearDelegatePointer(gucCtx, tenantID, delegatorID, endedDelegate); err != nil {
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
// iam.delegation.events. When QueueURL is empty the consumer idles until
// ctx is cancelled (suitable for dev/test without a live queue).
func NewDelegationConsumer(client events.SQSClientLike, sqsEnv eventcfg.SQSConfigEnv, log port.Logger, dlq events.DLQPublisher, ledger inbox.Ledger, avail *service.AvailabilityService) (events.Consumer, error) {
	return newSQSConsumer(client, sqsEnv, log, dlq, NewDelegationEventConsumer(avail, ledger, dlq, log).Handle)
}
