package service

import (
	"context"
	"errors"
	"fmt"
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
	// EventTime is the IdP webhook envelope timestamp. When set, the service
	// applies the patch only if EventTime > users.last_idp_sync_at (LLD
	// §8.8.16 recency guard). nil disables the guard for callers that do not
	// have an authoritative event_time (currently: no callers — all IdP
	// paths carry it).
	EventTime *time.Time
}

type ProvisioningService struct {
	users       port.UserRepository
	avail       port.AvailabilityRepository
	prefs       port.PreferencesRepository
	cache       port.Cache
	objectStore port.ObjectStore
	db          TxRunner
}

func NewProvisioningService(
	users port.UserRepository,
	avail port.AvailabilityRepository,
	prefs port.PreferencesRepository,
	cache port.Cache,
	objectStore port.ObjectStore,
	db TxRunner,
) *ProvisioningService {
	return &ProvisioningService{
		users: users, avail: avail, prefs: prefs,
		cache: cache, objectStore: objectStore, db: db,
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
		logCtx(ctx).Warn("cache invalidation failed", "op", "provision", "error", err.Error())
	}
	return s.users.FindByID(ctx, input.TenantID, input.UserID)
}

// PatchIdentityResult reports the outcome of PatchIdentity so the handler can
// distinguish successful applies from silent recency-guard skips (needed to
// emit iam_stale_idp_sync_skipped_total per LLD §11.2).
type PatchIdentityResult struct {
	User    *domain.User
	Skipped bool // true when input.EventTime <= User.LastIdpSyncAt (LLD §8.8.16 L2)
}

func (s *ProvisioningService) PatchIdentity(ctx context.Context, input PatchIdentityInput) (*PatchIdentityResult, error) {
	user, err := s.users.FindByID(ctx, input.TenantID, input.UserID)
	if err != nil {
		return nil, err
	}

	// Recency guard (LLD §8.8.16 L2): reject out-of-order IdP webhooks.
	// event_time <= last_idp_sync_at means a later change has already been
	// applied; silently skip so `users.email` never regresses to a stale value.
	if input.EventTime != nil && user.LastIdpSyncAt != nil && !input.EventTime.After(*user.LastIdpSyncAt) {
		return &PatchIdentityResult{User: user, Skipped: true}, nil
	}

	// Capture the previous status so we can detect a transition to `disabled`
	// after the write commits — LLD §8.8.16 K1 requires the inbound-delegate
	// sweep on that transition.
	prevStatus := user.Status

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
	if len(changedFields) == 0 && input.Email == nil && input.EventTime == nil {
		return &PatchIdentityResult{User: user}, nil
	}

	// Delegate sweep must be co-transactional with the status change per LLD
	// §8.8.16 K1: the users UPDATE, ClearInboundDelegates, and per-delegator
	// UserAvailabilityChanged events all commit together or roll back together.
	// A crash between commit and sweep would leave dashboards showing
	// "delegating to Disabled user" indefinitely.
	sweepDelegates := input.Status != nil && *input.Status == domain.UserStatusDisabled && prevStatus != domain.UserStatusDisabled
	var affectedDelegators []uuid.UUID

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
		// Stamp the applied event_time so subsequent stale webhooks are rejected.
		if input.EventTime != nil {
			if err := s.users.TouchLastIdpSync(txCtx, input.TenantID, input.UserID, *input.EventTime); err != nil {
				return err
			}
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok && len(changedFields) > 0 {
			if err := pub.EnqueueCtx(txCtx, buildUserUpdatedEvent(txCtx, user, changedFields)); err != nil {
				return err
			}
		}
		if sweepDelegates {
			delegators, err := s.sweepInboundDelegatesTx(txCtx, input.TenantID, input.UserID, "patch_identity_disabled")
			if err != nil {
				return err
			}
			affectedDelegators = delegators
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Post-commit cache invalidation for delegators (best-effort).
	if len(affectedDelegators) > 0 {
		s.invalidateDelegatorCaches(ctx, input.TenantID, affectedDelegators, "patch_identity_disabled")
	}

	// Invalidate the user-scoped cache keys. up:sig is included so that a
	// disabled user's internal signature-URL reads (Approver service) fetch
	// fresh state — otherwise the cached ref could serve up to the 600s TTL
	// after the user is no longer usable.
	if err := s.cache.Delete(ctx,
		s.cache.UserKey(input.TenantID, input.UserID),
		s.cache.LLMContextKey(input.TenantID, input.UserID),
		s.cache.SignatureKey(input.TenantID, input.UserID),
	); err != nil {
		logCtx(ctx).Warn("cache invalidation failed", "op", "patch_identity", "error", err.Error())
	}
	fresh, err := s.users.FindByID(ctx, input.TenantID, input.UserID)
	if err != nil {
		return nil, err
	}
	return &PatchIdentityResult{User: fresh}, nil
}

// sweepInboundDelegatesTx runs the LLD §8.7/§8.8.16 delegate-pointer sweep
// INSIDE the caller's transaction: ClearInboundDelegates + one
// UserAvailabilityChanged event per affected delegator, all committed atomically
// with the users UPDATE that triggered the sweep. Returns the affected
// delegator IDs so the caller can invalidate their caches post-commit.
//
// Cache invalidation is intentionally NOT done here — it must happen after the
// transaction commits (otherwise the cache could be populated from a fresh
// read before the row change becomes visible to other transactions and we'd
// end up caching stale data).
func (s *ProvisioningService) sweepInboundDelegatesTx(txCtx context.Context, tenantID, targetUserID uuid.UUID, op string) ([]uuid.UUID, error) {
	if s.avail == nil {
		return nil, nil
	}
	affected, err := s.avail.ClearInboundDelegates(txCtx, tenantID, targetUserID)
	if err != nil {
		return nil, fmt.Errorf("clear inbound delegates (%s): %w", op, err)
	}
	if len(affected) == 0 {
		return nil, nil
	}

	// Emit UserAvailabilityChanged for each affected delegator so downstream
	// consumers (AuthZ enrichment, Workflow) see the cleared pointer. Enqueue
	// via the tx-bound publisher so events commit atomically with the write.
	pub, ok := port.EventPublisherFromContext(txCtx)
	if !ok {
		// No publisher in tx context — services layer is misconfigured.
		// Log and continue; the sweep still committed but events are lost.
		logCtx(txCtx).Warn("inbound delegate sweep: no tx-bound publisher — events dropped", "op", op, "count", len(affected))
		return affected, nil
	}
	for _, uid := range affected {
		evt := buildUserAvailabilityChangedEvent(txCtx, &domain.Availability{
			UserID:   uid,
			TenantID: tenantID,
			Status:   domain.AvailabilityAvailable,
		})
		if err := pub.EnqueueCtx(txCtx, evt); err != nil {
			return affected, fmt.Errorf("enqueue availability event for delegator %s (%s): %w", uid, op, err)
		}
	}
	return affected, nil
}

// invalidateDelegatorCaches drops the cache entries for the affected
// delegators post-commit so the next dashboard read pulls fresh state.
// Best-effort — cache failures do not roll back the sweep. Callers must
// guard on len(affected) > 0 before invoking (see PatchIdentity/SoftDelete).
func (s *ProvisioningService) invalidateDelegatorCaches(ctx context.Context, tenantID uuid.UUID, affected []uuid.UUID, op string) {
	keys := make([]string, 0, len(affected)*2)
	for _, uid := range affected {
		keys = append(keys, s.cache.UserKey(tenantID, uid), s.cache.LLMContextKey(tenantID, uid))
	}
	if err := s.cache.Delete(ctx, keys...); err != nil {
		logCtx(ctx).Warn("inbound delegate sweep: cache invalidation failed", "op", op, "error", err.Error())
	}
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

	signatureKey := user.SignatureKey

	// LLD §8.7 J1: the users UPDATE, UserDeleted event, ClearInboundDelegates,
	// and per-delegator UserAvailabilityChanged events must all commit
	// atomically. A crash between the primary write and the delegate sweep
	// would leave dangling delegate_id pointers at a scrubbed identity —
	// dashboards would then display "delegating to Deleted user".
	var affectedDelegators []uuid.UUID
	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.users.SoftDelete(txCtx, tenantID, userID); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			if err := pub.EnqueueCtx(txCtx, buildUserDeletedEvent(txCtx, tenantID, userID)); err != nil {
				return err
			}
		}
		delegators, err := s.sweepInboundDelegatesTx(txCtx, tenantID, userID, "soft_delete")
		if err != nil {
			return err
		}
		affectedDelegators = delegators
		return nil
	})
	if err != nil {
		return err
	}

	// GDPR erasure of the S3 object is now the reconciler's responsibility
	// (LLD §8.7 K2, §13). SoftDelete on the users row already set
	// signature_erasure_pending = true; the reconciler CronJob (see
	// cmd/reconciler and Helm signature-erasure template) will enumerate all
	// versions in primary + CRR replica, delete them, and clear the flag.
	// Retaining the previous best-effort DeleteObject here would race with the
	// reconciler and mask true version-count failures — so it has been removed.
	_ = signatureKey

	// Post-commit cache invalidation for the deleted user and for every
	// delegator whose pointer was cleared inside the same tx.
	if len(affectedDelegators) > 0 {
		s.invalidateDelegatorCaches(ctx, tenantID, affectedDelegators, "soft_delete")
	}
	keys := []string{
		s.cache.UserKey(tenantID, userID),
		s.cache.LLMContextKey(tenantID, userID),
		s.cache.LLMPrefsKey(tenantID, userID),
		s.cache.SignatureKey(tenantID, userID),
		s.cache.NotifPrefsKey(tenantID, userID),
	}
	if err := s.cache.Delete(ctx, keys...); err != nil {
		logCtx(ctx).Warn("cache invalidation failed", "op", "soft_delete", "error", err.Error())
	}
	return nil
}
