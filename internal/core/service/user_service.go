package service

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/google/uuid"
)

type UpdateUserInput struct {
	DisplayName           *string
	DisplayNameOverridden *bool
	JobTitle              *string
	JobTitleOverridden    *bool
	Timezone              *string
	Locale                *string
	Phone                 *string
	Credentials           map[string]string
	ExpectedVersion       *int64
}

type UserService struct {
	users  port.UserRepository
	avail  port.AvailabilityRepository
	prefs  port.PreferencesRepository
	cache  port.Cache
	events port.EventPublisher
	db     TxRunner
}

func NewUserService(
	users port.UserRepository,
	avail port.AvailabilityRepository,
	prefs port.PreferencesRepository,
	cache port.Cache,
	events port.EventPublisher,
	db TxRunner,
) *UserService {
	return &UserService{users: users, avail: avail, prefs: prefs, cache: cache, events: events, db: db}
}

func (s *UserService) GetUser(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, *domain.Availability, error) {
	cacheKey := s.cache.UserKey(tenantID, userID)
	if cached, err := s.cache.Get(ctx, cacheKey); err == nil && cached != nil {
		return decodeCachedUserProfile(cached)
	}

	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, nil, err
	}
	avail, err := s.avail.FindByUserID(ctx, tenantID, userID)
	if err != nil {
		return nil, nil, err
	}

	if data, err := encodeCachedUserProfile(user, avail); err == nil {
		_ = s.cache.Set(ctx, cacheKey, data, cacheUserTTL())
	}
	return user, avail, nil
}

func (s *UserService) BatchGetUsers(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]*domain.User, error) {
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
				_ = s.cache.Set(ctx, s.cache.UserKey(tenantID, u.ID), data, cacheUserTTL())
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
	if input.DisplayName != nil {
		user.DisplayName = *input.DisplayName
		changed = true
	}
	if input.DisplayNameOverridden != nil {
		user.DisplayNameOverridden = *input.DisplayNameOverridden
		changed = true
	}
	if input.JobTitle != nil {
		user.JobTitle = *input.JobTitle
		changed = true
	}
	if input.JobTitleOverridden != nil {
		user.JobTitleOverridden = *input.JobTitleOverridden
		changed = true
	}
	if input.Timezone != nil {
		if err := validateTimezone(*input.Timezone); err != nil {
			return nil, err
		}
		user.Timezone = *input.Timezone
		changed = true
	}
	if input.Locale != nil {
		if err := validateLocale(*input.Locale); err != nil {
			return nil, err
		}
		user.Locale = *input.Locale
		changed = true
	}
	if input.Phone != nil {
		user.Phone = *input.Phone
		changed = true
	}
	if input.Credentials != nil {
		user.Credentials = input.Credentials
		changed = true
	}

	if !changed {
		return user, nil
	}

	var updatedUser *domain.User
	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.Update(txCtx, user, input.ExpectedVersion); err != nil {
			return err
		}
		evt := buildUserUpdatedEvent(user)
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.EnqueueCtx(txCtx, evt)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	_ = s.cache.Delete(ctx, s.cache.UserKey(tenantID, userID))
	updatedUser, err = s.users.FindByID(ctx, tenantID, userID)
	return updatedUser, err
}

func (s *UserService) GetUserForSignatureUpdate(ctx context.Context, tenantID, userID uuid.UUID, objectKey, hash string) (*domain.User, error) {
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	user.SignatureKey = objectKey
	user.SignatureImageHash = hash
	if err := s.users.Update(ctx, user, nil); err != nil {
		return nil, err
	}
	_ = s.cache.Delete(ctx, s.cache.UserKey(tenantID, userID), s.cache.SignatureKey(tenantID, userID))
	return s.users.FindByID(ctx, tenantID, userID)
}

func (s *UserService) ClearSignature(ctx context.Context, tenantID, userID uuid.UUID) error {
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	user.SignatureKey = ""
	user.SignatureImageHash = ""
	if err := s.users.Update(ctx, user, nil); err != nil {
		return err
	}
	_ = s.cache.Delete(ctx, s.cache.UserKey(tenantID, userID), s.cache.SignatureKey(tenantID, userID))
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
	// Lazy self-provision
	now := time.Now().UTC()
	newUser := &domain.User{
		ID:          rc.UserID,
		TenantID:    rc.TenantID,
		Status:      domain.UserStatusActive,
		Provisional: true,
		Timezone:    "UTC",
		Locale:      "en-US",
		Credentials: map[string]string{},
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := s.users.Upsert(ctx, newUser); err != nil {
		return nil, err
	}
	return s.users.FindByID(ctx, rc.TenantID, rc.UserID)
}
