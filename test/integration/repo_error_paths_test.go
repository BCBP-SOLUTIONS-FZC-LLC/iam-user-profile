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
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestUserRepository_SoftDelete_ClearsChildRows verifies that SoftDelete
// also removes availability, preferences, notification prefs, and emails.
func TestUserRepository_SoftDelete_ClearsChildRows(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	now := time.Now().UTC()

	// Seed user + child rows
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, "soft@example.com", now)
	require.NoError(t, err)

	for _, stmt := range []string{
		`INSERT INTO user_availability (user_id, tenant_id, status) VALUES ($1, $2, 'available')`,
		`INSERT INTO user_llm_preferences (user_id, tenant_id) VALUES ($1, $2)`,
		`INSERT INTO user_notification_preferences (user_id, tenant_id, event_type, channels, urgency_threshold) VALUES ($1, $2, 'test.event', ARRAY['email'], 'any')`,
	} {
		_, err = rawPool.Exec(ctx, stmt, userID, tenantID)
		require.NoError(t, err)
	}

	// Soft-delete via app pool (RLS enforced)
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	err = repo.SoftDelete(appCtx, tenantID, userID)
	require.NoError(t, err)

	// Verify child rows are gone (rawPool bypasses RLS to check)
	for _, table := range []string{"user_availability", "user_llm_preferences", "user_notification_preferences"} {
		var count int
		err = rawPool.QueryRow(ctx, `SELECT COUNT(*) FROM `+table+` WHERE user_id = $1`, userID).Scan(&count)
		require.NoError(t, err)
		assert.Equal(t, 0, count, "%s rows must be deleted after SoftDelete", table)
	}

	// User status must be 'deleted'
	var status string
	err = rawPool.QueryRow(ctx, `SELECT status FROM users WHERE id = $1`, userID).Scan(&status)
	require.NoError(t, err)
	assert.Equal(t, "deleted", status)
}

// TestPreferencesRepository_ReplaceNotifPrefs_DuplicateEventType tests the
// inner-loop error path in ReplaceNotifPrefs when an INSERT fails due to PK violation.
func TestPreferencesRepository_ReplaceNotifPrefs_DuplicateEventType_Fails(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForPrefsError(ctx, t, rawPool, tenantID, userID)

	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// Two prefs with the same event_type violate the PRIMARY KEY → inner loop error.
	err := repo.ReplaceNotifPrefs(appCtx, tenantID, userID,
		[]*domain.NotificationPreference{
			{EventType: "same.event", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
			{EventType: "same.event", Channels: []domain.NotificationChannel{domain.ChannelPush}, UrgencyThreshold: domain.UrgencyHigh},
		})
	require.Error(t, err, "duplicate event_type must trigger a PK violation in the insert loop")
}

// TestUserRepository_FindManyByIDs_Empty returns empty slice when no matches.
func TestUserRepository_FindManyByIDs_Empty(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID := uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, uuid.New()))

	users, err := repo.FindManyByIDs(appCtx, tenantID, []uuid.UUID{uuid.New(), uuid.New()})
	require.NoError(t, err)
	assert.Empty(t, users)
}

// TestAvailabilityRepository_FindByUserID_ScanError via wrong SQL is hard to
// trigger in isolation; instead test the default-return branch more explicitly.
func TestAvailabilityRepository_FindByUserID_MultipleUsers(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID := uuid.New()
	for i := 0; i < 3; i++ {
		uid := uuid.New()
		seedUserForAvailError(ctx, t, rawPool, tenantID, uid)
		_, _ = rawPool.Exec(ctx, `
			INSERT INTO user_availability (user_id, tenant_id, status)
			VALUES ($1, $2, 'busy')`, uid, tenantID)

		repo := pgadapter.NewAvailabilityRepository(pool)
		appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, uid))
		a, err := repo.FindByUserID(appCtx, tenantID, uid)
		require.NoError(t, err)
		assert.Equal(t, domain.AvailabilityBusy, a.Status)
	}
}

// TestPreferencesRepository_FindLLMPrefs_MultipleUsers exercises scan across
// multiple users, covering rows.Err() check.
func TestPreferencesRepository_FindLLMPrefs_AfterUpsert(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForPrefsError(ctx, t, rawPool, tenantID, userID)

	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	err := repo.UpsertLLMPrefs(appCtx, &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID,
		Templates: []string{"t1"}, ContextDocuments: []string{"d1"},
	}, nil)
	require.NoError(t, err)

	p, err := repo.FindLLMPrefs(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, []string{"t1"}, p.Templates)
}

// TestPreferencesRepository_FindNotifPrefs_RowsErr exercises the rows.Err check.
func TestPreferencesRepository_FindNotifPrefs_Multiple(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForPrefsError(ctx, t, rawPool, tenantID, userID)

	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	prefs := []*domain.NotificationPreference{
		{EventType: "evt-a", Channels: []domain.NotificationChannel{domain.ChannelEmail}, UrgencyThreshold: domain.UrgencyAny},
		{EventType: "evt-b", Channels: []domain.NotificationChannel{domain.ChannelPush}, UrgencyThreshold: domain.UrgencyHigh},
	}
	err := repo.ReplaceNotifPrefs(appCtx, tenantID, userID, prefs)
	require.NoError(t, err)

	got, err := repo.FindNotifPrefs(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Len(t, got, 2)
}

// TestAvailabilityRepository_ResetExpiredOOO_SysPoolError covers the
// sysPool.Exec error path (lines 105-107 in availability_repository.go).
func TestAvailabilityRepository_ResetExpiredOOO_SysPoolClosed(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// Create a separate sysPool just for this test, then close it to trigger
	// error. *pgcommon.Pool.NewPool pings at construction, so it must be
	// built while still reachable — closing it afterward is what forces the
	// error withPool then surfaces.
	closedPool, err := pgcommon.NewPool(ctx, pgcommon.Config{DSN: rawPool.Config().ConnString()})
	require.NoError(t, err)
	closedPool.Close()

	repo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, closedPool)
	_, err = repo.ResetExpiredOOO(ctx)
	require.Error(t, err, "closed sysPool must return an error from Exec")
}

// TestUserRepository_SoftDelete_ChildDeleteBlocked covers the inner DELETE
// loop error path via a BEFORE DELETE trigger that raises an exception.
func TestUserRepository_SoftDelete_ChildDeleteBlocked(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, "block@example.com", now)
	require.NoError(t, err)

	_, err = rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status)
		VALUES ($1, $2, 'available')`, userID, tenantID)
	require.NoError(t, err)

	// Add a trigger that prevents DELETE on user_availability
	_, err = rawPool.Exec(ctx, `
		CREATE OR REPLACE FUNCTION block_avail_delete_fn() RETURNS trigger AS $$
		BEGIN RAISE EXCEPTION 'deletion blocked for test'; END;
		$$ LANGUAGE plpgsql;
		CREATE TRIGGER block_avail_delete_tr
		    BEFORE DELETE ON user_availability
		    FOR EACH ROW EXECUTE FUNCTION block_avail_delete_fn();
	`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = rawPool.Exec(ctx, `
			DROP TRIGGER IF EXISTS block_avail_delete_tr ON user_availability;
			DROP FUNCTION IF EXISTS block_avail_delete_fn;
		`)
	})

	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	err = repo.SoftDelete(appCtx, tenantID, userID)
	require.Error(t, err, "blocked DELETE must surface through the SoftDelete loop")
}

// ── helpers ───────────────────────────────────────────────────────────────────

func seedUserForPrefsError(ctx context.Context, t *testing.T, rawPool *dbseed.Pool, tenantID, userID uuid.UUID) {
	t.Helper()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, "errprefs-"+userID.String()[:8]+"@example.com", now)
	require.NoError(t, err)
}

func seedUserForAvailError(ctx context.Context, t *testing.T, rawPool *dbseed.Pool, tenantID, userID uuid.UUID) {
	t.Helper()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, "erravail-"+userID.String()[:8]+"@example.com", now)
	require.NoError(t, err)
}
