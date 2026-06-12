package port

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
)

type AvailabilityRepository interface {
	FindByUserID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error)
	Upsert(ctx context.Context, avail *domain.Availability, expectedVersion *int64) error
	ResetExpiredOOO(ctx context.Context) (int64, error)
}
