package service

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/google/uuid"
)

const batchGetMaxIDs = 200

type UpdateUserInput struct {
	DisplayName           *string
	DisplayNameOverridden *bool
	JobTitle              *string
	JobTitleOverridden    *bool
	Timezone              *string
	Locale                *string
	Phone                 *string
	Credentials           map[string]string
	DeleteCredentials     []string
	ExpectedVersion       *int64
}

type UserService struct {
	users port.UserRepository
	avail port.AvailabilityRepository
	prefs port.PreferencesRepository
	cache port.Cache
	db    TxRunner
}

func NewUserService(
	users port.UserRepository,
	avail port.AvailabilityRepository,
	prefs port.PreferencesRepository,
	cache port.Cache,
	db TxRunner,
) *UserService {
	return &UserService{users: users, avail: avail, prefs: prefs, cache: cache, db: db}
}

func (s *UserService) GetUser(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, *domain.Availability, error) {
	cacheKey := s.cache.UserKey(tenantID, userID)
	if cached, err := s.cache.Get(ctx, cacheKey); err == nil && cached != nil {
		if u, a, err := decodeCachedUserProfile(cached); err == nil {
			return u, a, nil
		}
		slog.Warn("cache decode failed, evicting key", "op", "get_user", "key", cacheKey)
		if err := s.cache.Delete(ctx, cacheKey); err != nil {
			slog.Warn("cache eviction failed", "op", "get_user", "error", err.Error())
		}
	}

	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, nil, err
	}
	if user.Status == domain.UserStatusDeleted {
		return nil, nil, domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	avail, err := s.avail.FindByUserID(ctx, tenantID, userID)
	if err != nil {
		return nil, nil, err
	}

	if data, err := encodeCachedUserProfile(user, avail); err == nil {
		if err := s.cache.Set(ctx, cacheKey, data, cacheUserTTL()); err != nil {
			slog.Warn("cache set failed", "op", "get_user", "error", err.Error())
		}
	}
	return user, avail, nil
}

func (s *UserService) BatchGetUsers(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
	if len(ids) > batchGetMaxIDs {
		return nil, fmt.Errorf("batch size %d exceeds maximum of %d", len(ids), batchGetMaxIDs)
	}
	keys := make([]string, len(ids))
	for i, id := range ids {
		keys[i] = s.cache.UserKey(tenantID, id)
	}

	cached, _ := s.cache.MGet(ctx, keys)
	missIDs := make([]uuid.UUID, 0, len(ids))
	results := make(map[uuid.UUID]*domain.User, len(ids))

	for i, raw := range cached {
		if raw == nil {
			missIDs = append(missIDs, ids[i])
			continue
		}
		u, _, err := decodeCachedUserProfile(raw)
		if err == nil {
			results[ids[i]] = u
		} else {
			missIDs = append(missIDs, ids[i])
			slog.Warn("cache decode failed, evicting key", "op", "batch_get_users", "key", keys[i])
			if evictErr := s.cache.Delete(ctx, keys[i]); evictErr != nil {
				slog.Warn("cache eviction failed", "op", "batch_get_users", "error", evictErr.Error())
			}
		}
	}

	if len(missIDs) > 0 {
		dbUsers, err := s.users.FindManyByIDs(ctx, tenantID, missIDs)
		if err != nil {
			return nil, err
		}
		for _, u := range dbUsers {
			results[u.ID] = u
			if data, err := encodeCachedUserProfile(u, nil); err == nil {
				if err := s.cache.Set(ctx, s.cache.UserKey(tenantID, u.ID), data, cacheUserTTL()); err != nil {
					slog.Warn("cache set failed", "op", "batch_get_users", "error", err.Error())
				}
			}
		}
	}

	// Return in request order
	out := make([]*domain.User, 0, len(ids))
	for _, id := range ids {
		if u, ok := results[id]; ok {
			out = append(out, u)
		}
	}
	return out, nil
}

func (s *UserService) UpdateUser(ctx context.Context, tenantID, userID uuid.UUID, input UpdateUserInput) (*domain.User, error) {
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}

	changed := false
	var changedFields []string
	if input.DisplayName != nil {
		user.DisplayName = *input.DisplayName
		changed = true
		changedFields = append(changedFields, domain.FieldDisplayName)
	}
	if input.DisplayNameOverridden != nil {
		user.DisplayNameOverridden = *input.DisplayNameOverridden
		changed = true
		// internal flag — not surfaced in changed_fields
	}
	if input.JobTitle != nil {
		user.JobTitle = *input.JobTitle
		changed = true
		changedFields = append(changedFields, domain.FieldJobTitle)
	}
	if input.JobTitleOverridden != nil {
		user.JobTitleOverridden = *input.JobTitleOverridden
		changed = true
		// internal flag — not surfaced in changed_fields
	}
	if input.Timezone != nil {
		if err := validateTimezone(*input.Timezone); err != nil {
			return nil, err
		}
		user.Timezone = *input.Timezone
		changed = true
		changedFields = append(changedFields, domain.FieldTimezone)
	}
	if input.Locale != nil {
		if err := validateLocale(*input.Locale); err != nil {
			return nil, err
		}
		user.Locale = *input.Locale
		changed = true
		changedFields = append(changedFields, domain.FieldLocale)
	}
	if input.Phone != nil {
		user.Phone = *input.Phone
		changed = true
		changedFields = append(changedFields, domain.FieldPhone)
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
		changed = true
		changedFields = append(changedFields, domain.FieldCredentials)
	}

	if !changed {
		return user, nil
	}

	var updatedUser *domain.User
	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.Update(txCtx, user, input.ExpectedVersion); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok && len(changedFields) > 0 {
			return pub.EnqueueCtx(txCtx, buildUserUpdatedEvent(txCtx, user, changedFields))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if err := s.cache.Delete(ctx, s.cache.UserKey(tenantID, userID), s.cache.LLMContextKey(tenantID, userID)); err != nil {
		slog.Warn("cache invalidation failed", "op", "update_user", "error", err.Error())
	}
	updatedUser, err = s.users.FindByID(ctx, tenantID, userID)
	return updatedUser, err
}

func (s *UserService) GetUserForSignatureUpdate(ctx context.Context, tenantID, userID uuid.UUID, objectKey, hash string, expectedVersion *int64) (*domain.User, bool, error) {
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, false, err
	}
	isNew := user.SignatureKey == ""
	user.SignatureKey = objectKey
	user.SignatureImageHash = hash

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.Update(txCtx, user, expectedVersion); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.EnqueueCtx(txCtx, buildUserFieldsUpdatedEvent(txCtx, tenantID, userID, []string{domain.FieldSignatureKey, domain.FieldSignatureImageHash}))
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}

	if err := s.cache.Delete(ctx, s.cache.UserKey(tenantID, userID), s.cache.SignatureKey(tenantID, userID)); err != nil {
		slog.Warn("cache invalidation failed", "op", "signature_update", "error", err.Error())
	}
	updated, err := s.users.FindByID(ctx, tenantID, userID)
	return updated, isNew, err
}

func (s *UserService) ClearSignature(ctx context.Context, tenantID, userID uuid.UUID) error {
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	user.SignatureKey = ""
	user.SignatureImageHash = ""

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.Update(txCtx, user, nil); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.EnqueueCtx(txCtx, buildUserFieldsUpdatedEvent(txCtx, tenantID, userID, []string{domain.FieldSignatureKey, domain.FieldSignatureImageHash}))
		}
		return nil
	})
	if err != nil {
		return err
	}

	if err := s.cache.Delete(ctx, s.cache.UserKey(tenantID, userID), s.cache.SignatureKey(tenantID, userID)); err != nil {
		slog.Warn("cache invalidation failed", "op", "clear_signature", "error", err.Error())
	}
	return nil
}

func (s *UserService) EnsureSelfProvisioned(ctx context.Context, rc *requestctx.RequestContext) (*domain.User, error) {
	user, err := s.users.FindByID(ctx, rc.TenantID, rc.UserID)
	if err == nil {
		return user, nil
	}
	if !isDomainError(err, domain.ErrUserNotFound) {
		return nil, err
	}

	// Distributed lock prevents two concurrent requests from both entering the
	// provision path and emitting duplicate UserProvisioned events. The loser
	// re-reads the DB row the winner created.
	lockKey := "provision:lock:" + rc.UserID.String()
	acquired, lockErr := s.cache.SetNX(ctx, lockKey, []byte("1"), 30*time.Second)
	if lockErr != nil {
		// Cache is unavailable — proceed without the lock. Worst case is a rare duplicate
		// UserProvisioned event, which is far less harmful than returning 404 to a valid user.
		slog.Warn("provision lock unavailable — proceeding without lock",
			"user_id", rc.UserID.String(), "error", lockErr.Error())
	} else if !acquired {
		// Another goroutine holds the lock and is provisioning this user right now.
		// Re-read the row the winner created (or return ErrUserNotFound to retry next request).
		return s.users.FindByID(ctx, rc.TenantID, rc.UserID)
	} else {
		defer s.cache.Delete(ctx, lockKey) //nolint:errcheck
	}

	// Lazy self-provision: create the user, seed availability and LLM preference
	// defaults, and publish UserProvisioned — all in one transaction.
	now := time.Now().UTC()
	newUser := &domain.User{
		ID:       rc.UserID,
		TenantID: rc.TenantID,
		// Provisional placeholder: unique per user, tenant-scoped unique index is
		// on (tenant_id, email) so two concurrent self-provisions in the same tenant
		// would collide on email="" — use a UUID-derived address to prevent that.
		Email:       strPtr("provisional+" + rc.UserID.String() + "@invalid"),
		Status:      domain.UserStatusActive,
		Source:      domain.UserSourceLocal,
		Provisional: true,
		Timezone:    "UTC",
		Locale:      "en-US",
		Credentials: map[string]string{},
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.Upsert(txCtx, newUser); err != nil {
			return err
		}
		if err := s.avail.Upsert(txCtx, &domain.Availability{
			UserID:    rc.UserID,
			TenantID:  rc.TenantID,
			Status:    domain.AvailabilityAvailable,
			UpdatedAt: now,
		}, nil); err != nil {
			return err
		}
		if err := s.prefs.UpsertLLMPrefs(txCtx, &domain.LLMPreferences{
			UserID:    rc.UserID,
			TenantID:  rc.TenantID,
			UpdatedAt: now,
		}, nil); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.EnqueueCtx(txCtx, buildUserProvisionedEvent(txCtx, newUser))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if err := s.cache.Delete(ctx, s.cache.UserKey(rc.TenantID, rc.UserID)); err != nil {
		slog.Warn("cache invalidation failed", "op", "ensure_self_provisioned", "error", err.Error())
	}
	return s.users.FindByID(ctx, rc.TenantID, rc.UserID)
}
