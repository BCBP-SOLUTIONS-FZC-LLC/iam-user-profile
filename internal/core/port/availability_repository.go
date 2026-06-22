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
	// to status=available and returns the affected rows so callers can emit
	// UserAvailabilityChanged events for each one.
	ResetExpiredOOO(ctx context.Context) ([]*domain.Availability, error)
}
