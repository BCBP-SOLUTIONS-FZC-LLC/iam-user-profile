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

func TestAvailabilityRepository_FindByUserID_DefaultWhenAbsent(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	repo := pgadapter.NewAvailabilityRepository(pool)

	a, err := repo.FindByUserID(fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID)), tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityAvailable, a.Status)
	assert.Equal(t, userID, a.UserID)
}

func TestAvailabilityRepository_Upsert_Create(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForAvail(ctx, t, rawPool, tenantID, userID)
	repo := pgadapter.NewAvailabilityRepository(pool)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	avail := &domain.Availability{
		UserID: userID, TenantID: tenantID, Status: domain.AvailabilityBusy,
	}
	err := repo.Upsert(appCtx, avail, nil)
	require.NoError(t, err)

	got, err := repo.FindByUserID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityBusy, got.Status)
}

func TestAvailabilityRepository_Upsert_UpdateExisting(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForAvail(ctx, t, rawPool, tenantID, userID)
	_, err := rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status)
		VALUES ($1, $2, 'available')`, userID, tenantID)
	require.NoError(t, err)

	repo := pgadapter.NewAvailabilityRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	avail := &domain.Availability{
		UserID: userID, TenantID: tenantID, Status: domain.AvailabilityBusy,
	}
	err = repo.Upsert(appCtx, avail, nil)
	require.NoError(t, err)

	got, err := repo.FindByUserID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityBusy, got.Status)
}

func TestAvailabilityRepository_Upsert_OOO_WithWindow(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForAvail(ctx, t, rawPool, tenantID, userID)
	repo := pgadapter.NewAvailabilityRepository(pool)

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	from := time.Now().UTC()
	until := from.Add(72 * time.Hour)
	avail := &domain.Availability{
		UserID: userID, TenantID: tenantID, Status: domain.AvailabilityOOO,
		OOOFrom: &from, OOOUntil: &until, Note: "on vacation",
	}
	err := repo.Upsert(appCtx, avail, nil)
	require.NoError(t, err)

	got, err := repo.FindByUserID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityOOO, got.Status)
	assert.Equal(t, "on vacation", got.Note)
	assert.NotNil(t, got.OOOFrom)
	assert.NotNil(t, got.OOOUntil)
}

func TestAvailabilityRepository_Upsert_VersionConflict(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForAvail(ctx, t, rawPool, tenantID, userID)
	_, err := rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, record_version)
		VALUES ($1, $2, 'available', 5)`, userID, tenantID)
	require.NoError(t, err)

	repo := pgadapter.NewAvailabilityRepository(pool)
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	wrongVersion := int64(2)
	err = repo.Upsert(appCtx, &domain.Availability{
		UserID: userID, TenantID: tenantID, Status: domain.AvailabilityBusy,
	}, &wrongVersion)
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrVersionConflict)
}

func TestAvailabilityRepository_ResetExpiredOOO(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForAvail(ctx, t, rawPool, tenantID, userID)

	// Insert an expired OOO record directly (ooo_until in the past)
	past := time.Now().UTC().Add(-1 * time.Hour)
	_, err := rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
		VALUES ($1, $2, 'ooo', $3, $4)`,
		userID, tenantID, past.Add(-24*time.Hour), past)
	require.NoError(t, err)

	// ResetExpiredOOO must use a privileged (superuser) pool to sweep all tenants.
	repo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, ctx, rawPool))
	expired, err := repo.ResetExpiredOOO(ctx)
	require.NoError(t, err)
	assert.Len(t, expired, 1)
	assert.Equal(t, userID, expired[0].UserID)
	assert.Equal(t, tenantID, expired[0].TenantID)
	assert.Equal(t, domain.AvailabilityAvailable, expired[0].Status)

	// After reset the user is available again
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	got, err := repo.FindByUserID(appCtx, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.AvailabilityAvailable, got.Status)
	assert.Nil(t, got.OOOUntil)
}

// ── helpers ───────────────────────────────────────────────────────────────────

// TestAvailabilityRepository_ResetExpiredOOO_EnqueueFnCalledExactlyOnce verifies
// the core idempotency property of ResetExpiredOOOAtomic: the enqueueFn is
// called exactly once for an expired OOO row on the first sweep, and zero times
// on a second sweep (the row is now 'available' — no longer expired).
// This guards against double-emission of UserAvailabilityChanged events under
// retries or concurrent sweeps. The outbox write itself is tested separately in
// TestOutboxPublisher_Enqueue_WritesRow and TestTxRunner_RunInTx_WithEventsPublisher.
func TestAvailabilityRepository_ResetExpiredOOO_EnqueueFnCalledExactlyOnce(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForAvail(ctx, t, rawPool, tenantID, userID)

	// Seed an OOO availability row that has already expired.
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
		VALUES ($1, $2, 'ooo', $3, $4)`,
		userID, tenantID, now.Add(-2*time.Hour), now.Add(-1*time.Minute),
	)
	require.NoError(t, err)

	sysPool := sysPoolForAvail(ctx, t, rawPool)
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPool)

	enqueued := 0
	enqueueFn := func(_ context.Context, _ *domain.Availability) error {
		enqueued++
		return nil
	}

	// First sweep: processes the one expired row; enqueueFn called once.
	count, err := availRepo.ResetExpiredOOOAtomic(ctx, enqueueFn)
	require.NoError(t, err)
	assert.Equal(t, 1, count, "first sweep must process exactly one expired row")
	assert.Equal(t, 1, enqueued, "enqueueFn must be called exactly once")

	// Second sweep: row is now 'available' — no expired OOO rows remain.
	count, err = availRepo.ResetExpiredOOOAtomic(ctx, enqueueFn)
	require.NoError(t, err)
	assert.Equal(t, 0, count, "second sweep must find no expired rows")
	assert.Equal(t, 1, enqueued, "enqueueFn must NOT be called again on second sweep")
}

// sysPoolForAvail creates a BYPASSRLS pool needed by ResetExpiredOOOAtomic.
func sysPoolForAvail(ctx context.Context, t *testing.T, rawPool *dbseed.Pool) *pgcommon.Pool {
	t.Helper()
	sysPool, err := pgcommon.NewPool(ctx, pgadapter.SystemPoolConfig(rawPool.DSN(), nil))
	require.NoError(t, err)
	t.Cleanup(sysPool.Close)
	return sysPool
}

func seedUserForAvail(ctx context.Context, t *testing.T, rawPool *dbseed.Pool, tenantID, userID uuid.UUID) {
	t.Helper()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, "avail-"+userID.String()[:8]+"@example.com", now,
	)
	require.NoError(t, err)
}
