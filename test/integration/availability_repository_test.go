//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/txcontext"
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

// TestAvailabilityRepository_ResetExpiredOOO_OutboxRowWrittenExactlyOnce verifies
// the atomic OOO expiry sweep property: when ResetExpiredOOOAtomic processes an
// expired OOO row, the enqueueFn is called exactly once and writes exactly one
// outbox_events row. A second call to the sweep with no new expired rows must
// produce no additional outbox rows (idempotency). This guards against
// double-emission of UserAvailabilityChanged events under retries or concurrent
// sweeps.
func TestAvailabilityRepository_ResetExpiredOOO_OutboxRowWrittenExactlyOnce(t *testing.T) {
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

	pub := fixtures.NewOutboxPublisher("iam-user-profile")
	sysPool := sysPoolForAvail(ctx, t, rawPool)
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPool)

	enqueued := 0
	enqueueFn := func(txCtx context.Context, a *domain.Availability) error {
		enqueued++
		return pub.Enqueue(pgadapter.WithTx(txCtx, txFromCtx(t, txCtx)), &domain.DomainEvent{
			ID:       uuid.New().String(),
			Type:     domain.EventUserAvailabilityChanged,
			Subject:  a.UserID.String(),
			Actor:    "iam-system",
			TenantID: a.TenantID,
			UserID:   a.UserID,
			Data: domain.UserAvailabilityChangedPayload{
				UserID: a.UserID, Status: a.Status,
			},
		})
	}

	// First sweep: should process the one expired row.
	count, err := availRepo.ResetExpiredOOOAtomic(ctx, enqueueFn)
	require.NoError(t, err)
	assert.Equal(t, 1, count, "first sweep must process exactly one expired row")
	assert.Equal(t, 1, enqueued, "enqueueFn must be called exactly once")

	var outboxCount int
	require.NoError(t, rawPool.QueryRow(ctx,
		`SELECT count(*) FROM outbox_events WHERE event_type = $1`,
		domain.EventUserAvailabilityChanged).Scan(&outboxCount))
	assert.Equal(t, 1, outboxCount, "exactly one outbox row must be written")

	// Second sweep: row is now 'available' — no expired OOO rows remain.
	count, err = availRepo.ResetExpiredOOOAtomic(ctx, enqueueFn)
	require.NoError(t, err)
	assert.Equal(t, 0, count, "second sweep must find no expired rows")
	assert.Equal(t, 1, enqueued, "enqueueFn must NOT be called again on second sweep")

	require.NoError(t, rawPool.QueryRow(ctx,
		`SELECT count(*) FROM outbox_events WHERE event_type = $1`,
		domain.EventUserAvailabilityChanged).Scan(&outboxCount))
	assert.Equal(t, 1, outboxCount, "outbox row count must not change on second sweep")
}

// sysPoolForAvail creates a BYPASSRLS pool needed by ResetExpiredOOOAtomic.
func sysPoolForAvail(ctx context.Context, t *testing.T, rawPool *dbseed.Pool) *pgcommon.Pool {
	t.Helper()
	sysPool, err := pgcommon.NewPool(ctx, pgadapter.SystemPoolConfig(rawPool.DSN(), nil))
	require.NoError(t, err)
	t.Cleanup(sysPool.Close)
	return sysPool
}

// txFromCtx retrieves the pgcommon.Tx from ctx (set by ResetExpiredOOOAtomic's
// per-row transaction). Used by the enqueueFn to write into the same transaction.
func txFromCtx(t *testing.T, ctx context.Context) pgcommon.Tx {
	t.Helper()
	tx, ok := txcontext.TxFromContext(ctx)
	require.True(t, ok, "enqueueFn must be called with an active transaction in context")
	return tx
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
