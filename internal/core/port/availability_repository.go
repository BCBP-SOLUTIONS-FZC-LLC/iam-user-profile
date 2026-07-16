package port

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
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
	// For each expired row it opens a per-row transaction, UPDATEs conditionally
	// (compare-and-swap on the expiry predicate), invokes enqueueFn to insert an
	// outbox_events row in the same transaction, then commits atomically.
	// Returns the number of successfully reset users and the first error encountered.
	ResetExpiredOOOAtomic(ctx context.Context, enqueueFn func(ctx context.Context, tx pgx.Tx, avail *domain.Availability) error) (int, error)
	// ClearInboundDelegates sets delegate_id = NULL on every user_availability
	// row whose delegate_id points at targetUserID within tenantID, and returns
	// the list of affected user_ids so callers can emit UserAvailabilityChanged
	// events and invalidate their caches. LLD §8.7 J1 / §8.8.16 K1.
	ClearInboundDelegates(ctx context.Context, tenantID, targetUserID uuid.UUID) ([]uuid.UUID, error)
}
