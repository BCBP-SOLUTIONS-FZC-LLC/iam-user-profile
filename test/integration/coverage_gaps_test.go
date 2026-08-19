//go:build integration

package integration_test

import (
	"context"
	"errors"
	"testing"
	"time"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── db.go: TxRunner, RunInTx, withTx, withPool tx-branch ─────────────────────

// TestTxRunner_RunInTx_Success covers NewTxRunner, RunInTx, withTx, and the
// withPool "join existing tx" branch in a single pass.
func TestTxRunner_RunInTx_Success(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "txrunner@example.com")

	txRunner := pgadapter.NewTxRunner(pool, nil)
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	var found *domain.User
	err := txRunner.RunInTx(appCtx, func(txCtx context.Context) error {
		// txCtx carries an active pgx.Tx via withTx.
		// FindByID → withPool → finds the tx in context (hits the tx branch).
		var ferr error
		found, ferr = repo.FindByID(txCtx, tenantID, userID)
		return ferr
	})
	require.NoError(t, err)
	assert.Equal(t, userID, found.ID)
}

// ── preferences: UpsertLLMPrefs with matching expectedVersion (return nil) ───

// TestPreferencesRepository_UpsertLLMPrefs_WithVersion_Success covers the
// success branch inside the expectedVersion != nil path (RowsAffected > 0 → return nil).
func TestPreferencesRepository_UpsertLLMPrefs_WithVersion_Success(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForPrefs(ctx, t, rawPool, tenantID, userID)

	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// Create the row without a version constraint.
	err := repo.UpsertLLMPrefs(appCtx, &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID, PreferredModel: "model-v1",
	}, nil)
	require.NoError(t, err)

	// Read back to get the current record_version.
	p, err := repo.FindLLMPrefs(appCtx, tenantID, userID)
	require.NoError(t, err)

	// Upsert with the correct version → RowsAffected == 1 → return nil.
	err = repo.UpsertLLMPrefs(appCtx, &domain.LLMPreferences{
		UserID: userID, TenantID: tenantID, PreferredModel: "model-v2",
	}, &p.RecordVersion)
	require.NoError(t, err)

	got, err := repo.FindLLMPrefs(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "model-v2", got.PreferredModel)
}

// ── user_repository: Upsert with nil Credentials ─────────────────────────────

// TestUserRepository_Upsert_NilCredentials exercises the nil-credentials guard.
func TestUserRepository_Upsert_NilCredentials(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	now := time.Now().UTC()
	user := &domain.User{
		ID: userID, TenantID: tenantID, Email: fixtures.StrPtr("nil-creds@example.com"),
		DisplayName: "Nil Creds", Timezone: "UTC", Locale: "en-US",
		Status:      domain.UserStatusActive,
		Credentials: nil, // triggers the nil guard branch
		CreatedAt:   now, UpdatedAt: now,
	}
	err := repo.Upsert(appCtx, user)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{}, user.Credentials)
}

// ── Context-cancel: "return nil, err" paths (non-ErrNoRows errors) ────────────

// TestUserRepository_FindByID_ContextError covers the "return nil, err" branch
// when the pool cannot begin a transaction because the context is already cancelled.
func TestUserRepository_FindByID_ContextError(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	appCtx := fixtures.WithGUC(cancelledCtx, fixtures.NewRC(tenantID, userID))

	_, err := repo.FindByID(appCtx, tenantID, userID)
	require.Error(t, err)
	assert.False(t, errors.Is(err, domain.ErrUserNotFound))
}

// TestAvailabilityRepository_FindByUserID_ContextError covers "return nil, err"
// when context cancellation prevents the transaction from starting.
func TestAvailabilityRepository_FindByUserID_ContextError(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewAvailabilityRepository(pool)

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	appCtx := fixtures.WithGUC(cancelledCtx, fixtures.NewRC(tenantID, userID))

	_, err := repo.FindByUserID(appCtx, tenantID, userID)
	require.Error(t, err)
}

// TestPreferencesRepository_FindLLMPrefs_ContextError covers "return nil, err"
// when context cancellation prevents the transaction from starting.
func TestPreferencesRepository_FindLLMPrefs_ContextError(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewPreferencesRepository(pool)

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	appCtx := fixtures.WithGUC(cancelledCtx, fixtures.NewRC(tenantID, userID))

	_, err := repo.FindLLMPrefs(appCtx, tenantID, userID)
	require.Error(t, err)
}

// ── TxRunner + expired context: exec/query error paths ───────────────────────
//
// These tests inject a live pgx.Tx into context via TxRunner so withPool takes
// the "join existing tx" branch, then use an already-expired deadline context to
// force pgx to reject the query/exec immediately. The outer TxRunner transaction
// (using the valid appCtx) is unaffected and commits cleanly.

// TestUserRepository_FindManyByIDs_QueryError exercises the early-return when
// tx.Query fails inside FindManyByIDs.
func TestUserRepository_FindManyByIDs_QueryError(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	txRunner := pgadapter.NewTxRunner(pool, nil)
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	err := txRunner.RunInTx(appCtx, func(txCtx context.Context) error {
		deadCtx, cancel := context.WithTimeout(txCtx, 0)
		defer cancel()
		_, innerErr := repo.FindManyByIDs(deadCtx, tenantID, []uuid.UUID{userID})
		assert.Error(t, innerErr)
		return nil
	})
	require.NoError(t, err)
}

// TestPreferencesRepository_FindNotifPrefs_QueryError exercises the tx.Query
// error path inside FindNotifPrefs.
func TestPreferencesRepository_FindNotifPrefs_QueryError(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	txRunner := pgadapter.NewTxRunner(pool, nil)
	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	err := txRunner.RunInTx(appCtx, func(txCtx context.Context) error {
		deadCtx, cancel := context.WithTimeout(txCtx, 0)
		defer cancel()
		_, innerErr := repo.FindNotifPrefs(deadCtx, tenantID, userID)
		assert.Error(t, innerErr)
		return nil
	})
	require.NoError(t, err)
}

// TestUserRepository_Update_ExecError exercises the exec-error return in Update.
func TestUserRepository_Update_ExecError(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	txRunner := pgadapter.NewTxRunner(pool, nil)
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	err := txRunner.RunInTx(appCtx, func(txCtx context.Context) error {
		deadCtx, cancel := context.WithTimeout(txCtx, 0)
		defer cancel()
		u := &domain.User{ID: userID, TenantID: tenantID}
		innerErr := repo.Update(deadCtx, u, nil)
		assert.Error(t, innerErr)
		return nil
	})
	require.NoError(t, err)
}

// TestAvailabilityRepository_Upsert_ExecError exercises the exec-error return
// inside AvailabilityRepository.Upsert.
func TestAvailabilityRepository_Upsert_ExecError(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	txRunner := pgadapter.NewTxRunner(pool, nil)
	repo := pgadapter.NewAvailabilityRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	err := txRunner.RunInTx(appCtx, func(txCtx context.Context) error {
		deadCtx, cancel := context.WithTimeout(txCtx, 0)
		defer cancel()
		a := &domain.Availability{UserID: userID, TenantID: tenantID, Status: domain.AvailabilityBusy}
		innerErr := repo.Upsert(deadCtx, a, nil)
		assert.Error(t, innerErr)
		return nil
	})
	require.NoError(t, err)
}

// TestPreferencesRepository_UpsertLLMPrefs_ExecError exercises the exec-error
// path inside the expectedVersion != nil branch of UpsertLLMPrefs.
func TestPreferencesRepository_UpsertLLMPrefs_ExecError(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	txRunner := pgadapter.NewTxRunner(pool, nil)
	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	version := int64(1)
	err := txRunner.RunInTx(appCtx, func(txCtx context.Context) error {
		deadCtx, cancel := context.WithTimeout(txCtx, 0)
		defer cancel()
		innerErr := repo.UpsertLLMPrefs(deadCtx, &domain.LLMPreferences{
			UserID: userID, TenantID: tenantID,
		}, &version)
		assert.Error(t, innerErr)
		return nil
	})
	require.NoError(t, err)
}

// TestPreferencesRepository_ReplaceNotifPrefs_DeleteError exercises the early
// return when the initial DELETE fails in ReplaceNotifPrefs.
func TestPreferencesRepository_ReplaceNotifPrefs_DeleteError(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	txRunner := pgadapter.NewTxRunner(pool, nil)
	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	err := txRunner.RunInTx(appCtx, func(txCtx context.Context) error {
		deadCtx, cancel := context.WithTimeout(txCtx, 0)
		defer cancel()
		innerErr := repo.ReplaceNotifPrefs(deadCtx, tenantID, userID, nil)
		assert.Error(t, innerErr)
		return nil
	})
	require.NoError(t, err)
}

// TestUserRepository_SoftDelete_UpdateError exercises the early-return when
// the initial UPDATE users SET ... fails inside SoftDelete.
func TestUserRepository_SoftDelete_UpdateError(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	txRunner := pgadapter.NewTxRunner(pool, nil)
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	err := txRunner.RunInTx(appCtx, func(txCtx context.Context) error {
		deadCtx, cancel := context.WithTimeout(txCtx, 0)
		defer cancel()
		innerErr := repo.SoftDelete(deadCtx, tenantID, userID)
		assert.Error(t, innerErr)
		return nil
	})
	require.NoError(t, err)
}

// ── db.go: TxRunner.RunInTx with non-nil event publisher → txBoundPublisher.EnqueueCtx ──

// TestTxRunner_RunInTx_WithEventsPublisher covers the r.events != nil branch in
// RunInTx (creates txBoundPublisher) and exercises txBoundPublisher.EnqueueCtx
// (delegates to EventPublisher.Enqueue which inserts into outbox_events).
func TestTxRunner_RunInTx_WithEventsPublisher(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "txrunner-events@example.com")

	pub := pgadapter.NewOutboxPublisher("iam-user-profile")
	txRunner := pgadapter.NewTxRunner(pool, pub)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	err := txRunner.RunInTx(appCtx, func(txCtx context.Context) error {
		ctxPub, ok := port.EventPublisherFromContext(txCtx)
		if !ok {
			t.Fatal("expected context event publisher from TxRunner")
		}
		return ctxPub.EnqueueCtx(txCtx, &domain.DomainEvent{
			ID:       uuid.New().String(),
			Type:     domain.EventUserProvisioned,
			Subject:  userID.String(),
			Actor:    userID.String(),
			TenantID: tenantID,
			UserID:   userID,
			Data:     domain.UserProvisionedPayload{UserID: userID, Email: "txrunner-events@example.com"},
		})
	})
	require.NoError(t, err)
}

// ── maintenance.go: NewMaintenanceSweeper + CleanOldRows ─────────────────────

// TestMaintenanceSweeper_CleanOldRows_NoRows verifies CleanOldRows on empty
// system tables returns zero deleted counts and no error.
func TestMaintenanceSweeper_CleanOldRows_NoRows(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// Use a dummy GUC context; system tables have no per-tenant RLS.
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(uuid.New(), uuid.New()))

	sweeper := pgadapter.NewMaintenanceSweeper(pool)
	peDel, rlsDel, err := sweeper.CleanOldRows(appCtx, 1*time.Hour, 1*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, int64(0), peDel)
	assert.Equal(t, int64(0), rlsDel)
}

// TestMaintenanceSweeper_CleanOldRows_DeletesExpiredRows seeds old rows in
// processed_events and rls_violation_log, then asserts they are removed.
func TestMaintenanceSweeper_CleanOldRows_DeletesExpiredRows(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// Seed one old row in processed_events (processed_at 2 hours ago).
	_, err := rawPool.Exec(ctx,
		`INSERT INTO processed_events (event_id, consumer, processed_at) VALUES ($1, $2, $3)`,
		uuid.New().String(), "test-consumer", time.Now().UTC().Add(-2*time.Hour),
	)
	require.NoError(t, err)

	// Seed one old row in rls_violation_log (occurred_at 2 hours ago).
	_, err = rawPool.Exec(ctx,
		`INSERT INTO rls_violation_log (table_name, violation_type, occurred_at) VALUES ($1, $2, $3)`,
		"users", "tenant_mismatch", time.Now().UTC().Add(-2*time.Hour),
	)
	require.NoError(t, err)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(uuid.New(), uuid.New()))
	sweeper := pgadapter.NewMaintenanceSweeper(pool)

	// TTL = 1 hour: rows older than 1h should be deleted.
	peDel, rlsDel, err := sweeper.CleanOldRows(appCtx, 1*time.Hour, 1*time.Hour)
	require.NoError(t, err)
	assert.Equal(t, int64(1), peDel)
	assert.Equal(t, int64(1), rlsDel)
}

// TestMaintenanceSweeper_CleanOldRows_TableMissing covers `return e` inside CleanOldRows
// when the first DELETE (processed_events) fails due to the table not existing.
// Dropping the table before the call forces the Exec to fail → error path covered.
func TestMaintenanceSweeper_CleanOldRows_TableMissing(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// Drop processed_events so the first DELETE inside CleanOldRows fails.
	_, err := rawPool.Exec(ctx, `DROP TABLE IF EXISTS processed_events`)
	require.NoError(t, err, "must be able to drop table for this test")

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(uuid.New(), uuid.New()))
	sweeper := pgadapter.NewMaintenanceSweeper(pool)

	_, _, err = sweeper.CleanOldRows(appCtx, 1*time.Hour, 1*time.Hour)
	// DELETE on a non-existent table returns a DB error → `return e` branch covered.
	require.Error(t, err)
}

// TestMaintenanceSweeper_CleanOldRows_SecondTableMissing covers the second `return e`
// inside CleanOldRows when rls_violation_log DELETE fails (processed_events succeeds).
func TestMaintenanceSweeper_CleanOldRows_SecondTableMissing(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// Drop only rls_violation_log so the SECOND DELETE fails.
	// processed_events still exists → first DELETE succeeds.
	_, err := rawPool.Exec(ctx, `DROP TABLE IF EXISTS rls_violation_log CASCADE`)
	require.NoError(t, err)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(uuid.New(), uuid.New()))
	sweeper := pgadapter.NewMaintenanceSweeper(pool)

	_, _, err = sweeper.CleanOldRows(appCtx, 1*time.Hour, 1*time.Hour)
	// First DELETE succeeds (processed_events exists); second fails → second `return e`.
	require.Error(t, err)
}

// TestUserRepository_Upsert_ExecFailure covers the `return err` in Upsert
// when the INSERT fails with a non-email unique violation.
func TestUserRepository_Upsert_UsersTableMissing(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// Drop users table so Upsert's Exec fails with a table-not-found error.
	_, err := rawPool.Exec(ctx, `DROP TABLE IF EXISTS users CASCADE`)
	require.NoError(t, err)

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewUserRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	email := "upsert-fail@example.com"
	user := &domain.User{
		ID:          userID,
		TenantID:    tenantID,
		Email:       &email,
		DisplayName: "Test",
		Status:      domain.UserStatusActive,
		Credentials: map[string]string{},
	}
	err = repo.Upsert(appCtx, user)
	require.Error(t, err, "must fail when users table does not exist")
}

// TestAvailabilityRepository_ResetExpiredOOO_TableMissing covers the
// `if err != nil { return err }` in the fallback pool path (lines 128-130)
// when tx.Query fails because user_availability table doesn't exist.
func TestAvailabilityRepository_ResetExpiredOOO_TableMissing(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// Drop user_availability so the fallback pool UPDATE query fails.
	_, err := rawPool.Exec(ctx, `DROP TABLE IF EXISTS user_availability CASCADE`)
	require.NoError(t, err)

	// Use NewAvailabilityRepository (no sysPool) → uses fallback pool path.
	repo := pgadapter.NewAvailabilityRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(uuid.New(), uuid.New()))

	_, err = repo.ResetExpiredOOO(appCtx)
	require.Error(t, err, "must fail when user_availability table does not exist")
}

// TestPreferencesRepository_FindNotifPrefs_TableMissing covers the
// `return err` when tx.Query fails in FindNotifPrefs.
func TestPreferencesRepository_FindNotifPrefs_TableMissing(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// Drop user_notification_preferences so the Query fails.
	_, err := rawPool.Exec(ctx, `DROP TABLE IF EXISTS user_notification_preferences CASCADE`)
	require.NoError(t, err)

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	_, err = repo.FindNotifPrefs(appCtx, tenantID, userID)
	require.Error(t, err, "must fail when table does not exist")
}

// TestAvailabilityRepository_ResetExpiredOOO_ScanError covers the `return nil, err`
// inside the scanRows closure when rows.Scan fails on a non-UUID value.
func TestAvailabilityRepository_ResetExpiredOOO_ScanError(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "scan-err@example.com")

	// Seed an expired OOO row while the schema is intact.
	past := time.Now().UTC().Add(-2 * time.Hour)
	_, err := rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
		VALUES ($1, $2, 'ooo', $3, $4)`,
		userID, tenantID, past.Add(-24*time.Hour), past)
	require.NoError(t, err)

	// Drop all FK constraints on user_availability so we can change the column type.
	_, err = rawPool.Exec(ctx, `
		DO $$
		DECLARE r RECORD;
		BEGIN
			FOR r IN SELECT conname FROM pg_constraint
			         WHERE conrelid = 'user_availability'::regclass AND contype = 'f'
			LOOP
				EXECUTE format('ALTER TABLE user_availability DROP CONSTRAINT %I', r.conname);
			END LOOP;
		END $$`)
	require.NoError(t, err)

	// Change user_id to TEXT so we can store a non-UUID value.
	_, err = rawPool.Exec(ctx, `ALTER TABLE user_availability ALTER COLUMN user_id TYPE TEXT USING user_id::TEXT`)
	require.NoError(t, err)

	_, err = rawPool.Exec(ctx, `UPDATE user_availability SET user_id = 'not-a-valid-uuid' WHERE tenant_id = $1`, tenantID)
	require.NoError(t, err)

	repo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, ctx, rawPool))
	_, err = repo.ResetExpiredOOO(ctx)
	require.Error(t, err, "Scan into uuid.UUID must fail for a non-UUID text value")
}

// TestPreferencesRepository_FindNotifPrefs_ScanError covers the `return err`
// inside the rows.Next() loop in FindNotifPrefs when Scan fails.
// We drop the touch_row trigger + CHECK constraint, ALTER record_version to TEXT,
// then INSERT a row with record_version = 'not-an-integer' so scanning into int64
// fails.
func TestPreferencesRepository_FindNotifPrefs_ScanError(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "notif-scan@example.com")

	// Drop the trigger and CHECK constraint so we can alter record_version.
	_, err := rawPool.Exec(ctx, `DROP TRIGGER IF EXISTS user_notification_preferences_touch_row ON user_notification_preferences`)
	require.NoError(t, err)

	_, err = rawPool.Exec(ctx, `ALTER TABLE user_notification_preferences DROP CONSTRAINT IF EXISTS user_notification_preferences_record_version_check`)
	require.NoError(t, err)

	// Change record_version from BIGINT to TEXT so we can store a non-integer.
	// record_version is NOT in the WHERE clause, so the row is still returned by
	// FindNotifPrefs (which filters only on user_id, tenant_id, deleted_at IS NULL).
	_, err = rawPool.Exec(ctx, `ALTER TABLE user_notification_preferences ALTER COLUMN record_version TYPE TEXT USING record_version::TEXT`)
	require.NoError(t, err)

	// Insert a row with an invalid record_version.
	_, err = rawPool.Exec(ctx, `
		INSERT INTO user_notification_preferences
		    (user_id, tenant_id, event_type, channels, urgency_threshold, record_version, updated_at)
		VALUES ($1, $2, 'test.event', ARRAY['email'], 'any', 'not-an-integer', now())`,
		userID, tenantID)
	require.NoError(t, err)

	repo := pgadapter.NewPreferencesRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	_, err = repo.FindNotifPrefs(appCtx, tenantID, userID)
	require.Error(t, err, "Scan into int64 must fail for a non-integer text value")
}

// Ensure errors import is used (suppress unused import if no test above references it).
var _ = errors.New
