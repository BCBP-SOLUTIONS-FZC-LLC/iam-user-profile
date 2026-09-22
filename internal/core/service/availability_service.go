package service

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/google/uuid"
)

type SetAvailabilityInput struct {
	Status          domain.AvailabilityStatus
	OOOFrom         *time.Time
	OOOUntil        *time.Time
	DelegateID      *uuid.UUID
	Note            string
	ExpectedVersion *int64
}

type AvailabilityService struct {
	avail port.AvailabilityRepository
	users port.UserRepository
	cache port.Cache
	pub   port.EventPublisher // used by SweepExpiredOOO for per-row atomic enqueue; may be nil in tests
	db    port.TxRunner
	log   port.Logger // optional — see WithLogger
}

func NewAvailabilityService(
	avail port.AvailabilityRepository,
	users port.UserRepository,
	cache port.Cache,
	pub port.EventPublisher,
	db port.TxRunner,
) *AvailabilityService {
	return &AvailabilityService{avail: avail, users: users, cache: cache, pub: pub, db: db}
}

// WithLogger attaches log so cache-degraded-path warnings route through the
// same Zap-backed sink as the rest of the service (see logCtx). Optional —
// nil is a no-op (never slog.Default()); production always injects
// platform-gincommon's logger.NewLogger.
func (s *AvailabilityService) WithLogger(log port.Logger) *AvailabilityService {
	s.log = log
	return s
}

func (s *AvailabilityService) GetAvailability(ctx context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	// LLD §8.8.4 cache path: read the up:user projection first (it carries the
	// availability record alongside the user). A hit avoids two Postgres round
	// trips (FindByID for the deleted-user guard + FindByUserID). Cache is
	// populated by UserService.GetUser and invalidated on every user/availability
	// write, so a hit is safe as long as the entry decodes cleanly.
	userKey := s.cache.UserKey(tenantID, userID)
	if raw, err := s.cache.Get(ctx, userKey); err == nil && raw != nil {
		if u, a, decErr := decodeCachedUserProfile(raw); decErr == nil {
			if u == nil || u.Status == domain.UserStatusDeleted {
				return nil, domain.NewError(domain.ErrUserNotFound, "user not found")
			}
			if a != nil {
				return a, nil
			}
			// Entry cached without availability (BatchGetUsers path) — fall through
			// so the DB read below can back-fill on the next up:user write.
		} else {
			logCtx(ctx, s.log).Warn("cache decode failed, evicting key", "op", "get_availability", "key", userKey)
			_ = s.cache.Delete(ctx, userKey)
		}
	}

	// Cache miss (or decode error) — verify the user exists and is active
	// before returning availability. Without this, non-existent or soft-deleted
	// users would receive a synthetic zero-value record instead of 404.
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	if user.Status == domain.UserStatusDeleted {
		return nil, domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	avail, err := s.avail.FindByUserID(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}

	// Back-fill up:user with the full projection so subsequent GetUser/
	// GetAvailability calls both benefit. Failures are best-effort — the DB
	// read already succeeded.
	if data, encErr := encodeCachedUserProfile(user, avail); encErr == nil {
		if setErr := s.cache.Set(ctx, userKey, data, cacheUserTTL()); setErr != nil {
			logCtx(ctx, s.log).Warn("cache set failed", "op", "get_availability", "error", setErr.Error())
		}
	}
	return avail, nil
}

func (s *AvailabilityService) SetAvailability(ctx context.Context, tenantID, userID uuid.UUID, input SetAvailabilityInput) (*domain.Availability, error) {
	// Guard: ensure the target user exists before upserting. Without this, an
	// internal caller setting availability for a provisioning-gap user surfaces
	// a raw pgx FK violation error instead of a typed ErrUserNotFound / 404.
	if _, err := s.users.FindByID(ctx, tenantID, userID); err != nil {
		return nil, err
	}
	effectiveStatus := input.Status
	if input.Status == domain.AvailabilityOOO {
		if err := s.validateOOOWindow(input.OOOFrom, input.OOOUntil); err != nil {
			return nil, err
		}
		// Future-dated OOO must not activate immediately (cross-service bug
		// fix, LLD §8.6a): a delegation created ahead of its starts_at would
		// otherwise show the user as OOO — and route work to their delegate
		// — before the actual leave begins. Persist the window and defer
		// activation to the forward sweep (ActivatePendingOOO), which flips
		// status to ooo once ooo_from is reached. Enforced here regardless
		// of what the caller (e.g. the Delegation Service) requests as
		// status, so a caller need not itself wait for starts_at before
		// calling this endpoint.
		if input.OOOFrom.After(time.Now().UTC()) {
			current, err := s.avail.FindByUserID(ctx, tenantID, userID)
			if err != nil {
				return nil, err
			}
			effectiveStatus = current.Status
		}
	}
	if input.DelegateID != nil {
		if *input.DelegateID == userID {
			return nil, domain.NewError(domain.ErrInvalidDelegate, "delegate must not be the same user")
		}
		if err := s.validateDelegate(ctx, tenantID, *input.DelegateID); err != nil {
			return nil, err
		}
	}

	avail := &domain.Availability{
		UserID:     userID,
		TenantID:   tenantID,
		Status:     effectiveStatus,
		OOOFrom:    input.OOOFrom,
		OOOUntil:   input.OOOUntil,
		DelegateID: input.DelegateID,
		Note:       input.Note,
	}

	err := s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.avail.Upsert(txCtx, avail, input.ExpectedVersion); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.Enqueue(txCtx, buildUserAvailabilityChangedEvent(txCtx, avail))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Delete both keys: LLMContext includes AvailabilityStatus and must not serve stale
	// 'available' to the RAG service after a user sets 'ooo'.
	if err := s.cache.Delete(ctx,
		s.cache.UserKey(tenantID, userID),
		s.cache.LLMContextKey(tenantID, userID),
	); err != nil {
		logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "availability_set", "error", err.Error())
	}
	return s.avail.FindByUserID(ctx, tenantID, userID)
}

// SweepExpiredOOO resets every OOO row whose window has expired, emitting a
// UserAvailabilityChanged event atomically with each UPDATE so Workflow Service
// and AuthZ Enrichment are always notified — no dual-write risk (LLD §8.9).
//
// The repository handles the per-row transaction: UPDATE + outbox INSERT commit
// together, or both roll back. This method wires the event-build callback and
// performs post-commit cache invalidation. A failure on one row is recorded but
// does not block the remaining candidates.
func (s *AvailabilityService) SweepExpiredOOO(ctx context.Context) (int64, error) {
	if s.pub == nil {
		// Tests/dev may leave the publisher nil; fall back to legacy non-transactional
		// path so behaviour is preserved but log so the gap is visible.
		expired, err := s.avail.ResetExpiredOOO(ctx)
		if err != nil {
			return 0, err
		}
		for _, a := range expired {
			_ = s.cache.Delete(ctx, s.cache.UserKey(a.TenantID, a.UserID), s.cache.LLMContextKey(a.TenantID, a.UserID))
		}
		logCtx(ctx, s.log).Warn("OOO sweep ran without event publisher — events not emitted", "reset_count", len(expired))
		return int64(len(expired)), nil
	}

	// Collect reset users during the atomic pass so cache invalidation runs after
	// the commits; running it inside the tx callback would let a cache failure
	// roll back the DB reset (undesirable — cache is a soft dependency).
	var reset []*domain.Availability
	count, err := s.avail.ResetExpiredOOOAtomic(ctx, func(txCtx context.Context, a *domain.Availability) error {
		if enqErr := s.pub.Enqueue(txCtx, buildUserAvailabilityChangedEvent(txCtx, a)); enqErr != nil {
			return enqErr
		}
		reset = append(reset, a)
		return nil
	})

	// Best-effort cache invalidation for successfully reset users. cache.Delete
	// failures do not roll back the sweep — the short TTL will self-heal.
	for _, a := range reset {
		if delErr := s.cache.Delete(ctx,
			s.cache.UserKey(a.TenantID, a.UserID),
			s.cache.LLMContextKey(a.TenantID, a.UserID),
		); delErr != nil {
			logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "ooo_sweep",
				"tenant_id", a.TenantID, "user_id", a.UserID, "error", delErr.Error())
		}
	}
	return int64(count), err
}

// ActivatePendingOOO flips every scheduled-but-not-yet-active OOO row whose
// ooo_from has been reached to status=ooo (or, if ooo_until also already
// elapsed before the row was ever activated, clears the stale scheduling
// fields instead), emitting a UserAvailabilityChanged event atomically with
// each UPDATE — the forward-sweep half of the cross-service future-OOO bug
// fix (LLD §8.6a), counterpart to SweepExpiredOOO's expiry-direction sweep.
//
// s.avail must implement port.OOOActivator (the real repository always
// does); if it doesn't — a test double that only implements the core
// interface — this is a no-op, logged so the gap is visible.
func (s *AvailabilityService) ActivatePendingOOO(ctx context.Context) (int64, error) {
	activator, ok := s.avail.(port.OOOActivator)
	if !ok {
		logCtx(ctx, s.log).Warn("OOO activation sweep skipped — repository does not implement OOOActivator")
		return 0, nil
	}
	if s.pub == nil {
		logCtx(ctx, s.log).Warn("OOO activation sweep skipped — no event publisher configured")
		return 0, nil
	}

	// Collect activated users during the atomic pass so cache invalidation runs
	// after the commits; running it inside the tx callback would let a cache
	// failure roll back the DB update (undesirable — cache is a soft dependency).
	var activated []*domain.Availability
	count, err := activator.ActivatePendingOOOAtomic(ctx, func(txCtx context.Context, a *domain.Availability) error {
		if enqErr := s.pub.Enqueue(txCtx, buildUserAvailabilityChangedEvent(txCtx, a)); enqErr != nil {
			return enqErr
		}
		activated = append(activated, a)
		return nil
	})

	// Best-effort cache invalidation for successfully updated users. cache.Delete
	// failures do not roll back the sweep — the short TTL will self-heal.
	for _, a := range activated {
		if delErr := s.cache.Delete(ctx,
			s.cache.UserKey(a.TenantID, a.UserID),
			s.cache.LLMContextKey(a.TenantID, a.UserID),
		); delErr != nil {
			logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "ooo_activation_sweep",
				"tenant_id", a.TenantID, "user_id", a.UserID, "error", delErr.Error())
		}
	}
	return int64(count), err
}

// ClearDelegatePointer clears the delegate_id pointer on the delegator's
// availability record without changing their status, OOO window, or note.
// Called by the Delegation Service when a delegation ends — this preserves
// whatever status the delegator had pre-delegation instead of forcing them
// back to "available" (Gap 3 Option B fix).
func (s *AvailabilityService) ClearDelegatePointer(ctx context.Context, tenantID, userID uuid.UUID) error {
	if _, err := s.users.FindByID(ctx, tenantID, userID); err != nil {
		return err
	}
	current, err := s.avail.FindByUserID(ctx, tenantID, userID)
	if err != nil {
		return err
	}
	avail := &domain.Availability{
		UserID:        userID,
		TenantID:      tenantID,
		Status:        current.Status,
		OOOFrom:       current.OOOFrom,
		OOOUntil:      current.OOOUntil,
		DelegateID:    nil, // explicit clear — do not touch status
		Note:          current.Note,
		RecordVersion: current.RecordVersion,
	}
	err = s.db.RunInTx(ctx, func(txCtx context.Context) error {
		if err := s.avail.Upsert(txCtx, avail, nil); err != nil {
			return err
		}
		if pub, ok := port.EventPublisherFromContext(txCtx); ok {
			return pub.Enqueue(txCtx, buildUserAvailabilityChangedEvent(txCtx, avail))
		}
		return nil
	})
	if err != nil {
		return err
	}
	if cacheErr := s.cache.Delete(ctx,
		s.cache.UserKey(tenantID, userID),
		s.cache.LLMContextKey(tenantID, userID),
	); cacheErr != nil {
		logCtx(ctx, s.log).Warn("cache invalidation failed", "op", "delegate_pointer_clear", "error", cacheErr.Error())
	}
	return nil
}

// validateOOOWindow enforces that until is after from and the window does not
// exceed 180 days. Called at the service layer in addition to HTTP handler
// validation to protect against direct internal callers.
func (s *AvailabilityService) validateOOOWindow(from, until *time.Time) error {
	if from == nil || until == nil {
		return domain.NewError(domain.ErrOOOWindowInvalid, "ooo_from and ooo_until are required when status is ooo")
	}
	if !until.After(*from) {
		return domain.NewError(domain.ErrOOOWindowInvalid, "ooo_until must be after ooo_from")
	}
	if until.Sub(*from) > oooMaxDays*24*time.Hour {
		return domain.NewError(domain.ErrOOOWindowInvalid, "OOO window must not exceed 180 days")
	}
	return nil
}

func (s *AvailabilityService) validateDelegate(ctx context.Context, tenantID, delegateID uuid.UUID) error {
	delegate, err := s.users.FindByID(ctx, tenantID, delegateID)
	if err != nil {
		return domain.NewError(domain.ErrInvalidDelegate, "delegate not found in tenant")
	}
	if delegate.Status != domain.UserStatusActive {
		return domain.NewError(domain.ErrInvalidDelegate, "delegate user is not active")
	}
	return nil
}
