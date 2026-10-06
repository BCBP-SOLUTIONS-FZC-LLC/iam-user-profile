package consumer

import (
	"context"
	"encoding/json"

	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	eventcfg "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
)

// tenantOffboardedEventType is the wire-format `type` field on a
// TenantOffboarded envelope, published by iam-realm-provisioner onto the
// tenant-lifecycle queue this service consumes from.
const tenantOffboardedEventType = "TenantOffboarded"

// UserEventConsumer handles the inbound SQS subscription. TenantOffboarded
// is the only event type with a real handler (GAP-02); every other type is
// silently acked into processed_events (ackUnknown).
//
// Dedup is platform-events' inbox (see dedup.go): ScrubTenant writes Postgres
// (and S3) itself, so the envelope ID is recorded after it succeeds. A crash
// between the scrub and the record replays the handler; ScrubTenant is
// idempotent so replay is a no-op.
type UserEventConsumer struct {
	scrubber *service.ProvisioningService
	dlq      events.DLQPublisher
	log      port.Logger
	handle   events.Handler
}

// NewUserEventConsumer constructs the inbound handler over ledger (an
// inbox.Store recording under domain.ConsumerTenantLifecycle in production).
// dlq (nil in tests/dev) receives permanently invalid messages (rejectPermanent).
func NewUserEventConsumer(scrubber *service.ProvisioningService, ledger inbox.Ledger, dlq events.DLQPublisher, log port.Logger) *UserEventConsumer {
	c := &UserEventConsumer{scrubber: scrubber, dlq: dlq, log: log}
	c.handle = withDedup(ledger, c.dispatch)
	return c
}

// Handle implements events.Handler.
func (c *UserEventConsumer) Handle(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	return c.handle(ctx, env)
}

func (c *UserEventConsumer) dispatch(ctx context.Context, env events.Envelope[json.RawMessage]) error {
	if env.Type != tenantOffboardedEventType {
		return ackUnknown(c.log, domain.ConsumerTenantLifecycle, env)
	}
	return handleTenantOffboarded(ctx, env, c.log, c.scrubber, c.dlq)
}

// New creates a platform-events–backed SQS consumer.
//
// sqsEnv comes from config.LoadSQS (queue URL, region, concurrency,
// visibility timeout, SQS_MAX_RECEIVE_COUNT). dlq (nil disables) is
// platform-events' DLQ forwarder. When QueueURL is empty the returned consumer idles
// until the context is cancelled — suitable for dev/test without a live queue.
func New(client events.SQSClientLike, sqsEnv eventcfg.SQSConfigEnv, log port.Logger, dlq events.DLQPublisher, ledger inbox.Ledger, scrubber *service.ProvisioningService) (events.Consumer, error) {
	return newSQSConsumer(client, sqsEnv, log, dlq, NewUserEventConsumer(scrubber, ledger, dlq, log).Handle)
}

// tenantOffboardedPayload is the consumed TenantOffboarded contract
// (internal/eventschema/tenant_offboarded.json, produced by
// iam-realm-provisioner): every required field must be present.
type tenantOffboardedPayload struct {
	TenantID     string `json:"tenant_id"`
	Realm        string `json:"realm"`
	ExportS3Key  string `json:"export_s3_key"`
	OffboardedAt string `json:"offboarded_at"`
}

// validateTenantOffboarded checks a TenantOffboarded message before a
// tenant-wide soft-delete: a valid envelope tenant_id, a payload satisfying
// the consumed schema's required fields, and payload.tenant_id equal to the
// envelope's — a mismatch means a mis-built or mis-routed message, and the
// envelope alone must never decide whose users are erased. It returns the
// DLQ reason ("" when valid) and a detail for the log.
func validateTenantOffboarded(env events.Envelope[json.RawMessage]) (uuid.UUID, string, string) {
	tenantID, err := uuid.Parse(env.TenantID)
	if err != nil || tenantID == uuid.Nil {
		return uuid.Nil, "invalid_tenant_id", "envelope tenant_id is missing or not a UUID: " + env.TenantID
	}
	var p tenantOffboardedPayload
	if err := json.Unmarshal(env.Payload, &p); err != nil {
		return uuid.Nil, "consumed_schema_violation", "payload is not a TenantOffboarded object: " + err.Error()
	}
	if p.TenantID == "" || p.Realm == "" || p.ExportS3Key == "" || p.OffboardedAt == "" {
		return uuid.Nil, "consumed_schema_violation", "payload misses a required field (tenant_id, realm, export_s3_key, offboarded_at)"
	}
	if _, err := time.Parse(time.RFC3339, p.OffboardedAt); err != nil {
		return uuid.Nil, "consumed_schema_violation", "offboarded_at is not RFC 3339: " + p.OffboardedAt
	}
	payloadTenant, err := uuid.Parse(p.TenantID)
	if err != nil || payloadTenant != tenantID {
		return uuid.Nil, "tenant_id_mismatch", "payload tenant_id " + p.TenantID + " does not match envelope tenant_id " + env.TenantID
	}
	return tenantID, "", ""
}

// handleTenantOffboarded validates a TenantOffboarded envelope and dispatches
// it to ScrubTenant. Returns an error (leaving the message on the queue for
// redelivery) whenever the scrub did not fully succeed; a message that can
// never succeed is dead-lettered (rejectPermanent).
func handleTenantOffboarded(ctx context.Context, env events.Envelope[json.RawMessage], log port.Logger, scrubber *service.ProvisioningService, dlq events.DLQPublisher) error {
	tenantID, reason, detail := validateTenantOffboarded(env)
	if reason != "" {
		return rejectPermanent(ctx, dlq, log, env, reason, detail)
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
