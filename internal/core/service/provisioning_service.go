package service

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/google/uuid"
)

type ProvisionInput struct {
	UserID      uuid.UUID
	TenantID    uuid.UUID
	Email       string
	Username    string
	DisplayName string
	JobTitle    string
	Attributes  map[string]string
}

type PatchIdentityInput struct {
	UserID      uuid.UUID
	TenantID    uuid.UUID
	Email       *string
	Username    *string
	DisplayName *string
	JobTitle    *string
	Attributes  map[string]string
}

type ProvisioningService struct {
	users  port.UserRepository
	avail  port.AvailabilityRepository
	prefs  port.PreferencesRepository
	cache  port.Cache
	events port.EventPublisher
	db     TxRunner
}

func NewProvisioningService(
	users port.UserRepository,
	avail port.AvailabilityRepository,
	prefs port.PreferencesRepository,
	cache port.Cache,
	events port.EventPublisher,
	db TxRunner,
) *ProvisioningService {
	return &ProvisioningService{
		users: users, avail: avail, prefs: prefs,
		cache: cache, events: events, db: db,
	}
}

func (s *ProvisioningService) Provision(ctx context.Context, input ProvisionInput) (*domain.User, error) {
	now := time.Now().UTC()
	user := &domain.User{
		ID:          input.UserID,
		TenantID:    input.TenantID,
		Email:       input.Email,
		Username:    input.Username,
		DisplayName: input.DisplayName,
		JobTitle:    input.JobTitle,
		Credentials: input.Attributes,
		Timezone:    "UTC",
		Locale:      "en-US",
		Status:      domain.UserStatusActive,
		Provisional: false,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	err := s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.Upsert(txCtx, user); err != nil {
			return err
		}
		// Seed defaults
		avail := &domain.Availability{
			UserID:    input.UserID,
			TenantID:  input.TenantID,
			Status:    domain.AvailabilityAvailable,
			UpdatedAt: now,
		}
		if err := s.avail.Upsert(txCtx, avail, nil); err != nil {
			return err
		}
		prefs := &domain.LLMPreferences{
			UserID:    input.UserID,
			TenantID:  input.TenantID,
			UpdatedAt: now,
		}
		return s.prefs.UpsertLLMPrefs(txCtx, prefs, nil)
	})
	if err != nil {
		return nil, err
	}

	_ = s.cache.Delete(ctx, s.cache.UserKey(input.TenantID, input.UserID))
	return s.users.FindByID(ctx, input.TenantID, input.UserID)
}

func (s *ProvisioningService) PatchIdentity(ctx context.Context, input PatchIdentityInput) (*domain.User, error) {
	user, err := s.users.FindByID(ctx, input.TenantID, input.UserID)
	if err != nil {
		return nil, err
	}

	if input.Email != nil {
		user.Email = *input.Email
	}
	if input.Username != nil {
		user.Username = *input.Username
	}
	// Respect _overridden flags for display fields
	if input.DisplayName != nil && !user.DisplayNameOverridden {
		user.DisplayName = *input.DisplayName
	}
	if input.JobTitle != nil && !user.JobTitleOverridden {
		user.JobTitle = *input.JobTitle
	}
	if input.Attributes != nil {
		user.Credentials = input.Attributes
	}

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		return s.users.Update(txCtx, user, nil)
	})
	if err != nil {
		return nil, err
	}

	_ = s.cache.Delete(ctx, s.cache.UserKey(input.TenantID, input.UserID))
	return s.users.FindByID(ctx, input.TenantID, input.UserID)
}

func (s *ProvisioningService) SoftDelete(ctx context.Context, tenantID, userID uuid.UUID) error {
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	if user.Status == domain.UserStatusDeleted {
		return nil // idempotent
	}

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		return s.users.SoftDelete(txCtx, tenantID, userID)
	})
	if err != nil {
		return err
	}

	// Invalidate all cache keys for user
	_ = s.cache.Delete(ctx,
		s.cache.UserKey(tenantID, userID),
		s.cache.LLMContextKey(tenantID, userID),
		s.cache.SignatureKey(tenantID, userID),
		s.cache.NotifPrefsKey(tenantID, userID),
	)
	return nil
}
