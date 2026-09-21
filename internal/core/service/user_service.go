package service

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/google/uuid"
)

// SignatureRef is the value cached under up:sig:{tenant}:{user}. It carries
// only the fields the Approver signature GET path needs, so the internal call
// can respond without pulling the full users row from Postgres.
type SignatureRef struct {
	ObjectKey string    `json:"object_key"`
	Hash      string    `json:"hash"`
	VersionID string    `json:"version_id"`
	UpdatedAt time.Time `json:"updated_at"`
}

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
	db    port.TxRunner
	log   port.Logger // optional — see WithLogger
}

func NewUserService(
	users port.UserRepository,
	avail port.AvailabilityRepository,
	prefs port.PreferencesRepository,
	cache port.Cache,
	db port.TxRunner,
) *UserService {
	return &UserService{users: users, avail: avail, prefs: prefs, cache: cache, db: db}
}

// WithLogger attaches log so cache-degraded-path warnings route through the
// same Zap-backed sink as the rest of the service (see logCtx). Optional —
// nil is a no-op (never slog.Default()); production always injects
// platform-gincommon's logger.NewLogger.
func (s *UserService) WithLogger(log port.Logger) *UserService {
	s.log = log
	return s
}

func (s *UserService) GetUser(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, *domain.Availability, error) {
	cacheKey := s.cache.UserKey(tenantID, userID)
	if cached, err := s.cache.Get(ctx, cacheKey); err == nil && cached != nil {
		if u, a, err := decodeCachedUserProfile(cached); err == nil {
			return u, a, nil
		}
		logCtx(ctx, s.log).Warn("cache decode failed, evicting key", "op", "get_user", "key", cacheKey)
		if err := s.cache.Delete(ctx, cacheKey); err != nil {
			logCtx(ctx, s.log).Warn("cache eviction failed", "op", "get_user", "error", err.Error())
		}
	}

	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, nil, err
	}
	// Child endpoints (LLM prefs, notif prefs, signature, availability) call this
	// method as a "does the user exist?" gate. Their child rows are hard-deleted
	// on soft-delete (LLD §8.7), so returning 404 here is correct for them.
	// The directory read endpoint (GET /users/:id, LLD §5.4) uses
	// GetUserForDirectory below, which does NOT convert deleted → 404.
	if user.Status == domain.UserStatusDeleted {
		return nil, nil, domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	avail, err := s.avail.FindByUserID(ctx, tenantID, userID)
	if err != nil {
		return nil, nil, err
	}

	if data, err := encodeCachedUserProfile(user, avail); err == nil {
		if err := s.cache.Set(ctx, cacheKey, data, cacheUserTTL()); err != nil {
			logCtx(ctx, s.log).Warn("cache set failed", "op", "get_user", "error", err.Error())
		}
	}
	return user, avail, nil
}

// GetUserForDirectory returns the user profile for the LLD §5.4 directory read
// (GET /users/:id and POST /users:batch). Unlike GetUser, soft-deleted users
// are returned with their scrubbed row (status='deleted', email='deleted+<id>@invalid',
// display_name='Deleted user'). Their user_availability row is hard-deleted
// (LLD §8.7) so availability is nil for deleted users.
func (s *UserService) GetUserForDirectory(ctx context.Context, tenantID, userID uuid.UUID) (*domain.User, *domain.Availability, error) {
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, nil, err
	}
	if user.Status == domain.UserStatusDeleted {
		return user, nil, nil
	}
	avail, err := s.avail.FindByUserID(ctx, tenantID, userID)
	if err != nil {
		return nil, nil, err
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
			logCtx(ctx, s.log).Warn("cache decode failed, evicting key", "op", "batch_get_users", "key", keys[i])
			if evictErr := s.cache.Delete(ctx, keys[i]); evictErr != nil {
				logCtx(ctx, s.log).Warn("cache eviction failed", "op", "batch_get_users", "error", evictErr.Error())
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
					logCtx(ctx, s.log).Warn("cache set failed", "op", "batch_get_users", "error", err.Error())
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
	// Value-equality diff: only surface a field name in changedFields when the
	// incoming value actually differs from the stored value. Downstream Audit
	// Log + cache-invalidation consumers key off changed_fields, so a PATCH
	// that re-supplies stored values must not fabricate false-change entries.
	// The internal `changed` flag governs whether we need a DB write at all —
	// it can be true (e.g. federated override flag flipped) even when
	// changedFields is empty; in that case we UPDATE without emitting an event.

	// Federated auto-override (LLD §8.8.3): when a federated user PATCHes their
	// display_name or job_title, the corresponding _overridden flag is set to
	// true automatically unless the caller explicitly overrides it. Without
	// this, the next IdP sync would silently overwrite the user's manual edit.
	// Local-source users are unaffected — their PATCH is authoritative anyway.
	isFederated := user.Source == domain.UserSourceFederated
	if input.DisplayName != nil {
		if *input.DisplayName != user.DisplayName {
			user.DisplayName = *input.DisplayName
			changedFields = append(changedFields, domain.FieldDisplayName)
			changed = true
		}
		if isFederated && input.DisplayNameOverridden == nil && !user.DisplayNameOverridden {
			user.DisplayNameOverridden = true
			changed = true
		}
	}
	if input.DisplayNameOverridden != nil && *input.DisplayNameOverridden != user.DisplayNameOverridden {
		user.DisplayNameOverridden = *input.DisplayNameOverridden
		changed = true
		// internal flag — not surfaced in changed_fields
	}
	if input.JobTitle != nil {
		if *input.JobTitle != user.JobTitle {
			user.JobTitle = *input.JobTitle
			changedFields = append(changedFields, domain.FieldJobTitle)
			changed = true
		}
		if isFederated && input.JobTitleOverridden == nil && !user.JobTitleOverridden {
			user.JobTitleOverridden = true
			changed = true
		}
	}
	if input.JobTitleOverridden != nil && *input.JobTitleOverridden != user.JobTitleOverridden {
		user.JobTitleOverridden = *input.JobTitleOverridden
		changed = true
		// internal flag — not surfaced in changed_fields
	}
	if input.Timezone != nil {
		if err := validateTimezone(*input.Timezone); err != nil {
			return nil, err
		}
		if *input.Timezone != user.Timezone {
			user.Timezone = *input.Timezone
			changedFields = append(changedFields, domain.FieldTimezone)
			changed = true
		}
	}
	if input.Locale != nil {
		if err := validateLocale(*input.Locale); err != nil {
			return nil, err
		}
		if *input.Locale != user.Locale {
			user.Locale = *input.Locale
			changedFields = append(changedFields, domain.FieldLocale)
			changed = true
		}
	}
	if input.Phone != nil && *input.Phone != user.Phone {
		user.Phone = *input.Phone
		changedFields = append(changedFields, domain.FieldPhone)
		changed = true
	}
	if input.Credentials != nil || len(input.DeleteCredentials) > 0 {
		if user.Credentials == nil {
			user.Credentials = make(map[string]string)
		}
		credChanged := false
		for k, v := range input.Credentials {
			if existing, ok := user.Credentials[k]; !ok || existing != v {
				user.Credentials[k] = v
				credChanged = true
			}
		}
		for _, k := range input.DeleteCredentials {
			if _, ok := user.Credentials[k]; ok {
				delete(user.Credentials, k)
				credChanged = true
			}
		}
		if credChanged {
			changedFields = append(changedFields, domain.FieldCredentials)
			changed = true
		}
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
			return pub.Enqueue(txCtx, buildUserUpdatedEvent(txCtx, user, changedFields))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if err := s.cache.Delete(ctx, s.cache.UserKey(tenantID, userID), s.cache.LLMContextKey(tenantID, userID)); err != nil {
		logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "update_user", "error", err.Error())
	}
	updatedUser, err = s.users.FindByID(ctx, tenantID, userID)
	return updatedUser, err
}

// GetSignatureRef returns the user's signature object key + hash, reading the
// up:sig:{tenant}:{user} cache first and back-filling on miss (LLD §6.1).
//
// This path exists for the Approver internal GET flow, which does not need the
// full user record. Serving from the up:sig cache lets the request skip the
// heavier up:user projection entirely. A cache miss falls through to
// users.FindByID and populates up:sig with the same jittered TTL used for the
// other user caches.
//
// Returns ErrSignatureNotFound sentinel behaviour by returning ("", "", nil)
// with a boolean-style contract left to the caller — matches the existing
// user.SignatureKey == "" check pattern in the signature handler.
func (s *UserService) GetSignatureRef(ctx context.Context, tenantID, userID uuid.UUID) (SignatureRef, error) {
	sigKey := s.cache.SignatureKey(tenantID, userID)
	if raw, err := s.cache.Get(ctx, sigKey); err == nil && raw != nil {
		var ref SignatureRef
		if uerr := json.Unmarshal(raw, &ref); uerr == nil {
			return ref, nil
		}
		// Corrupt cache entry — evict and fall through to DB.
		logCtx(ctx, s.log).Warn("signature cache decode failed, evicting", "op", "get_signature_ref")
		_ = s.cache.Delete(ctx, sigKey)
	}

	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return SignatureRef{}, err
	}
	// LLD §8.7 K2: signature_key stays populated while signature_erasure_pending=true
	// so the reconciler CronJob can version-erase the S3 object. Read-path gate:
	// mask the key from callers during the erasure window so no one can retrieve
	// the object between DELETE and the reconciler run.
	if user.SignatureErasurePending {
		return SignatureRef{}, nil
	}
	ref := SignatureRef{
		ObjectKey: user.SignatureKey,
		Hash:      user.SignatureImageHash,
		VersionID: user.SignatureVersionID,
		UpdatedAt: user.UpdatedAt,
	}

	// Only cache populated refs — a missing signature does not need a cache
	// entry (the users record is small enough to re-check cheaply, and
	// caching an empty ref would suppress the 404 path if the row is later
	// deleted without invalidating this key).
	if ref.ObjectKey != "" {
		if data, mErr := json.Marshal(ref); mErr == nil {
			if setErr := s.cache.Set(ctx, sigKey, data, cacheTTL(CacheBaseTTL)); setErr != nil {
				logCtx(ctx, s.log).Warn("signature cache set failed", "op", "get_signature_ref", "error", setErr.Error())
			}
		}
	}
	return ref, nil
}

func (s *UserService) GetUserForSignatureUpdate(ctx context.Context, tenantID, userID uuid.UUID, objectKey, hash, versionID string, expectedVersion *int64) (*domain.User, bool, error) {
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, false, err
	}
	isNew := user.SignatureKey == ""
	user.SignatureKey = objectKey
	user.SignatureImageHash = hash
	user.SignatureVersionID = versionID

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.Update(txCtx, user, expectedVersion); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.Enqueue(txCtx, buildUserFieldsUpdatedEvent(txCtx, tenantID, userID, []string{domain.FieldSignatureKey, domain.FieldSignatureImageHash, domain.FieldSignatureVersionID}))
		}
		return nil
	})
	if err != nil {
		return nil, false, err
	}

	if err := s.cache.Delete(ctx, s.cache.UserKey(tenantID, userID), s.cache.SignatureKey(tenantID, userID)); err != nil {
		logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "signature_update", "error", err.Error())
	}
	updated, err := s.users.FindByID(ctx, tenantID, userID)
	return updated, isNew, err
}

func (s *UserService) ClearSignature(ctx context.Context, tenantID, userID uuid.UUID) error {
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	// LLD §8.7 K2: preserve signature_key + signature_image_hash while
	// signature_erasure_pending=true so the reconciler CronJob knows which S3
	// object to erase (version-aware, primary + replica). Both fields are
	// cleared by ClearSignatureErasurePending only after the S3 erasure is
	// confirmed. Read-path gating (signature_handler + LLM-context service)
	// treats pending=true as "signature is gone" so callers can't retrieve
	// the object during the erasure window.
	//
	// Guard: no-op DELETE on a user with no signature must not enqueue a
	// spurious erasure task.
	if user.SignatureKey == "" {
		return nil
	}
	user.SignatureErasurePending = true

	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.Update(txCtx, user, nil); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.Enqueue(txCtx, buildUserFieldsUpdatedEvent(txCtx, tenantID, userID, []string{domain.FieldSignatureKey, domain.FieldSignatureImageHash}))
		}
		return nil
	})
	if err != nil {
		return err
	}

	if err := s.cache.Delete(ctx, s.cache.UserKey(tenantID, userID), s.cache.SignatureKey(tenantID, userID)); err != nil {
		logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "clear_signature", "error", err.Error())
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
		logCtx(ctx, s.log).Warn("provision lock unavailable — proceeding without lock",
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
			return pub.Enqueue(txCtx, buildUserProvisionedEvent(txCtx, newUser))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if err := s.cache.Delete(ctx, s.cache.UserKey(rc.TenantID, rc.UserID)); err != nil {
		logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "ensure_self_provisioned", "error", err.Error())
	}
	return s.users.FindByID(ctx, rc.TenantID, rc.UserID)
}
