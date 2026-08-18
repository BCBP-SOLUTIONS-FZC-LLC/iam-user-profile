package port

import (
	"context"

	"github.com/google/uuid"
)

// IdempotencyStore is the persistence port backing the processed_events
// table, used to make inbound SQS event handling safe under at-least-once
// delivery and consumer retries.
//
// The store is deliberately split into a read (IsProcessed) and a write
// (MarkProcessed) rather than a single atomic claim-then-process call: a
// handler should check first and mark only AFTER its side effects have
// fully succeeded. If a delivery were marked processed before its work
// completes and the handler then crashed, a marked-but-never-finished
// event would be silently skipped on redelivery. Checking first and
// marking last avoids that: a crash mid-handler simply leaves the event
// unmarked, so redelivery reruns the (idempotent) handler to completion.
//
// The underlying table's retention is enforced by
// postgres.MaintenanceSweeper.CleanOldRows, not a parameter here — this
// port only covers the per-event read/write path a consumer needs.
type IdempotencyStore interface {
	// IsProcessed reports whether eventID has already been recorded as
	// successfully processed.
	IsProcessed(ctx context.Context, eventID uuid.UUID) (bool, error)

	// MarkProcessed records eventID as successfully processed. Safe to
	// call more than once for the same eventID.
	MarkProcessed(ctx context.Context, eventID uuid.UUID) error
}
