package service

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"time"
	"unicode"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
)

// TxRunner abstracts the transaction boundary (implemented by postgres adapter).
type TxRunner interface {
	RunInTx(ctx context.Context, fn func(ctx context.Context) error) error
}

// cachedUserProfile is the JSON envelope stored in Valkey for the user cache key.
type cachedUserProfile struct {
	User  *domain.User         `json:"user"`
	Avail *domain.Availability `json:"avail,omitempty"`
}

func encodeCachedUserProfile(u *domain.User, a *domain.Availability) ([]byte, error) {
	return json.Marshal(cachedUserProfile{User: u, Avail: a})
}

func decodeCachedUserProfile(raw []byte) (*domain.User, *domain.Availability, error) {
	var p cachedUserProfile
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, nil, err
	}
	return p.User, p.Avail, nil
}

// cacheUserTTL returns 300 s ± 30 s jitter.
func cacheUserTTL() time.Duration {
	jitter := time.Duration(rand.Intn(60)-30) * time.Second
	return 300*time.Second + jitter
}

func cacheTTL(base time.Duration) time.Duration {
	jitter := time.Duration(rand.Intn(60)-30) * time.Second
	return base + jitter
}

func buildUserUpdatedEvent(u *domain.User) *domain.DomainEvent {
	return &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserUpdated,
		TenantID:   u.TenantID,
		UserID:     u.ID,
		OccurredAt: time.Now().UTC(),
		Payload: domain.UserUpdatedPayload{
			UserID:   u.ID,
			TenantID: u.TenantID,
		},
	}
}

func buildUserProvisionedEvent(u *domain.User) *domain.DomainEvent {
	return &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserProvisioned,
		TenantID:   u.TenantID,
		UserID:     u.ID,
		OccurredAt: time.Now().UTC(),
		Payload: domain.UserProvisionedPayload{
			UserID:   u.ID,
			TenantID: u.TenantID,
			Email:    u.Email,
			Username: u.Username,
		},
	}
}

func buildUserAvailabilityChangedEvent(a *domain.Availability) *domain.DomainEvent {
	return &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserAvailabilityChanged,
		TenantID:   a.TenantID,
		UserID:     a.UserID,
		OccurredAt: time.Now().UTC(),
		Payload: domain.UserAvailabilityChangedPayload{
			UserID:     a.UserID,
			TenantID:   a.TenantID,
			Status:     a.Status,
			DelegateID: a.DelegateID,
		},
	}
}

func buildUserDeletedEvent(tenantID, userID uuid.UUID) *domain.DomainEvent {
	return &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserDeleted,
		TenantID:   tenantID,
		UserID:     userID,
		OccurredAt: time.Now().UTC(),
		Payload: domain.UserDeletedPayload{
			UserID:   userID,
			TenantID: tenantID,
		},
	}
}

// buildUserFieldsUpdatedEvent builds a UserUpdated event for changes to non-identity
// user fields (signature, preferences) where the full User struct is not available.
func buildUserFieldsUpdatedEvent(tenantID, userID uuid.UUID, fields []string) *domain.DomainEvent {
	return &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserUpdated,
		TenantID:   tenantID,
		UserID:     userID,
		OccurredAt: time.Now().UTC(),
		Payload: domain.UserUpdatedPayload{
			UserID:   userID,
			TenantID: tenantID,
			Fields:   fields,
		},
	}
}


func isDomainError(err error, sentinel error) bool {
	return errors.Is(err, sentinel)
}

func validateTimezone(tz string) error {
	_, err := time.LoadLocation(tz)
	if err != nil {
		return domain.NewError(domain.ErrInvalidTimezone, "unknown IANA timezone: "+tz)
	}
	return nil
}

func validateLocale(locale string) error {
	// BCP-47 tag validation: must have at least a language subtag (2-3 alpha chars)
	if len(locale) < 2 {
		return domain.NewError(domain.ErrInvalidLocale, "invalid BCP-47 locale: "+locale)
	}
	for _, r := range locale {
		if !unicode.IsLetter(r) && r != '-' && !unicode.IsDigit(r) {
			return domain.NewError(domain.ErrInvalidLocale, "invalid BCP-47 locale: "+locale)
		}
	}
	return nil
}
