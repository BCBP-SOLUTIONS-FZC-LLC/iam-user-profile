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

	// Seed one old row in rls_violation_log (logged_at 2 hours ago).
	_, err = rawPool.Exec(ctx,
		`INSERT INTO rls_violation_log (table_name, violation_type, logged_at) VALUES ($1, $2, $3)`,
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

// Ensure errors import is used (suppress unused import if no test above references it).
var _ = errors.New
