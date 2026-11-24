package port

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
)

type AvailabilityRepository interface {
	FindByUserID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error)
	Upsert(ctx context.Context, avail *domain.Availability, expectedVersion *int64) error
	// ResetExpiredOOO bulk-transitions all OOO rows whose ooo_until is in the past
	// to status=available and returns the affected rows. Legacy path — the UPDATE
	// and any downstream event enqueue are NOT co-transactional; a crash between
	// them loses events. Prefer ResetExpiredOOOAtomic.
	ResetExpiredOOO(ctx context.Context) ([]*domain.Availability, error)
	// ResetExpiredOOOAtomic implements the LLD §8.9 transactional-outbox contract.
	// For each expired row it opens a per-row transaction (tx attached to ctx via
	// WithTx), UPDATEs conditionally, invokes enqueueFn so EventPublisher.Enqueue
	// can write outbox_events on that same tx, then commits atomically.
	// Returns the number of successfully reset users and the first error encountered.
	ResetExpiredOOOAtomic(ctx context.Context, enqueueFn func(ctx context.Context, avail *domain.Availability) error) (int, error)
	// ClearInboundDelegates sets delegate_user_id = NULL on every user_availability
	// row whose delegate_user_id points at targetUserID within tenantID, and returns
	// each affected delegator's actual, post-clear availability row (status,
	// ooo_from, ooo_until, note as they already stood — clearing the delegate
	// pointer does not itself change the delegator's own status) so callers
	// build an accurate UserAvailabilityChanged event per delegator — not a
	// synthetic 'available' one, which was Bug 2 — and invalidate their
	// caches. LLD §8.7 J1 / §8.8.16 K1.
	ClearInboundDelegates(ctx context.Context, tenantID, targetUserID uuid.UUID) ([]*domain.Availability, error)
}

// OOOActivator is the forward-sweep counterpart to AvailabilityRepository's
// ResetExpiredOOOAtomic: it activates rows whose ooo_from has been reached
// (cross-service future-OOO bug fix — a delegation created ahead of its
// starts_at must not show the user as OOO, or route work to their delegate,
// before the actual leave begins).
//
// Kept as a separate, optional interface rather than a new required method
// on AvailabilityRepository so the many hand-rolled test fakes across this
// codebase that implement only the core interface do not each need a stub
// addition — AvailabilityService.ActivatePendingOOO type-asserts for it and
// no-ops (with a log) when the injected repository doesn't implement it.
// The real *postgres.AvailabilityRepository always does.
type OOOActivator interface {
	// ActivatePendingOOOAtomic implements the forward half of the LLD §8.6a
	// transactional-outbox contract. For each row whose ooo_from has been
	// reached but whose status is not yet 'ooo', it opens a per-row
	// transaction (tx attached to ctx via WithTx) and either activates the
	// window (status -> ooo) or, if ooo_until has also already elapsed
	// before the row was ever activated, clears the stale scheduling fields
	// instead of activating a window that has already closed — then invokes
	// enqueueFn so EventPublisher.Enqueue can write outbox_events on that
	// same tx, committing atomically. Returns the number of successfully
	// updated rows and the first error encountered.
	ActivatePendingOOOAtomic(ctx context.Context, enqueueFn func(ctx context.Context, avail *domain.Availability) error) (int, error)
}
