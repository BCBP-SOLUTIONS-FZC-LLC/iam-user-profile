package service

import (
	"context"
	"log/slog"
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
	db    TxRunner
}

func NewAvailabilityService(
	avail port.AvailabilityRepository,
	users port.UserRepository,
	cache port.Cache,
	db TxRunner,
) *AvailabilityService {
	return &AvailabilityService{avail: avail, users: users, cache: cache, db: db}
}

func (s *AvailabilityService) GetAvailability(ctx context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	// Guard: verify the user exists and is active before returning availability.
	// Without this, non-existent or soft-deleted users receive a synthetic
	// zero-value record (RecordVersion:0, status:available) instead of 404.
	// Cross-tenant requests are handled by RLS in production; in both cases
	// FindByID returns ErrUserNotFound and we propagate it as 404.
	user, err := s.users.FindByID(ctx, tenantID, userID)
	if err != nil {
		return nil, err
	}
	if user.Status == domain.UserStatusDeleted {
		return nil, domain.NewError(domain.ErrUserNotFound, "user not found")
	}
	return s.avail.FindByUserID(ctx, tenantID, userID)
}

func (s *AvailabilityService) SetAvailability(ctx context.Context, tenantID, userID uuid.UUID, input SetAvailabilityInput) (*domain.Availability, error) {
	// Guard: ensure the target user exists before upserting. Without this, an
	// internal caller setting availability for a provisioning-gap user surfaces
	// a raw pgx FK violation error instead of a typed ErrUserNotFound / 404.
	if _, err := s.users.FindByID(ctx, tenantID, userID); err != nil {
		return nil, err
	}
	if input.Status == domain.AvailabilityOOO {
		if err := s.validateOOOWindow(input.OOOFrom, input.OOOUntil); err != nil {
			return nil, err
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
		Status:     input.Status,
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
			return pub.EnqueueCtx(txCtx, buildUserAvailabilityChangedEvent(txCtx, avail))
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
		slog.Warn("cache invalidation failed", "op", "availability_set", "error", err.Error())
	}
	return s.avail.FindByUserID(ctx, tenantID, userID)
}

// SweepExpiredOOO bulk-resets all OOO rows whose window has expired, then emits
// a UserAvailabilityChanged event for each affected user so Workflow Service and
// AuthZ Enrichment are notified. Each event is enqueued in its own transaction;
// a failure on one user does not block the others. Returns the count of reset
// users and the first event-emission error encountered (if any).
func (s *AvailabilityService) SweepExpiredOOO(ctx context.Context) (int64, error) {
	expired, err := s.avail.ResetExpiredOOO(ctx)
	if err != nil {
		return 0, err
	}
	var firstErr error
	for _, a := range expired {
		if emitErr := s.db.RunInTx(ctx, func(txCtx context.Context) error {
			if pub, ok := port.EventPublisherFromContext(txCtx); ok {
				return pub.EnqueueCtx(txCtx, buildUserAvailabilityChangedEvent(txCtx, a))
			}
			return nil
		}); emitErr != nil && firstErr == nil {
			firstErr = emitErr
		}
		// Purge cached availability so callers see the reset status immediately
		// rather than the stale 'ooo' entry until the TTL expires.
		if delErr := s.cache.Delete(ctx,
			s.cache.UserKey(a.TenantID, a.UserID),
			s.cache.LLMContextKey(a.TenantID, a.UserID),
		); delErr != nil && firstErr == nil {
			firstErr = delErr
		}
	}
	return int64(len(expired)), firstErr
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
