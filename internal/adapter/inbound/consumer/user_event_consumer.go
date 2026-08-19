package consumer

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
	pgdomain "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
)

// tenantOffboardedEventType is the wire-format `type` field on a
// TenantOffboarded envelope, published by iam-realm-provisioner onto the
// tenant-lifecycle queue this service consumes from. See
// tenant-lifecycle-user-profile-q in scripts/init-localstack.sh and
// iam-group-mapping's api/asyncapi.yaml (the canonical contract — this
// service is a pure consumer and does not own or version this schema).
const tenantOffboardedEventType = "TenantOffboarded"

// systemPrincipal is the non-UUID identity GUCBridgeMiddleware and internal
// HTTP callers already use for iam-system-originated writes (see
// middleware.go). Reused here so the GUC this consumer injects for
// ScrubTenant matches the same convention the rest of the service uses for
// system-initiated, no-caller-identity operations.
const systemPrincipal = "iam-system"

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
// TenantOffboarded is the only event type with a real handler (GAP-02):
// it's dispatched to tenantScrubber.ScrubTenant. Every other event type
// still takes the "no handler registered" branch — the processed_events
// idempotency ledger (port.IdempotencyStore) is checked before either
// branch runs and marked processed only after it fully succeeds (see
// port.IdempotencyStore's doc comment for why that ordering matters: a
// crash mid-scrub must leave the event unmarked so redelivery finishes the
// job, since ScrubTenant's per-user SoftDelete is itself idempotent).
//
// When queueURL is empty the returned consumer idles until the context is
// cancelled — suitable for dev/test environments without a live SQS queue.
func New(client events.SQSClientLike, queueURL string, log Logger, idempotency port.IdempotencyStore, tenantScrubber *service.ProvisioningService) (events.Consumer, error) {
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

		switch env.Type {
		case tenantOffboardedEventType:
			if err := handleTenantOffboarded(ctx, env, log, tenantScrubber); err != nil {
				return err
			}
		default:
			log.Warn("no handler registered for event type — acknowledging to prevent re-delivery", map[string]interface{}{
				"event_type": env.Type,
				"event_id":   env.ID,
			})
		}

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

// handleTenantOffboarded dispatches a TenantOffboarded envelope to
// ScrubTenant. Returns an error (leaving the message on the queue for
// redelivery) whenever the scrub did not fully succeed — see
// ProvisioningService.ScrubTenant's doc comment for why a partial failure
// must not be marked processed.
func handleTenantOffboarded(ctx context.Context, env events.Envelope[json.RawMessage], log Logger, scrubber *service.ProvisioningService) error {
	tenantID, err := uuid.Parse(env.TenantID)
	if err != nil || tenantID == uuid.Nil {
		log.Error("TenantOffboarded envelope has invalid or missing tenant_id — cannot scrub, acknowledging to prevent redelivery loop", map[string]interface{}{
			"event_id":  env.ID,
			"tenant_id": env.TenantID,
		})
		return nil //nolint:nilerr // deliberate: a malformed tenant_id can never be fixed by redelivery, so ack rather than loop
	}

	// No per-request identity exists for an event delivery — inject a
	// synthetic GUC bound to the target tenant so ScrubTenant's RLS-scoped
	// repository calls (via the app pool) see this tenant's rows. Mirrors
	// GUCBridgeMiddleware's "iam-system" convention for system-initiated
	// writes with no caller identity.
	gucCtx := pgcommon.WithGUCSet(ctx, pgdomain.GUCSet{
		UserID:      systemPrincipal,
		TenantID:    tenantID.String(),
		TenantRoles: []string{systemPrincipal},
	})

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
// It logs once and blocks until the context is cancelled.
type idleConsumer struct{ log Logger }

func (c *idleConsumer) Start(ctx context.Context) error {
	c.log.Info("SQS queue URL not configured — consumer idle (MVP mode)", nil)
	<-ctx.Done()
	return nil
}

func (c *idleConsumer) Stop() error { return nil }
