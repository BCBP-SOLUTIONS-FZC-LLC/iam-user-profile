//go:build integration

package postgres_test

// Integration tests for the second production-readiness review's database
// fixes: status-preserving provisioning upsert, insert-only stubs, LockLive,
// the half-window OOO activation guard, the erasure-request timestamp trigger and the
// SECURITY DEFINER hardening in 000001_schema and serialised LLM-preference
// writes.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedLiveUser(t *testing.T, ctx context.Context, exec func(context.Context, string, ...any) error, tenantID, userID uuid.UUID, status string) {
	t.Helper()
	require.NoError(t, exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, provisional, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, $4, true, 1, now(), now())`,
		userID, tenantID, fmt.Sprintf("u-%s@example.com", userID), status))
}

// The provisioning upsert's conflict branch must never write status: a stub
// disabled by an IdP PATCH stays disabled when its identity arrives.
func TestUserRepository_Upsert_NeverChangesStatus(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	exec := func(ctx context.Context, q string, a ...any) error { _, err := rawPool.Exec(ctx, q, a...); return err }
	tenantID, userID := uuid.New(), uuid.New()
	seedLiveUser(t, ctx, exec, tenantID, userID, "disabled")

	repo := pgadapter.NewUserRepository(pool)
	gctx := withGUC(ctx, &requestctx.RequestContext{UserID: userID, TenantID: tenantID})
	email := "real@example.com"
	require.NoError(t, repo.Upsert(gctx, &domain.User{
		ID: userID, TenantID: tenantID, Email: &email, DisplayName: "Real Name",
		Status: domain.UserStatusActive, Timezone: "UTC", Locale: "en-US",
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}))

	var status, name string
	var provisional bool
	require.NoError(t, rawPool.QueryRow(ctx, `SELECT status, display_name, provisional FROM users WHERE id = $1`, userID).Scan(&status, &name, &provisional))
	assert.Equal(t, "disabled", status, "enrichment must not re-enable")
	assert.Equal(t, "Real Name", name)
	assert.False(t, provisional)
}

// Insert never overwrites: the first-login stub must not clobber a user the
// Keycloak webhook already provisioned.
func TestUserRepository_Insert_DoesNothingOnExistingRow(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	exec := func(ctx context.Context, q string, a ...any) error { _, err := rawPool.Exec(ctx, q, a...); return err }
	tenantID, userID := uuid.New(), uuid.New()
	seedLiveUser(t, ctx, exec, tenantID, userID, "active")

	repo := pgadapter.NewUserRepository(pool)
	gctx := withGUC(ctx, &requestctx.RequestContext{UserID: userID, TenantID: tenantID})
	placeholder := "provisional+" + userID.String() + "@invalid"
	inserted, err := repo.Insert(gctx, &domain.User{
		ID: userID, TenantID: tenantID, Email: &placeholder, Status: domain.UserStatusActive,
		Provisional: true, Timezone: "UTC", Locale: "en-US", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	assert.False(t, inserted)

	var email string
	require.NoError(t, rawPool.QueryRow(ctx, `SELECT email FROM users WHERE id = $1`, userID).Scan(&email))
	assert.Equal(t, fmt.Sprintf("u-%s@example.com", userID), email, "existing row untouched")

	other := uuid.New()
	inserted, err = repo.Insert(withGUC(ctx, &requestctx.RequestContext{UserID: other, TenantID: tenantID}), &domain.User{
		ID: other, TenantID: tenantID, Email: ptr("new-" + other.String() + "@example.com"), Status: domain.UserStatusActive,
		Timezone: "UTC", Locale: "en-US", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	})
	require.NoError(t, err)
	assert.True(t, inserted)
}

func TestUserRepository_LockLive(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	exec := func(ctx context.Context, q string, a ...any) error { _, err := rawPool.Exec(ctx, q, a...); return err }
	tenantID, live, deleted := uuid.New(), uuid.New(), uuid.New()
	seedLiveUser(t, ctx, exec, tenantID, live, "disabled")
	seedLiveUser(t, ctx, exec, tenantID, deleted, "active")
	_, err := rawPool.Exec(ctx, `UPDATE users SET status = 'deleted', deleted_at = now() WHERE id = $1`, deleted)
	require.NoError(t, err)

	repo := pgadapter.NewUserRepository(pool)
	gctx := withGUC(ctx, &requestctx.RequestContext{UserID: live, TenantID: tenantID})
	status, err := repo.LockLive(gctx, tenantID, live, true)
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusDisabled, status)

	_, err = repo.LockLive(gctx, tenantID, deleted, false)
	require.ErrorIs(t, err, domain.ErrUserNotFound, "soft-deleted rows are not live")
	_, err = repo.LockLive(gctx, tenantID, uuid.New(), true)
	require.ErrorIs(t, err, domain.ErrUserNotFound)
}

// A half window (ooo_from without ooo_until) used to violate chk_ooo_window on
// activation and back the whole sweep off; it is now cleared, and the other
// due rows still activate.
func TestAvailabilityRepository_ActivatePendingOOOAtomic_HalfWindowClearedNotStalled(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	exec := func(ctx context.Context, q string, a ...any) error { _, err := rawPool.Exec(ctx, q, a...); return err }
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, ctx, rawPool))
	tenantID, half, due := uuid.New(), uuid.New(), uuid.New()
	seedLiveUser(t, ctx, exec, tenantID, half, "active")
	seedLiveUser(t, ctx, exec, tenantID, due, "active")
	now := time.Now().UTC()
	require.NoError(t, exec(ctx, `INSERT INTO user_availability (user_id, tenant_id, status, ooo_from) VALUES ($1, $2, 'available', $3)`,
		half, tenantID, now.Add(-time.Minute)))
	require.NoError(t, exec(ctx, `INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until) VALUES ($1, $2, 'available', $3, $4)`,
		due, tenantID, now.Add(-time.Minute), now.Add(time.Hour)))

	_, err := availRepo.ActivatePendingOOOAtomic(ctx, func(context.Context, *domain.Availability) error { return nil })
	require.NoError(t, err, "a half window must not fail the sweep")

	var halfStatus string
	var halfFrom *time.Time
	require.NoError(t, rawPool.QueryRow(ctx, `SELECT status, ooo_from FROM user_availability WHERE user_id = $1`, half).Scan(&halfStatus, &halfFrom))
	assert.Equal(t, "available", halfStatus)
	assert.Nil(t, halfFrom, "the half window is cleared")
	var dueStatus string
	require.NoError(t, rawPool.QueryRow(ctx, `SELECT status FROM user_availability WHERE user_id = $1`, due).Scan(&dueStatus))
	assert.Equal(t, "ooo", dueStatus)
}

// The stale-erasure clock starts when the flag flips, and a
// later profile write no longer resets it (updated_at did).
func TestSignatureErasureRequestedAt_TracksFlagNotUpdatedAt(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	exec := func(ctx context.Context, q string, a ...any) error { _, err := rawPool.Exec(ctx, q, a...); return err }
	tenantID, userID := uuid.New(), uuid.New()
	seedLiveUser(t, ctx, exec, tenantID, userID, "active")
	require.NoError(t, exec(ctx, `UPDATE users SET signature_key = 'k', signature_erasure_pending = true WHERE id = $1`, userID))
	// Backdate the request; then a profile edit touches updated_at only.
	require.NoError(t, exec(ctx, `UPDATE users SET signature_erasure_requested_at = now() - interval '1 hour' WHERE id = $1`, userID))
	require.NoError(t, exec(ctx, `UPDATE users SET display_name = 'edited' WHERE id = $1`, userID))

	repo := pgadapter.NewUserRepository(pool).WithSysPool(sysPoolFrom(t, ctx, rawPool))
	n, err := repo.CountSignatureErasurePendingStale(ctx, 15*time.Minute)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n, "an hour-old pending erasure is stale despite the recent edit")

	require.NoError(t, exec(ctx, `UPDATE users SET signature_erasure_pending = false WHERE id = $1`, userID))
	var requestedAt *time.Time
	require.NoError(t, rawPool.QueryRow(ctx, `SELECT signature_erasure_requested_at FROM users WHERE id = $1`, userID).Scan(&requestedAt))
	assert.Nil(t, requestedAt, "cleared with the flag")

	require.NoError(t, exec(ctx, `UPDATE users SET signature_erasure_pending = true WHERE id = $1`, userID))
	require.NoError(t, rawPool.QueryRow(ctx, `SELECT signature_erasure_requested_at FROM users WHERE id = $1`, userID).Scan(&requestedAt))
	require.NotNil(t, requestedAt)
	assert.WithinDuration(t, time.Now(), *requestedAt, time.Minute, "stamped when the flag flips true")
}

// The app role cannot write audit rows directly, while the
// RLS policies (rls_check_tenant → log_rls_violation) still work.
func TestLogRLSViolation_NotExecutableByAppRole(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	var canExec bool
	require.NoError(t, rawPool.QueryRow(ctx,
		`SELECT has_function_privilege('user_profile_app', 'public.log_rls_violation(text, uuid, text)', 'EXECUTE')`).Scan(&canExec))
	assert.False(t, canExec)

	var searchPath []string
	require.NoError(t, rawPool.QueryRow(ctx,
		`SELECT proconfig FROM pg_proc WHERE proname = 'log_rls_violation'`).Scan(&searchPath))
	assert.Contains(t, searchPath, "search_path=public, pg_temp")

	// A query as the app role with no tenant GUC still evaluates the policy
	// (and its definer-rights logging) without a permission error.
	_, err := pgadapter.NewUserRepository(pool).FindByID(ctx, uuid.New(), uuid.New())
	require.ErrorIs(t, err, domain.ErrUserNotFound)
}

// Two concurrent PATCHes of different LLM fields both survive: the write now
// locks the user and merges under the lock.
func TestUpdateLLMPrefs_ConcurrentPatches_NoLostUpdate(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	exec := func(ctx context.Context, q string, a ...any) error { _, err := rawPool.Exec(ctx, q, a...); return err }
	tenantID, userID := uuid.New(), uuid.New()
	seedLiveUser(t, ctx, exec, tenantID, userID, "active")

	userRepo := pgadapter.NewUserRepository(pool)
	txRunner := pgadapter.NewTxRunner(pool, nil) // no outbox tables in this harness
	svc := service.NewPreferencesService(pgadapter.NewPreferencesRepository(pool), &noopCache{}, txRunner,
		func() []string { return []string{"model-a"} }).WithUserLock(userRepo)
	gctx := withGUC(ctx, &requestctx.RequestContext{UserID: userID, TenantID: tenantID})

	for range 5 {
		model, tone := "model-a", "formal"
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err := svc.UpdateLLMPrefs(gctx, tenantID, userID, service.UpdateLLMPrefsInput{PreferredModel: &model})
			assert.NoError(t, err)
		}()
		go func() {
			defer wg.Done()
			_, err := svc.UpdateLLMPrefs(gctx, tenantID, userID, service.UpdateLLMPrefsInput{WritingTone: &tone})
			assert.NoError(t, err)
		}()
		wg.Wait()

		got, err := svc.GetLLMPrefs(gctx, tenantID, userID)
		require.NoError(t, err)
		assert.Equal(t, "model-a", got.PreferredModel)
		assert.Equal(t, tone, got.WritingTone)
		// Reset for the next round.
		require.NoError(t, exec(ctx, `DELETE FROM user_llm_preferences WHERE user_id = $1`, userID))
	}
}

func ptr(s string) *string { return &s }

// Insert and Upsert surface a duplicate email/username in the tenant as a
// domain conflict (409), not a raw 500.
func TestUserRepository_InsertAndUpsert_UniqueViolationsAreConflicts(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	tenantID, existing := uuid.New(), uuid.New()
	require.NoError(t, func() error {
		_, err := rawPool.Exec(ctx, `
			INSERT INTO users (id, tenant_id, email, username, status, record_version, created_at, updated_at)
			VALUES ($1, $2, 'taken@example.com', 'taken', 'active', 1, now(), now())`, existing, tenantID)
		return err
	}())

	repo := pgadapter.NewUserRepository(pool)
	newUser := func(email, username string) *domain.User {
		id := uuid.New()
		return &domain.User{ID: id, TenantID: tenantID, Email: &email, Username: username, Status: domain.UserStatusActive,
			Timezone: "UTC", Locale: "en-US", CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	}
	gctx := withGUC(ctx, &requestctx.RequestContext{UserID: existing, TenantID: tenantID})

	_, err := repo.Insert(gctx, newUser("taken@example.com", "fresh"))
	require.ErrorIs(t, err, domain.ErrUserAlreadyExists, "duplicate email on Insert")

	err = repo.Upsert(gctx, newUser("free@example.com", "taken"))
	require.ErrorIs(t, err, domain.ErrUserAlreadyExists, "duplicate username on Upsert")
}

// The startup role check: the system pool must be able to write. A
// BYPASSRLS but SELECT-only role (like admin_readonly) is reported, and the
// app role (DML grants) passes.
func TestPoolRolePosture_DetectsReadOnlySystemRole(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()

	app, err := pgadapter.PoolRolePosture(ctx, pool)
	require.NoError(t, err)
	assert.True(t, app.CanWrite)
	assert.False(t, app.BypassesRLS())

	_, err = rawPool.Exec(ctx, `CREATE ROLE ro_sys LOGIN PASSWORD 'ro' BYPASSRLS`)
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `GRANT CONNECT ON DATABASE user_profile TO ro_sys; GRANT USAGE ON SCHEMA public TO ro_sys; GRANT SELECT ON ALL TABLES IN SCHEMA public TO ro_sys`)
	require.NoError(t, err)
	roDSN := strings.Replace(rawPool.Config().ConnString(), "postgres:testpassword@", "ro_sys:ro@", 1)
	roPool, err := pgcommon.NewPool(ctx, pgadapter.SystemPoolConfig(roDSN, nil))
	require.NoError(t, err)
	t.Cleanup(roPool.Close)
	ro, err := pgadapter.PoolRolePosture(ctx, roPool)
	require.NoError(t, err)
	assert.True(t, ro.BypassRLS)
	assert.False(t, ro.CanWrite, "a read-only system role must be caught at startup")
}
