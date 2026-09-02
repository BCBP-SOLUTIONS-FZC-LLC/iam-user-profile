package port

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// IdempotencyStore is the persistence port backing the processed_events
// table (§9.2 IDEMP-2/4), shaped to mirror iam-org-membership and
// iam-realm-provisioner.
//
// This service's sole consumer (TenantOffboarded / ScrubTenant) uses the
// check-then-act, mark-last pattern: IsProcessed is a cheap pre-check;
// MarkProcessed runs only after the handler fully succeeds. A crash
// between the business write and the mark leaves the event unmarked for a
// safe redelivery — correct because ScrubTenant is itself idempotent.
//
// MarkProcessedInTx exists for handlers that must record dedup atomically
// with a single-tx projection (the org-membership EVT-14 pattern). This
// service's scrub path does not use it today but the port exposes it for
// parity with sibling IAM services.
type IdempotencyStore interface {
	// IsProcessed reports whether eventID has already been recorded as
	// successfully processed by consumer.
	IsProcessed(ctx context.Context, consumer, eventID string) (bool, error)

	// MarkProcessed records eventID as processed by consumer. Safe to call
	// more than once for the same (consumer, eventID) pair.
	MarkProcessed(ctx context.Context, consumer, eventID string) error

	// MarkProcessedInTx records eventID as processed by consumer inside tx,
	// so the write commits or rolls back atomically with whatever business
	// state change tx also contains.
	MarkProcessedInTx(ctx context.Context, tx pgx.Tx, consumer, eventID string) error
}
