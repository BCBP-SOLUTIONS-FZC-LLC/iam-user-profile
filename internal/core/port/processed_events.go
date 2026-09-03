package port

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
)

// ProcessedEventsStore is the consumer dedup ledger (IDEMP-2 / PE-1).
// platform-events has no processed-events API of its own — consumers
// implement Envelope.ID + INSERT ON CONFLICT DO NOTHING against a local
// table, matching iam-realm-provisioner and iam-org-membership.
//
// This service's sole consumer (TenantOffboarded / ScrubTenant) uses the
// check-then-act, mark-last pattern: IsProcessed is a cheap pre-check;
// MarkProcessed runs only after the handler fully succeeds, inside
// TxRunner.RunInTx so the insert joins withPool. A crash between the
// business write and the mark leaves the event unmarked for a safe
// redelivery — correct because ScrubTenant is itself idempotent.
type ProcessedEventsStore interface {
	IsProcessed(ctx context.Context, consumer domain.ProcessedEventsConsumer, eventID string) (bool, error)
	MarkProcessed(ctx context.Context, consumer domain.ProcessedEventsConsumer, eventID string) error
}
