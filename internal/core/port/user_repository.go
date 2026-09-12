package port

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
)

// PendingErasure is the projection returned by ListSignatureErasurePending
// for the reconciler CronJob. Only the columns the reconciler needs.
type PendingErasure struct {
	TenantID     uuid.UUID
	UserID       uuid.UUID
	SignatureKey string
}

type UserRepository interface {
	FindByID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, error)
	FindManyByIDs(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]*domain.User, error)
	Upsert(ctx context.Context, user *domain.User) error
	Update(ctx context.Context, user *domain.User, expectedVersion *int64) error
	UpsertPrimaryEmail(ctx context.Context, tenantID, userID uuid.UUID, email string) error
	SoftDelete(ctx context.Context, tenantID, userID uuid.UUID) error
	// TouchLastIdpSync records the event_time of the most recent IdP-sourced
	// patch. Called at the end of PatchIdentity in the same transaction so the
	// recency guard sees the update atomically.
	TouchLastIdpSync(ctx context.Context, tenantID, userID uuid.UUID, at time.Time) error
	// ListSignatureErasurePending returns users flagged for signature erasure.
	// Bounded by `limit` so the reconciler can page.
	ListSignatureErasurePending(ctx context.Context, limit int) ([]PendingErasure, error)
	// ClearSignatureErasurePending resets the marker after successful S3
	// version deletion in both primary and CRR replica.
	ClearSignatureErasurePending(ctx context.Context, tenantID, userID uuid.UUID) error
	// CountSignatureErasurePending is emitted as an observability gauge.
	CountSignatureErasurePending(ctx context.Context) (int64, error)
	// CountSignatureErasurePendingStale counts users whose erasure has been
	// pending longer than olderThan (LLD §11.2). Populates the
	// iam_user_profile_signature_erasure_pending_stale gauge; non-zero on a stable window
	// means the reconciler is not draining and needs operator attention.
	CountSignatureErasurePendingStale(ctx context.Context, olderThan time.Duration) (int64, error)
}

// TenantUserLister enumerates active (non-deleted) user IDs for a tenant.
// Deliberately a separate, narrow interface rather than a UserRepository
// method: adding it there would require every test fake asserting
// UserRepository (a dozen across this codebase) to implement it too, for a
// capability only ProvisioningService.ScrubTenant (GAP-02) needs. The
// concrete postgres.UserRepository implements this structurally, with no
// extra wiring beyond the method itself.
type TenantUserLister interface {
	ListActiveUserIDs(ctx context.Context, tenantID uuid.UUID) ([]uuid.UUID, error)
}
