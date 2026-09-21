package port

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
)

// ProcessedEventsStore is the consumer dedup ledger (IDEMP-2 / PE-1).
//
// platform-events v1.4.0 explicitly has no processed-events API of its own.
// Its doc package (events.doc.go) states: "Use Envelope.ID (UUID v7) as the
// idempotency key for all side effects." Consumers implement the dedup table
// themselves — Envelope.ID + INSERT ON CONFLICT DO NOTHING against a local
// processed_events table — matching the pattern used by iam-realm-provisioner
// and iam-org-membership. The concrete implementation is
// postgres.ProcessedEventsRepository; its lifecycle (INSERT, cleanup) is owned
// entirely by this service, not by any platform library.
//
// The check-then-act, mark-last pattern:
//   - IsProcessed is a cheap pre-check before the handler runs any work.
//   - MarkProcessed runs only after the handler fully succeeds, inside
//     TxRunner.RunInTx so the insert joins the business write atomically.
//   - A crash between the business write and the mark leaves the event unmarked
//     for safe redelivery — correct because all handlers (ScrubTenant,
//     ClearDelegatePointer) are idempotent.
type ProcessedEventsStore interface {
	IsProcessed(ctx context.Context, consumer domain.ProcessedEventsConsumer, eventID string) (bool, error)
	MarkProcessed(ctx context.Context, consumer domain.ProcessedEventsConsumer, eventID string) error
}
