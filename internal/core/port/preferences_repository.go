package port

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
)

type PreferencesRepository interface {
	FindLLMPrefs(ctx context.Context, tenantID, userID uuid.UUID) (*domain.LLMPreferences, error)
	UpsertLLMPrefs(ctx context.Context, prefs *domain.LLMPreferences, expectedVersion *int64) error
	FindNotifPrefs(ctx context.Context, tenantID, userID uuid.UUID) ([]*domain.NotificationPreference, error)
	ReplaceNotifPrefs(ctx context.Context, tenantID, userID uuid.UUID, prefs []*domain.NotificationPreference) error
}

// NotificationPrefsBatchReader reads the active notification-preference rows
// of many users of one tenant in a single query (C-UP-2). Deliberately a
// separate, narrow interface (see TenantUserLister): adding it to
// PreferencesRepository would force every test fake of that interface to
// implement it. The concrete postgres.PreferencesRepository implements it.
type NotificationPrefsBatchReader interface {
	// FindNotifPrefsForUsers returns active (deleted_at IS NULL) rows keyed by
	// user id. Users with no rows are absent from the map.
	FindNotifPrefsForUsers(ctx context.Context, tenantID uuid.UUID, userIDs []uuid.UUID) (map[uuid.UUID][]*domain.NotificationPreference, error)
}
