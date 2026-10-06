//go:build integration

package integration_test

// LLD §4.4 sysPool coverage: exercise every branch of the BYPASSRLS reads
// used by the erasure reconciler and the compliance-metric exporters.
// Uses rawPool (postgres superuser) as the sysPool substitute — it has
// BYPASSRLS and can execute cross-tenant reads/updates.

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
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sysPoolFrom wraps rawPool's own DSN in a *pgcommon.Pool (no GUCProvider,
// so it sees across every tenant, matching production sysPool wiring) for
// tests in this package that need to pass a sysPool into the *WithSysPool
// constructors. rawPool itself stays a *dbseed.Pool — used directly for
// out-of-band setup/verification SQL throughout this package.
func sysPoolFrom(t *testing.T, ctx context.Context, rawPool *dbseed.Pool) *pgcommon.Pool {
	t.Helper()
	sysPool, err := pgcommon.NewPool(ctx, pgadapter.SystemPoolConfig(rawPool.Config().ConnString(), nil))
	require.NoError(t, err)
	t.Cleanup(sysPool.Close)
	return sysPool
}

// UserRepository.WithSysPool + the sysPool branch of ListSignatureErasurePending.
func TestUserRepository_ListSignatureErasurePending_WithSysPool_Enumerates(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// Seed two users in different tenants with pending erasure flags.
	tenantA, userA := uuid.New(), uuid.New()
	tenantB, userB := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantA, userA, "a@example.com")
	seedUser(ctx, t, rawPool, tenantB, userB, "b@example.com")
	_, err := rawPool.Exec(ctx, `
		UPDATE users SET signature_erasure_pending = true, signature_key = 'k'
		WHERE id IN ($1, $2)`, userA, userB)
	require.NoError(t, err)

	repo := pgadapter.NewUserRepository(pool).WithSysPool(sysPoolFrom(t, ctx, rawPool))
	rows, err := repo.ListSignatureErasurePending(ctx, 10)
	require.NoError(t, err)
	assert.Len(t, rows, 2, "sysPool must enumerate across tenants (BYPASSRLS)")
}

// UserRepository.CountSignatureErasurePending — sysPool branch.
func TestUserRepository_CountSignatureErasurePending_WithSysPool(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "c@example.com")
	_, err := rawPool.Exec(ctx, `UPDATE users SET signature_erasure_pending = true WHERE id = $1`, userID)
	require.NoError(t, err)

	repo := pgadapter.NewUserRepository(pool).WithSysPool(sysPoolFrom(t, ctx, rawPool))
	n, err := repo.CountSignatureErasurePending(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
}

// UserRepository.CountSignatureErasurePendingStale — both branches (sysPool + app pool).
func TestUserRepository_CountSignatureErasurePendingStale_WithSysPool(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "stale@example.com")
	// The touch_row trigger would overwrite any updated_at value we try to
	// backdate. Bypass triggers via session_replication_role=replica for a
	// single connection acquired from the pool.
	backdate := func(sql string, args ...any) {
		t.Helper()
		err := rawPool.WithConn(ctx, func(ctx context.Context, conn *pgxpool.Conn) error {
			if _, err := conn.Exec(ctx, `SET session_replication_role = replica`); err != nil {
				return err
			}
			if _, err := conn.Exec(ctx, sql, args...); err != nil {
				return err
			}
			_, err := conn.Exec(ctx, `SET session_replication_role = origin`)
			return err
		})
		require.NoError(t, err)
	}

	// Triggers are off in backdate (session_replication_role = replica), so
	// set the pending-since stamp (users_track_signature_erasure) explicitly.
	backdate(`UPDATE users SET signature_erasure_pending = true,
	                          signature_erasure_requested_at = now() - interval '30 minutes'
	          WHERE id = $1`, userID)

	repo := pgadapter.NewUserRepository(pool).WithSysPool(sysPoolFrom(t, ctx, rawPool))
	n, err := repo.CountSignatureErasurePendingStale(ctx, 15*time.Minute)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n, "sysPool must count stale-pending across tenants")

	// Fresh request (not stale) should not count.
	backdate(`UPDATE users SET signature_erasure_requested_at = now() WHERE id = $1`, userID)
	n, err = repo.CountSignatureErasurePendingStale(ctx, 15*time.Minute)
	require.NoError(t, err)
	assert.EqualValues(t, 0, n)
}

// UserRepository.CountSignatureErasurePendingStale — app-pool fallback branch.
func TestUserRepository_CountSignatureErasurePendingStale_NoSysPool_UsesAppPool(t *testing.T) {
	ctx := context.Background()
	pool, _, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// No sysPool wired — falls back to app pool. Query runs under RLS with no
	// tenant GUC set → returns 0. We're covering the fallback branch, not the
	// data path.
	repo := pgadapter.NewUserRepository(pool) // no WithSysPool()
	n, err := repo.CountSignatureErasurePendingStale(ctx, 15*time.Minute)
	require.NoError(t, err)
	assert.EqualValues(t, 0, n)
}

// UserRepository.ClearSignatureErasurePending — sysPool branch.
func TestUserRepository_ClearSignatureErasurePending_WithSysPool(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "clr@example.com")
	_, err := rawPool.Exec(ctx, `UPDATE users SET signature_erasure_pending = true WHERE id = $1`, userID)
	require.NoError(t, err)

	repo := pgadapter.NewUserRepository(pool).WithSysPool(sysPoolFrom(t, ctx, rawPool))
	require.NoError(t, repo.ClearSignatureErasurePending(ctx, tenantID, userID, ""))

	var pending bool
	err = rawPool.QueryRow(ctx,
		`SELECT signature_erasure_pending FROM users WHERE id = $1`, userID).Scan(&pending)
	require.NoError(t, err)
	assert.False(t, pending, "flag must be cleared after ClearSignatureErasurePending(sysPool)")
}

// AvailabilityRepository.ResetExpiredOOOAtomic — sysPool-closed error branch.
// Uses a closed *pgcommon.Pool so the candidate SELECT (and, had it gotten
// that far, the per-row WithTx call) fails immediately. Covers
// availability_repository.go's newRunInTxFn / candidate-query error paths.
func TestAvailabilityRepository_ResetExpiredOOOAtomic_BeginTxError(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// Seed an expired OOO row so ResetExpiredOOOAtomic finds a candidate.
	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "ooo@example.com")
	_, err := rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
		VALUES ($1, $2, 'ooo', now() - interval '2h', now() - interval '1h')
	`, userID, tenantID)
	require.NoError(t, err)

	// Build a second sysPool against the same live container, then close it —
	// *pgcommon.Pool.NewPool pings at construction, so it must be built while
	// still reachable; closing it afterward is what forces the error.
	brokenSys, err := pgcommon.NewPool(ctx, pgcommon.Config{DSN: rawPool.Config().ConnString()})
	require.NoError(t, err)
	brokenSys.Close()

	repo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, brokenSys)
	_, err = repo.ResetExpiredOOOAtomic(ctx, func(context.Context, *domain.Availability) error { return nil })
	require.Error(t, err, "ResetExpiredOOOAtomic with a closed sysPool must fail")
}

// MaintenanceSweeper.WithSysPool + CountProvisionalStale — both branches.
func TestMaintenanceSweeper_CountProvisionalStale_WithSysPool(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUser(ctx, t, rawPool, tenantID, userID, "prov@example.com")
	// Mark provisional and backdate so it exceeds the staleness cutoff.
	_, err := rawPool.Exec(ctx, `
		UPDATE users SET provisional = true, created_at = now() - interval '30 minutes'
		WHERE id = $1`, userID)
	require.NoError(t, err)

	sweeper := pgadapter.NewMaintenanceSweeper(pool).WithSysPool(sysPoolFrom(t, ctx, rawPool))
	n, err := sweeper.CountProvisionalStale(ctx, 15*time.Minute)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n, "sysPool must count stale provisional users cross-tenant")

	// Fallback branch (no sysPool) returns 0 under RLS.
	noSys := pgadapter.NewMaintenanceSweeper(pool)
	n, err = noSys.CountProvisionalStale(ctx, 15*time.Minute)
	require.NoError(t, err)
	assert.EqualValues(t, 0, n, "no sysPool + no GUC → RLS filters everything")
}
