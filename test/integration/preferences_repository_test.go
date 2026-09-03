//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/dbseed"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPreferencesRepository_FindLLMPrefs_DefaultWhenAbsent(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewPreferencesRepository(pool)

	p, err := repo.FindLLMPrefs(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID)), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, userID, p.UserID)
	assert.Equal(t, "", p.PreferredModel)
}

func TestPreferencesRepository_UpsertLLMPrefs_Create(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForPrefs(ctx, t, rawPool, tenantID, userID)
	repo := pgadapter.NewPreferencesRepository(pool)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	prefs := &domain.LLMPreferences{
		UserID:           userID,
		TenantID:         tenantID,
		PreferredModel:   "claude-sonnet-4-6",
		WritingTone:      "formal",
		Templates:        []string{"tmpl-a"},
		ContextDocuments: []string{"doc-1"},
	}
	err := repo.UpsertLLMPrefs(appCtx, prefs, nil)
	require.NoError(t, err)

	got, err := repo.FindLLMPrefs(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "claude-sonnet-4-6", got.PreferredModel)
	assert.Equal(t, "formal", got.WritingTone)
	assert.Equal(t, []string{"tmpl-a"}, got.Templates)
}

func TestPreferencesRepository_UpsertLLMPrefs_Update(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForPrefs(ctx, t, rawPool, tenantID, userID)
	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// Create
	err := repo.UpsertLLMPrefs(appCtx, &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID, PreferredModel: "model-a",
	}, nil)
	require.NoError(t, err)

	// Update
	err = repo.UpsertLLMPrefs(appCtx, &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID, PreferredModel: "model-b",
	}, nil)
	require.NoError(t, err)

	got, err := repo.FindLLMPrefs(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "model-b", got.PreferredModel)
}

func TestPreferencesRepository_UpsertLLMPrefs_VersionConflict(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForPrefs(ctx, t, rawPool, tenantID, userID)
	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	err := repo.UpsertLLMPrefs(appCtx, &domain.LLMPreferences{UserID: userID, TenantID: tenantID}, nil)
	require.NoError(t, err)

	wrongVersion := int64(99)
	err = repo.UpsertLLMPrefs(appCtx, &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID, PreferredModel: "should-fail",
	}, &wrongVersion)
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrVersionConflict)
}

func TestPreferencesRepository_NotifPrefs_RoundTrip(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForPrefs(ctx, t, rawPool, tenantID, userID)
	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	prefs := []*domain.NotificationPreference{
		{EventType: "task.assigned", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
		{EventType: "approval.required", Channels: []domain.NotificationChannel{domain.ChannelInApp}, UrgencyThreshold: domain.UrgencyHigh},
	}
	err := repo.ReplaceNotifPrefs(appCtx, tenantID, userID, prefs)
	require.NoError(t, err)

	got, err := repo.FindNotifPrefs(appCtx, tenantID, userID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "approval.required", got[0].EventType) // ordered by event_type
	assert.Equal(t, []domain.NotificationChannel{domain.ChannelInApp}, got[0].Channels)
}

func TestPreferencesRepository_NotifPrefs_EmptyByDefault(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewPreferencesRepository(pool)

	got, err := repo.FindNotifPrefs(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID)), tenantID, userID)
	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestPreferencesRepository_NotifPrefs_Replace(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForPrefs(ctx, t, rawPool, tenantID, userID)
	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// Set initial prefs
	err := repo.ReplaceNotifPrefs(appCtx, tenantID, userID, []*domain.NotificationPreference{
		{EventType: "old.event", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
	})
	require.NoError(t, err)

	// Replace with new set
	err = repo.ReplaceNotifPrefs(appCtx, tenantID, userID, []*domain.NotificationPreference{
		{EventType: "new.event", Channels: []domain.NotificationChannel{domain.ChannelPush}, UrgencyThreshold: domain.UrgencyCritical},
	})
	require.NoError(t, err)

	got, err := repo.FindNotifPrefs(appCtx, tenantID, userID)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "new.event", got[0].EventType, "old events must be replaced")
}

// ── helpers ───────────────────────────────────────────────────────────────────

func seedUserForPrefs(ctx context.Context, t *testing.T, rawPool *dbseed.Pool, tenantID, userID uuid.UUID) {
	t.Helper()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, "pref-"+userID.String()[:8]+"@example.com", now,
	)
	require.NoError(t, err)
}
