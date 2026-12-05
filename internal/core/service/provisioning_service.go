package service

import (
	"context"
	"errors"
	"fmt"
	"maps"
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
	// EventTime seeds last_idp_sync_at at provision time so PatchIdentity's
	// recency guard is effective from the very first provision (EC-4 fix).
	// Forwarded by iam-event-consumer from the Keycloak webhook envelope.
	EventTime *time.Time
	// InvitedBy is the user who sent the accepted invitation, forwarded by the
	// caller; carried into UserProvisioned.invited_by (C-IAM-2). Optional.
	InvitedBy *uuid.UUID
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
	users        port.UserRepository
	avail        port.AvailabilityRepository
	prefs        port.PreferencesRepository
	cache        port.Cache
	objectStore  port.ObjectStore
	db           port.TxRunner
	log          port.Logger           // optional — see WithLogger
	tenantLister port.TenantUserLister // optional — see WithTenantScrubbing
}

func NewProvisioningService(
	users port.UserRepository,
	avail port.AvailabilityRepository,
	prefs port.PreferencesRepository,
	cache port.Cache,
	objectStore port.ObjectStore,
	db port.TxRunner,
) *ProvisioningService {
	return &ProvisioningService{
		users: users, avail: avail, prefs: prefs,
		cache: cache, objectStore: objectStore, db: db,
	}
}

// WithLogger attaches log so cache-degraded-path warnings route through the
// same Zap-backed sink as the rest of the service (see logCtx). Optional —
// nil is a no-op (never slog.Default()); production always injects
// platform-gincommon's logger.NewLogger.
func (s *ProvisioningService) WithLogger(log port.Logger) *ProvisioningService {
	s.log = log
	return s
}

// WithTenantScrubbing attaches the enumerator ScrubTenant (GAP-02) needs to
// walk every user in a tenant. Optional — nil is the default, in which case
// ScrubTenant returns an error rather than silently no-op'ing (unlike
// WithLogger, there's no safe degraded behavior for "enumerate all users to
// delete": skipping it silently would look like a successful tenant purge
// that never happened).
func (s *ProvisioningService) WithTenantScrubbing(lister port.TenantUserLister) *ProvisioningService {
	s.tenantLister = lister
	return s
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
		pub, hasPub := port.EventPublisherFromContext(txCtx)
		if existing == nil {
			// Insert, not upsert: of two concurrent creates (a replayed
			// webhook without an Idempotency-Key, or a first-login stub) only
			// the inserter seeds defaults and announces UserProvisioned.
			inserted, err := s.users.Insert(txCtx, user)
			if err != nil {
				return err
			}
			if inserted {
				if err := s.users.UpsertPrimaryEmail(txCtx, input.TenantID, input.UserID, input.Email); err != nil {
					return err
				}
				if err := s.avail.Upsert(txCtx, &domain.Availability{
					UserID:    input.UserID,
					TenantID:  input.TenantID,
					Status:    domain.AvailabilityAvailable,
					UpdatedAt: now,
				}, nil); err != nil {
					return err
				}
				if err := s.prefs.UpsertLLMPrefs(txCtx, &domain.LLMPreferences{
					UserID:    input.UserID,
					TenantID:  input.TenantID,
					UpdatedAt: now,
				}, nil); err != nil {
					return err
				}
				// Seed the recency guard in the same tx, so it cannot be left
				// unset by a failure after the commit (an out-of-order webhook
				// would then win).
				if input.EventTime != nil {
					if err := s.users.TouchLastIdpSync(txCtx, input.TenantID, input.UserID, *input.EventTime); err != nil {
						return err
					}
				}
				if hasPub {
					return pub.Enqueue(txCtx, buildUserProvisionedEvent(txCtx, user, input.InvitedBy))
				}
				return nil
			}
			// Lost the insert race: the row now exists — enrich it below.
		}

		// Enriching an existing row (normally the lazy self-provision stub).
		// Lock it and re-read inside the tx: a soft-delete that committed
		// since the snapshot must stop us (otherwise UpsertPrimaryEmail's
		// trigger would write the real email back into the scrubbed row), and
		// the diff and the event must describe the row as it is now.
		if _, err := s.users.LockLive(txCtx, input.TenantID, input.UserID, true); err != nil {
			return err
		}
		current, err := s.users.FindByID(txCtx, input.TenantID, input.UserID)
		if err != nil {
			return err
		}
		if !current.Provisional {
			// A concurrent full provision already won: idempotent replay.
			return nil
		}
		// Enrichment carries identity, never status (the repository's
		// conflict branch does not write it either): a stub disabled by an
		// IdP PATCH that overtook its create webhook must stay disabled.
		user.Status = current.Status
		if err := s.users.Upsert(txCtx, user); err != nil {
			return err
		}
		if err := s.users.UpsertPrimaryEmail(txCtx, input.TenantID, input.UserID, input.Email); err != nil {
			return err
		}
		if input.EventTime != nil {
			if err := s.users.TouchLastIdpSync(txCtx, input.TenantID, input.UserID, *input.EventTime); err != nil {
				return err
			}
		}
		// The stub already announced UserProvisioned (with a placeholder
		// email); a second one would read as "new user" downstream. The real
		// identity arriving is an update of that user. Availability and LLM
		// preferences are not reseeded — the user may have set them since
		// the stub was created.
		if changed := provisionEnrichedFields(current, user); hasPub && len(changed) > 0 {
			return pub.Enqueue(txCtx, buildUserUpdatedEvent(txCtx, user, changed, current.Email))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if err := s.cache.Invalidate(ctx, s.cache.UserKey(input.TenantID, input.UserID)); err != nil {
		logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "provision", "error", err.Error())
	}
	u, err := s.users.FindByID(ctx, input.TenantID, input.UserID)
	if err == nil {
		logCtx(ctx, s.log).Info("user provisioned",
			"user_id", input.UserID.String(), "tenant_id", input.TenantID.String(), "source", input.Source)
	}
	return u, err
}

// provisionEnrichedFields lists the identity fields a provision changed on a
// provisional stub (UserUpdated changed_fields vocabulary).
func provisionEnrichedFields(stub, enriched *domain.User) []string {
	var changed []string
	if stub.Email == nil || enriched.Email == nil || *stub.Email != *enriched.Email {
		changed = append(changed, domain.FieldEmail)
	}
	if stub.Username != enriched.Username {
		changed = append(changed, domain.FieldUsername)
	}
	if stub.DisplayName != enriched.DisplayName {
		changed = append(changed, domain.FieldDisplayName)
	}
	if stub.JobTitle != enriched.JobTitle {
		changed = append(changed, domain.FieldJobTitle)
	}
	if !maps.Equal(stub.Credentials, enriched.Credentials) {
		changed = append(changed, domain.FieldCredentials)
	}
	return changed
}

// PatchIdentityResult reports the outcome of PatchIdentity so the handler can
// distinguish successful applies from silent recency-guard skips (needed to
// emit iam_user_profile_stale_idp_sync_skipped_total per LLD §11.2).
type PatchIdentityResult struct {
	User    *domain.User
	Skipped bool // true when input.EventTime <= User.LastIdpSyncAt (LLD §8.8.16 L2)
}

func (s *ProvisioningService) PatchIdentity(ctx context.Context, input PatchIdentityInput) (*PatchIdentityResult, error) {
	// Each attempt re-reads the row, so on a lost race the recency guard and
	// the field diff are re-evaluated against the newer commit: of two
	// concurrent webhooks the older one is skipped instead of committing last
	// over the newer one.
	return retryOnVersionConflict(nil, func() (*PatchIdentityResult, error) {
		return s.patchIdentityOnce(ctx, input)
	})
}

func (s *ProvisioningService) patchIdentityOnce(ctx context.Context, input PatchIdentityInput) (*PatchIdentityResult, error) {
	user, err := s.users.FindByID(ctx, input.TenantID, input.UserID)
	if err != nil {
		return nil, err
	}
	// Terminal-state guard: `deleted` never transitions back (LLD §5.4 line 559).
	// FindByID returns soft-deleted rows by design (dashboards/audit views need
	// them), so without this check a reordered/replayed PATCH — e.g. a stale
	// {"status":"active"} webhook that arrives after the delete — would flip
	// status away from 'deleted' while deleted_at stays set, producing a
	// partially-undead row. Mirrors the identical guard in Provision (above)
	// and UserService.GetUser (user_service.go).
	if user.Status == domain.UserStatusDeleted {
		return nil, domain.NewError(domain.ErrUserNotFound, "user not found")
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
	prevEmail := user.Email // before the diff below overwrites it (UserUpdated.previous_email)

	// Value-equality diff: only surface a field in changedFields when the
	// incoming value actually differs from the stored value. Prevents
	// UserUpdated events with false-change entries when an IdP webhook
	// replays identical attributes (LLD §8.8.16 already dedupes exact
	// replays via last_idp_sync_at, but two distinct webhooks can still
	// carry overlapping unchanged fields).
	//
	// emailChanged also gates UpsertPrimaryEmail below — without it, an
	// identical-value email PATCH still soft-deletes the current user_emails
	// row and reinserts it, causing the sync_primary_email trigger to fire
	// two spurious mirror UPDATEs (Case 2 → NULL, Case 1 → same value) and
	// bump record_version by 2 for a no-op change.
	var changedFields []string
	emailChanged := false
	if input.Email != nil {
		if user.Email == nil || *input.Email != *user.Email {
			user.Email = input.Email
			changedFields = append(changedFields, domain.FieldEmail)
			emailChanged = true
		}
	}
	if input.Username != nil && *input.Username != user.Username {
		user.Username = *input.Username
		changedFields = append(changedFields, domain.FieldUsername)
	}
	// Respect _overridden flags: only record a change when the value was actually applied.
	if input.DisplayName != nil && !user.DisplayNameOverridden && *input.DisplayName != user.DisplayName {
		user.DisplayName = *input.DisplayName
		changedFields = append(changedFields, domain.FieldDisplayName)
	}
	if input.JobTitle != nil && !user.JobTitleOverridden && *input.JobTitle != user.JobTitle {
		user.JobTitle = *input.JobTitle
		changedFields = append(changedFields, domain.FieldJobTitle)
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
		}
	}
	if input.Status != nil && *input.Status != user.Status {
		user.Status = *input.Status
		changedFields = append(changedFields, domain.FieldStatus)
	}

	// Skip the write entirely when nothing changed — avoids spurious UserUpdated
	// events with empty changed_fields that would confuse downstream consumers.
	// A same-value email PATCH now short-circuits here (previously input.Email
	// != nil forced the tx to run and UpsertPrimaryEmail to fire).
	if len(changedFields) == 0 && input.EventTime == nil {
		return &PatchIdentityResult{User: user}, nil
	}

	// Delegate sweep must be co-transactional with the status change per LLD
	// §8.8.16 K1: the users UPDATE, ClearInboundDelegates, and per-delegator
	// UserAvailabilityChanged events all commit together or roll back together.
	// A crash between commit and sweep would leave dashboards showing
	// "delegating to Disabled user" indefinitely.
	sweepDelegates := input.Status != nil && *input.Status == domain.UserStatusDisabled && prevStatus != domain.UserStatusDisabled
	var affectedDelegators []uuid.UUID

	// Fold last_idp_sync_at into the Update statement when the same PATCH also
	// carries identity changes — halves the record_version bump count for the
	// common "IdP webhook applies email + display_name + event_time" flow.
	// Update's SQL uses COALESCE on last_idp_sync_at so nil = don't touch;
	// setting it here advances the high-water mark in the same statement that
	// writes the identity fields, so touch_row fires once instead of twice.
	if input.EventTime != nil && len(changedFields) > 0 {
		user.LastIdpSyncAt = input.EventTime
	}
	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if len(changedFields) > 0 {
			if err := s.users.Update(txCtx, user, nil); err != nil {
				return err
			}
		}
		if emailChanged {
			if err := s.users.UpsertPrimaryEmail(txCtx, input.TenantID, input.UserID, *input.Email); err != nil {
				return err
			}
		}
		// Only stamp separately when Update didn't already advance it — i.e.
		// when there were no identity-column changes to fold into.
		if input.EventTime != nil && len(changedFields) == 0 {
			if err := s.users.TouchLastIdpSync(txCtx, input.TenantID, input.UserID, *input.EventTime); err != nil {
				return err
			}
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok && len(changedFields) > 0 {
			if err := pub.Enqueue(txCtx, buildUserUpdatedEvent(txCtx, user, changedFields, prevEmail)); err != nil {
				return err
			}
			if user.Status != prevStatus {
				if err := pub.Enqueue(txCtx, buildUserStatusChangedEvent(txCtx, user, prevStatus)); err != nil {
					return err
				}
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
	// fresh state — otherwise the cached ref could serve up to the ~300s
	// (CacheBaseTTL, jittered) TTL after the user is no longer usable.
	if err := s.cache.Invalidate(ctx,
		s.cache.UserKey(input.TenantID, input.UserID),
		s.cache.LLMContextKey(input.TenantID, input.UserID),
		s.cache.SignatureKey(input.TenantID, input.UserID),
	); err != nil {
		logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "patch_identity", "error", err.Error())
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
	cleared, err := s.avail.ClearInboundDelegates(txCtx, tenantID, targetUserID)
	if err != nil {
		return nil, fmt.Errorf("clear inbound delegates (%s): %w", op, err)
	}
	if len(cleared) == 0 {
		return nil, nil
	}
	affected := make([]uuid.UUID, len(cleared))
	for i, a := range cleared {
		affected[i] = a.UserID
	}

	// Emit UserAvailabilityChanged for each affected delegator so downstream
	// consumers (AuthZ enrichment, Workflow) see the cleared pointer. Enqueue
	// via the tx-bound publisher so events commit atomically with the write.
	pub, ok := port.EventPublisherFromContext(txCtx)
	if !ok {
		// No publisher in tx context — services layer is misconfigured.
		// Log and continue; the sweep still committed but events are lost.
		logCtx(txCtx, s.log).Warn("inbound delegate sweep: no tx-bound publisher — events dropped", "op", op, "count", len(affected))
		return affected, nil
	}
	for _, a := range cleared {
		// Bug 2 fix: build the event from the delegator's actual availability
		// row (a.Status/OOOFrom/OOOUntil, as ClearInboundDelegates returned
		// it) instead of a synthetic 'available' status — clearing the
		// inbound delegate pointer does not change the delegator's own OOO
		// state, so an OOO delegator whose delegate got disabled must still
		// be reported as OOO, not silently flipped to 'available'.
		evt := buildUserAvailabilityChangedEvent(txCtx, a)
		if err := pub.Enqueue(txCtx, evt); err != nil {
			return affected, fmt.Errorf("enqueue availability event for delegator %s (%s): %w", a.UserID, op, err)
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
	if err := s.cache.Invalidate(ctx, keys...); err != nil {
		logCtx(ctx, s.log).Warn("inbound delegate sweep: cache invalidation failed", "op", op, "error", err.Error())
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
	// would leave dangling delegate_user_id pointers at a scrubbed identity —
	// dashboards would then display "delegating to Deleted user".
	var affectedDelegators []uuid.UUID
	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		// Lock and read the status the delete replaces: the snapshot above
		// predates the tx, and a disable committing in between would
		// otherwise yield active→deleted after an active→disabled event.
		prevStatus, err := s.users.LockLive(txCtx, tenantID, userID, true)
		if err != nil {
			return err
		}
		if err := s.users.SoftDelete(txCtx, tenantID, userID); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			if err := pub.Enqueue(txCtx, buildUserDeletedEvent(txCtx, tenantID, userID)); err != nil {
				return err
			}
			// Every status transition emits UserStatusChanged, deletion
			// included (consumers filtering on it, e.g. iam-delegation's
			// delegation-cascade-q, ack new_status=deleted as a no-op).
			deleted := *user
			deleted.Status = domain.UserStatusDeleted
			if err := pub.Enqueue(txCtx, buildUserStatusChangedEvent(txCtx, &deleted, prevStatus)); err != nil {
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
	if errors.Is(err, domain.ErrUserNotFound) {
		// A concurrent delete (HTTP DELETE racing a TenantOffboarded scrub, or
		// a redelivered scrub) committed first: the repository's
		// deleted_at IS NULL guard matched no row, the tx rolled back, and no
		// second UserDeleted was enqueued. Idempotent success.
		return nil
	}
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
	if err := s.cache.Invalidate(ctx, keys...); err != nil {
		logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "soft_delete", "error", err.Error())
	}
	logCtx(ctx, s.log).Info("user soft-deleted (gdpr erasure)",
		"user_id", userID.String(), "tenant_id", tenantID.String())
	return nil
}

// ScrubTenantResult reports how many of a tenant's users ScrubTenant
// attempted and successfully scrubbed. Attempted > Scrubbed means at least
// one user's SoftDelete failed — the caller (the TenantOffboarded consumer)
// treats any shortfall as the whole delivery not having fully succeeded.
type ScrubTenantResult struct {
	Attempted int
	Scrubbed  int
}

// ScrubTenant soft-deletes every active user in tenantID (GAP-02: the
// TenantOffboarded event handler). It deliberately replays the existing
// per-user SoftDelete path — with its delegate sweep, UserDeleted event,
// signature-erasure flagging, and cache invalidation — rather than a bulk
// SQL scrub, so a tenant-wide purge gets exactly the same tested guarantees
// as an individual delete instead of a second, divergent implementation.
//
// ctx must already carry a GUCSet bound to tenantID (see
// internal/adapter/inbound/consumer) — there is no per-request identity for
// an event delivery, so the caller is responsible for injecting one before
// calling this.
//
// One user's failure does not stop the sweep — every user in the tenant is
// attempted so a single bad row doesn't block the rest of the purge — but a
// non-nil return means the delivery did not fully succeed: the consumer
// must not mark the event processed, so a redelivery retries the shortfall
// (SoftDelete's own idempotency makes re-running the full set safe).
func (s *ProvisioningService) ScrubTenant(ctx context.Context, tenantID uuid.UUID) (ScrubTenantResult, error) {
	if s.tenantLister == nil {
		return ScrubTenantResult{}, errors.New("provisioning: tenant scrubbing not configured — call WithTenantScrubbing")
	}
	ids, err := s.tenantLister.ListActiveUserIDs(ctx, tenantID)
	if err != nil {
		return ScrubTenantResult{}, fmt.Errorf("list active users for tenant %s: %w", tenantID, err)
	}

	res := ScrubTenantResult{Attempted: len(ids)}
	var firstErr error
	for _, userID := range ids {
		if err := s.SoftDelete(ctx, tenantID, userID); err != nil {
			logCtx(ctx, s.log).Warn("tenant scrub: SoftDelete failed for user", "tenant_id", tenantID, "user_id", userID, "error", err.Error())
			if firstErr == nil {
				firstErr = fmt.Errorf("soft-delete user %s: %w", userID, err)
			}
			continue
		}
		res.Scrubbed++
	}
	failed := res.Attempted - res.Scrubbed
	kv := []any{"tenant_id", tenantID.String(), "attempted", res.Attempted, "scrubbed", res.Scrubbed, "failed", failed}
	if failed > 0 {
		logCtx(ctx, s.log).Warn("tenant scrub partially failed", kv...)
	} else {
		logCtx(ctx, s.log).Info("tenant scrub complete", kv...)
	}
	return res, firstErr
}
