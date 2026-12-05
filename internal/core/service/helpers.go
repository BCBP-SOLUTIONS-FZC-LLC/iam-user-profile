package service

import (
	"context"
	"encoding/json"
	"errors"
	"math/rand"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/google/uuid"
)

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

// CacheBaseTTL is the base TTL for all cache writes. Configurable via
// CACHE_TTL_SECONDS at startup; defaults to 300 s. ±30 s jitter is applied
// on top so cache entries for different users don't expire simultaneously.
var CacheBaseTTL = 300 * time.Second

func cacheUserTTL() time.Duration {
	jitter := time.Duration(rand.Intn(60)-30) * time.Second
	return CacheBaseTTL + jitter
}

func cacheTTL(base time.Duration) time.Duration {
	jitter := time.Duration(rand.Intn(60)-30) * time.Second
	return base + jitter
}

// actorFromContext extracts the actor from the request context.
// iam-system callers (internal endpoints) always produce system-attributed events.
// Falls back to ActorSystem for background workers with no HTTP caller.
func actorFromContext(ctx context.Context) string {
	if rc, ok := requestctx.FromContext(ctx); ok {
		if rc.HasRole("iam-system") {
			return domain.ActorSystem
		}
		if rc.UserID != uuid.Nil {
			return rc.UserID.String()
		}
	}
	return domain.ActorSystem
}

// ipAddressFromContext returns the client IP for user-initiated events only.
// Absent for iam-system callers (internal endpoints) and background workers
// (LLD §7.3 population rule).
func ipAddressFromContext(ctx context.Context) string {
	if rc, ok := requestctx.FromContext(ctx); ok && !rc.HasRole("iam-system") {
		return rc.ClientIP
	}
	return ""
}

// userAgentFromContext returns the User-Agent for user-initiated events only.
// Absent for iam-system callers (internal endpoints) and background workers
// (LLD §7.3 population rule).
func userAgentFromContext(ctx context.Context) string {
	if rc, ok := requestctx.FromContext(ctx); ok && !rc.HasRole("iam-system") {
		return rc.UserAgent
	}
	return ""
}

// buildUserUpdatedEvent builds a UserUpdated event. prevEmail is the primary
// address before this change (nil when unknown or the email did not change);
// it is emitted as previous_email only when "email" is in changedFields.
func buildUserUpdatedEvent(ctx context.Context, u *domain.User, changedFields []string, prevEmail *string) *domain.DomainEvent {
	payload := domain.UserUpdatedPayload{
		UserID:        u.ID,
		ChangedFields: changedFields,
	}
	if slices.Contains(changedFields, domain.FieldEmail) {
		payload.Email = u.Email
		if prevEmail != nil && *prevEmail != "" && !strings.HasSuffix(*prevEmail, "@invalid") {
			pe := *prevEmail
			payload.PreviousEmail = &pe
		}
	}
	if slices.Contains(changedFields, domain.FieldStatus) {
		payload.Status = &u.Status
	}
	return &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserUpdated,
		Subject:    u.ID.String(),
		Actor:      actorFromContext(ctx),
		TenantID:   u.TenantID,
		UserID:     u.ID,
		OccurredAt: time.Now().UTC(),
		Data:       payload,
		IPAddress:  ipAddressFromContext(ctx),
		UserAgent:  userAgentFromContext(ctx),
	}
}

func buildUserStatusChangedEvent(ctx context.Context, u *domain.User, previousStatus domain.UserStatus) *domain.DomainEvent {
	return &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserStatusChanged,
		Subject:    u.ID.String(),
		Actor:      actorFromContext(ctx),
		TenantID:   u.TenantID,
		UserID:     u.ID,
		OccurredAt: time.Now().UTC(),
		Data: domain.UserStatusChangedPayload{
			UserID:         u.ID,
			PreviousStatus: previousStatus,
			NewStatus:      u.Status,
		},
		IPAddress: ipAddressFromContext(ctx),
		UserAgent: userAgentFromContext(ctx),
	}
}

func buildUserProvisionedEvent(ctx context.Context, u *domain.User, invitedBy *uuid.UUID) *domain.DomainEvent {
	return &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserProvisioned,
		Subject:    u.ID.String(),
		Actor:      actorFromContext(ctx),
		TenantID:   u.TenantID,
		UserID:     u.ID,
		OccurredAt: time.Now().UTC(),
		Data: domain.UserProvisionedPayload{
			UserID:    u.ID,
			TenantID:  u.TenantID,
			InvitedBy: invitedBy,
			Email:     derefString(u.Email),
			Username:  u.Username,
			Source:    u.Source,
			CreatedAt: u.CreatedAt,
		},
		IPAddress: ipAddressFromContext(ctx),
		UserAgent: userAgentFromContext(ctx),
	}
}

func buildUserAvailabilityChangedEvent(ctx context.Context, a *domain.Availability) *domain.DomainEvent {
	return &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserAvailabilityChanged,
		Subject:    a.UserID.String(),
		Actor:      actorFromContext(ctx),
		TenantID:   a.TenantID,
		UserID:     a.UserID,
		OccurredAt: time.Now().UTC(),
		Data: domain.UserAvailabilityChangedPayload{
			UserID:         a.UserID,
			Status:         a.Status,
			OooFrom:        a.OOOFrom,
			OooUntil:       a.OOOUntil,
			DelegateUserID: a.DelegateUserID,
		},
		IPAddress: ipAddressFromContext(ctx),
		UserAgent: userAgentFromContext(ctx),
	}
}

func buildUserDeletedEvent(ctx context.Context, tenantID, userID uuid.UUID) *domain.DomainEvent {
	return &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserDeleted,
		Subject:    userID.String(),
		Actor:      actorFromContext(ctx),
		TenantID:   tenantID,
		UserID:     userID,
		OccurredAt: time.Now().UTC(),
		Data: domain.UserDeletedPayload{
			UserID:    userID,
			DeletedAt: time.Now().UTC(),
		},
		IPAddress: ipAddressFromContext(ctx),
		UserAgent: userAgentFromContext(ctx),
	}
}

// buildUserFieldsUpdatedEvent builds a UserUpdated event for changes to non-identity
// user fields (signature, preferences) where the full User struct is not available.
func buildUserFieldsUpdatedEvent(ctx context.Context, tenantID, userID uuid.UUID, fields []string) *domain.DomainEvent {
	return &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserUpdated,
		Subject:    userID.String(),
		Actor:      actorFromContext(ctx),
		TenantID:   tenantID,
		UserID:     userID,
		OccurredAt: time.Now().UTC(),
		Data: domain.UserUpdatedPayload{
			UserID:        userID,
			ChangedFields: fields,
		},
		IPAddress: ipAddressFromContext(ctx),
		UserAgent: userAgentFromContext(ctx),
	}
}

func strPtr(s string) *string { return &s }

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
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

// maxVersionConflictAttempts bounds retryOnVersionConflict.
const maxVersionConflictAttempts = 3

// retryOnVersionConflict runs a read-modify-write (fn re-reads the row, applies
// its change and writes with UserRepository.Update, which compare-and-swaps on
// the snapshot's record_version) and, when the write lost a race with a
// concurrent commit, runs it again on a fresh snapshot — so the change is
// re-applied on top of the newer row instead of silently overwriting it.
//
// pinned is the caller's own expected_version: when set, a conflict is the
// caller's If-Match failing and is returned as-is (409), never retried.
func retryOnVersionConflict[T any](pinned *int64, fn func() (T, error)) (T, error) {
	for attempt := 1; ; attempt++ {
		v, err := fn()
		if err == nil || pinned != nil || attempt >= maxVersionConflictAttempts || !errors.Is(err, domain.ErrVersionConflict) {
			return v, err
		}
	}
}
