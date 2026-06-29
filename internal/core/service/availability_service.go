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
	if _, err := s.users.FindByID(ctx, tenantID, userID); err != nil {
		return nil, err
	}
	return s.avail.FindByUserID(ctx, tenantID, userID)
}

func (s *AvailabilityService) SetAvailability(ctx context.Context, tenantID, userID uuid.UUID, input SetAvailabilityInput) (*domain.Availability, error) {
	if _, err := s.users.FindByID(ctx, tenantID, userID); err != nil {
		return nil, err
	}
	if input.Status == domain.AvailabilityOOO {
		if err := s.validateOOOWindow(input.OOOFrom, input.OOOUntil); err != nil {
			return nil, err
		}
	}
	if input.DelegateID != nil {
		if err := s.validateDelegate(ctx, tenantID, userID, *input.DelegateID); err != nil {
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

	cacheKey := s.cache.UserKey(tenantID, userID)
	if err := s.cache.Delete(ctx, cacheKey); err != nil {
		slog.Warn("cache invalidation failed", "op", "availability_set", "error", err.Error())
	}
	return s.avail.FindByUserID(ctx, tenantID, userID)
}

// validateOOOWindow enforces that until is after from and the window does not
// exceed 180 days. Called at the service layer in addition to HTTP handler
// validation to protect against direct internal callers.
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
	}
	return int64(len(expired)), firstErr
}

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

func (s *AvailabilityService) validateDelegate(ctx context.Context, tenantID, userID, delegateID uuid.UUID) error {
	if delegateID == userID {
		return domain.NewError(domain.ErrInvalidDelegate, "delegate must be a different user")
	}
	delegate, err := s.users.FindByID(ctx, tenantID, delegateID)
	if err != nil {
		return domain.NewError(domain.ErrInvalidDelegate, "delegate not found in tenant")
	}
	if delegate.Status != domain.UserStatusActive {
		return domain.NewError(domain.ErrInvalidDelegate, "delegate user is not active")
	}
	return nil
}
