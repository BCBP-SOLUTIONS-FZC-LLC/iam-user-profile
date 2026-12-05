package service

import (
	"context"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/google/uuid"
)

// MaxNotificationContextUsers bounds one POST /internal/users:notification-context call.
const MaxNotificationContextUsers = 100

// NotificationContextService serves the batch read Notification uses to
// resolve recipients (C-UP-2). It is read-only and never cached: preferences
// and status must be current at routing time.
type NotificationContextService struct {
	users port.UserRepository
	prefs port.NotificationPrefsBatchReader
}

func NewNotificationContextService(users port.UserRepository, prefs port.NotificationPrefsBatchReader) *NotificationContextService {
	return &NotificationContextService{users: users, prefs: prefs}
}

// GetNotificationContext returns one entry per known user, in request order
// (duplicates collapsed). Unknown IDs are omitted — never an error.
//
// email_verified: user_emails.verified_at exists and the schema constraint
// chk_primary_must_be_verified guarantees every primary address is verified,
// and users.email mirrors the primary. So email_verified is true exactly when
// an email is returned. The provisional first-login placeholder
// (provisional+<id>@invalid) is not a real address and is returned as null.
// Soft-deleted users come back status=deleted with no email and no preferences.
func (s *NotificationContextService) GetNotificationContext(ctx context.Context, tenantID uuid.UUID, ids []uuid.UUID) ([]*domain.NotificationContext, error) {
	uniq := make([]uuid.UUID, 0, len(ids))
	seen := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		uniq = append(uniq, id)
	}

	users, err := s.users.FindManyByIDs(ctx, tenantID, uniq)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]*domain.User, len(users))
	liveIDs := make([]uuid.UUID, 0, len(users))
	for _, u := range users {
		byID[u.ID] = u
		if u.Status != domain.UserStatusDeleted {
			liveIDs = append(liveIDs, u.ID)
		}
	}

	prefsByUser := map[uuid.UUID][]*domain.NotificationPreference{}
	if len(liveIDs) > 0 {
		prefsByUser, err = s.prefs.FindNotifPrefsForUsers(ctx, tenantID, liveIDs)
		if err != nil {
			return nil, err
		}
	}

	out := make([]*domain.NotificationContext, 0, len(users))
	for _, id := range uniq {
		u, ok := byID[id]
		if !ok {
			continue
		}
		nc := &domain.NotificationContext{
			UserID:      u.ID,
			DisplayName: u.DisplayName,
			Locale:      u.Locale,
			Status:      u.Status,
			Preferences: []*domain.NotificationPreference{},
		}
		placeholder := u.Email != nil && u.Provisional && strings.HasSuffix(*u.Email, "@invalid")
		if u.Status != domain.UserStatusDeleted && u.Email != nil && *u.Email != "" && !placeholder {
			e := *u.Email
			nc.Email = &e
			nc.EmailVerified = true
		}
		if p := prefsByUser[u.ID]; p != nil {
			nc.Preferences = p
		}
		out = append(out, nc)
	}
	return out, nil
}
