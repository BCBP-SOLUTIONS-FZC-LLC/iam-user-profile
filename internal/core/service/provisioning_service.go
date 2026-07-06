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
	Source      domain.UserSource
	Credentials map[string]string
}

type PatchIdentityInput struct {
	UserID            uuid.UUID
	TenantID          uuid.UUID
	Email             *string
	Username          *string
	DisplayName       *string
	JobTitle          *string
	Status            *domain.UserStatus
	Credentials       map[string]string
	DeleteCredentials []string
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
	// GDPR guard: never resurrect a soft-deleted user with the same UUID.
	// The real DB enforces this via WHERE deleted_at IS NULL in the conflict
	// clause (LLD §5.4 #15). The service layer mirrors it so unit tests and
	// any call path that bypasses RLS see the same behaviour.
	if existing != nil && existing.Status == domain.UserStatusDeleted {
		return nil, domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	// Idempotent replay: fully-provisioned record already exists — return it
	// without writing. Emitting a duplicate UserProvisioned event would confuse
	// downstream consumers that treat it as "new user" signal.
	if existing != nil && !existing.Provisional {
		return existing, nil
	}
	// Provisional stub (lazy self-provision): fall through so the upsert enriches
	// the record with real identity data and clears the provisional flag
	// (SQL: provisional = EXCLUDED.provisional AND users.provisional → false).

	source := input.Source
	if source == "" {
		source = domain.UserSourceLocal
	}
	now := time.Now().UTC()
	user := &domain.User{
		ID:          input.UserID,
		TenantID:    input.TenantID,
		Email:       &input.Email,
		Username:    input.Username,
		DisplayName: input.DisplayName,
		JobTitle:    input.JobTitle,
		Credentials: input.Credentials,
		Timezone:    "UTC",
		Locale:      "en-US",
		Status:      domain.UserStatusActive,
		Source:      source,
		Provisional: false,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.Upsert(txCtx, user); err != nil {
			return err
		}
		if err := s.users.UpsertPrimaryEmail(txCtx, input.TenantID, input.UserID, input.Email); err != nil {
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
		user.Email = input.Email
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
	if input.Credentials != nil || len(input.DeleteCredentials) > 0 {
		if user.Credentials == nil {
			user.Credentials = make(map[string]string)
		}
		// Merge new credentials
		for k, v := range input.Credentials {
			user.Credentials[k] = v
		}
		// Delete specified keys
		for _, k := range input.DeleteCredentials {
			delete(user.Credentials, k)
		}
		changedFields = append(changedFields, domain.FieldCredentials)
	}
	if input.Status != nil {
		user.Status = *input.Status
		changedFields = append(changedFields, domain.FieldStatus)
	}

	// Skip the write entirely when nothing changed — avoids spurious user.updated
	// events with empty changed_fields that would confuse downstream consumers.
	if len(changedFields) == 0 && input.Email == nil {
		return s.users.FindByID(ctx, input.TenantID, input.UserID)
	}

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if len(changedFields) > 0 {
			if err := s.users.Update(txCtx, user, nil); err != nil {
				return err
			}
		}
		if input.Email != nil {
			if err := s.users.UpsertPrimaryEmail(txCtx, input.TenantID, input.UserID, *input.Email); err != nil {
				return err
			}
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok && len(changedFields) > 0 {
			return pub.EnqueueCtx(txCtx, buildUserUpdatedEvent(txCtx, user, changedFields))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if err := s.cache.Delete(ctx, s.cache.UserKey(input.TenantID, input.UserID), s.cache.LLMContextKey(input.TenantID, input.UserID)); err != nil {
		slog.Warn("cache invalidation failed", "op", "patch_identity", "error", err.Error())
	}
	return s.users.FindByID(ctx, input.TenantID, input.UserID)
}

func (s *ProvisioningService) SoftDelete(ctx context.Context, tenantID, userID uuid.UUID) error {
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		// FindByID filters WHERE status != 'deleted', so a not-found error means the
		// user is already deleted. Treat as success so Keycloak event retries return 204.
		if errors.Is(err, domain.ErrUserNotFound) {
			return nil
		}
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
