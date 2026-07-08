package port

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
)

type UserRepository interface {
	FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error)
	FindManyByIDs(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]*domain.User, error)
	Upsert(ctx context.Context, user *domain.User) error
	Update(ctx context.Context, user *domain.User, expectedVersion *int64) error
	UpsertPrimaryEmail(ctx context.Context, tenantID, userID uuid.UUID, email string) error
	SoftDelete(ctx context.Context, tenantID, userID uuid.UUID) error
}
