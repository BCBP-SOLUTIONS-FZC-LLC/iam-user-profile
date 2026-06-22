package service

import (
	"context"
	"errors"
	"log/slog"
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
	users port.UserRepository
	avail port.AvailabilityRepository
	prefs port.PreferencesRepository
	cache port.Cache
	db    TxRunner
}

func NewProvisioningService(
	users port.UserRepository,
	avail port.AvailabilityRepository,
	prefs port.PreferencesRepository,
	cache port.Cache,
	db TxRunner,
) *ProvisioningService {
	return &ProvisioningService{
		users: users, avail: avail, prefs: prefs,
		cache: cache, db: db,
	}
}

func (s *ProvisioningService) Provision(ctx context.Context, input ProvisionInput) (*domain.User, error) {
	existing, err := s.users.FindByID(ctx, input.TenantID, input.UserID)
	if err != nil && !errors.Is(err, domain.ErrUserNotFound) {
		return nil, err
	}
	if existing != nil {
		return nil, domain.NewError(domain.ErrUserAlreadyExists, "user "+input.UserID.String()+" already exists")
	}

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

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.Upsert(txCtx, user); err != nil {
			return err
		}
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
		if err := s.prefs.UpsertLLMPrefs(txCtx, prefs, nil); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.EnqueueCtx(txCtx, buildUserProvisionedEvent(txCtx, user))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if err := s.cache.Delete(ctx, s.cache.UserKey(input.TenantID, input.UserID)); err != nil {
		slog.Warn("cache invalidation failed", "op", "provision", "error", err.Error())
	}
	return s.users.FindByID(ctx, input.TenantID, input.UserID)
}

func (s *ProvisioningService) PatchIdentity(ctx context.Context, input PatchIdentityInput) (*domain.User, error) {
	user, err := s.users.FindByID(ctx, input.TenantID, input.UserID)
	if err != nil {
		return nil, err
	}

	var changedFields []string
	if input.Email != nil {
		user.Email = *input.Email
		changedFields = append(changedFields, domain.FieldEmail)
	}
	if input.Username != nil {
		user.Username = *input.Username
		changedFields = append(changedFields, domain.FieldUsername)
	}
	// Respect _overridden flags: only record a change when the value was actually applied.
	if input.DisplayName != nil && !user.DisplayNameOverridden {
		user.DisplayName = *input.DisplayName
		changedFields = append(changedFields, domain.FieldDisplayName)
	}
	if input.JobTitle != nil && !user.JobTitleOverridden {
		user.JobTitle = *input.JobTitle
		changedFields = append(changedFields, domain.FieldJobTitle)
	}
	if input.Attributes != nil {
		user.Credentials = input.Attributes
		changedFields = append(changedFields, domain.FieldCredentials)
	}

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.Update(txCtx, user, nil); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.EnqueueCtx(txCtx, buildUserUpdatedEvent(txCtx, user, changedFields))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if err := s.cache.Delete(ctx, s.cache.UserKey(input.TenantID, input.UserID)); err != nil {
		slog.Warn("cache invalidation failed", "op", "patch_identity", "error", err.Error())
	}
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
		if err := s.users.SoftDelete(txCtx, tenantID, userID); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.EnqueueCtx(txCtx, buildUserDeletedEvent(txCtx, tenantID, userID))
		}
		return nil
	})
	if err != nil {
		return err
	}

	keys := []string{
		s.cache.UserKey(tenantID, userID),
		s.cache.LLMContextKey(tenantID, userID),
		s.cache.SignatureKey(tenantID, userID),
		s.cache.NotifPrefsKey(tenantID, userID),
	}
	if err := s.cache.Delete(ctx, keys...); err != nil {
		slog.Warn("cache invalidation failed", "op", "soft_delete", "error", err.Error())
	}
	return nil
}
