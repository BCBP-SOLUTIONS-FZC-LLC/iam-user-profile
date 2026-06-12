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
	avail  port.AvailabilityRepository
	users  port.UserRepository
	cache  port.Cache
	events port.EventPublisher
	db     TxRunner
}

func NewAvailabilityService(
	avail port.AvailabilityRepository,
	users port.UserRepository,
	cache port.Cache,
	events port.EventPublisher,
	db TxRunner,
) *AvailabilityService {
	return &AvailabilityService{avail: avail, users: users, cache: cache, events: events, db: db}
}

func (s *AvailabilityService) GetAvailability(ctx context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	return s.avail.FindByUserID(ctx, tenantID, userID)
}

func (s *AvailabilityService) SetAvailability(ctx context.Context, tenantID, userID uuid.UUID, input SetAvailabilityInput) (*domain.Availability, error) {
	if input.Status == domain.AvailabilityOOO {
		if err := s.validateOOOWindow(input.OOOFrom, input.OOOUntil); err != nil {
			return nil, err
		}
	}
	if input.DelegateID != nil {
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
		return s.avail.Upsert(txCtx, avail, input.ExpectedVersion)
	})
	if err != nil {
		return nil, err
	}

	_ = s.cache.Delete(ctx, s.cache.UserKey(tenantID, userID))
	return s.avail.FindByUserID(ctx, tenantID, userID)
}

func (s *AvailabilityService) validateOOOWindow(from, until *time.Time) error {
	if from == nil || until == nil {
		return nil
	}
	if !until.After(*from) {
		return domain.NewError(domain.ErrOOOWindowInvalid, "ooo_until must be after ooo_from")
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
