//go:build integration

package postgres_test

// LLD v10 postgres-layer integration tests. Every method that lives in
// internal/adapter/outbound/postgres/*.go and was added or extended for the
// v10 alignment gets exercised against a real testcontainers Postgres so
// coverage lifts to 100% for the LLD v10 additions.
//
// Tests covered here (T-61 .. T-71):
//   • TouchLastIdpSync                                — user_repository.go:279
//   • ListSignatureErasurePending                     — user_repository.go:293
//   • ClearSignatureErasurePending                    — user_repository.go:320
//   • CountSignatureErasurePending                    — user_repository.go:331
//   • ClearInboundDelegates                           — availability_repository.go:249
//   • ClaimRLSViolations                              — maintenance.go
//   • ResetExpiredOOOAtomic                           — availability_repository.go:164

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/dbseed"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// sysPoolFrom wraps rawPool's own DSN in a *pgcommon.Pool (no GUCProvider,
// so it sees across every tenant, matching production sysPool wiring) for
// tests that need to pass a sysPool into the *WithSysPool constructors.
// rawPool itself stays a *dbseed.Pool — these tests use it directly for
// out-of-band setup/verification SQL throughout this file.
func sysPoolFrom(t *testing.T, ctx context.Context, rawPool *dbseed.Pool) *pgcommon.Pool {
	t.Helper()
	sysPool, err := pgcommon.NewPool(ctx, pgadapter.SystemPoolConfig(rawPool.DSN(), nil))
	require.NoError(t, err)
	t.Cleanup(sysPool.Close)
	return sysPool
}

// ── LLD-v10 T-61: TouchLastIdpSync stamps the event_time ─────────────────────

func TestUserRepository_TouchLastIdpSync_StampsColumn(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewUserRepository(pool)

	tenantID, userID := uuid.New(), uuid.New()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, fmt.Sprintf("u-%s@example.com", userID), now,
	)
	require.NoError(t, err)

	rc := &requestctx.RequestContext{UserID: userID, TenantID: tenantID}
	ctxWithGUC := withGUC(ctx, rc)
	eventTime := time.Date(2026, 7, 10, 12, 0, 0, 0, time.UTC)
	require.NoError(t, repo.TouchLastIdpSync(ctxWithGUC, tenantID, userID, eventTime))

	u, err := repo.FindByID(ctxWithGUC, tenantID, userID)
	require.NoError(t, err)
	require.NotNil(t, u.LastIdpSyncAt)
	assert.True(t, u.LastIdpSyncAt.Equal(eventTime),
		"stored last_idp_sync_at must equal the input event_time (got %v, want %v)",
		u.LastIdpSyncAt, eventTime)
}

// ── LLD-v10 T-62..64: signature-erasure lifecycle on a real row ──────────────

func TestUserRepository_SignatureErasureLifecycle(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewUserRepository(pool)

	tenantID, userID := uuid.New(), uuid.New()
	key := fmt.Sprintf("%s/%s/signature", tenantID, userID)
	now := time.Now().UTC()
	// Seed a user with signature_erasure_pending=true (via superuser to
	// bypass RLS during setup).
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, signature_key,
		                    signature_erasure_pending, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', $4, true, 1, $5, $5)`,
		userID, tenantID, fmt.Sprintf("erase-%s@example.com", userID), key, now,
	)
	require.NoError(t, err)

	// The reconciler runs with a BYPASSRLS role in production. In this test
	// the pgcommon pool is the app role (RLS enforced), so we set the
	// tenant GUC via a RequestContext to allow reads. Cross-tenant
	// enumeration is a deployment concern verified separately (see
	// deploy/iam/policy.json + Helm ServiceAccount setup).
	rc := &requestctx.RequestContext{UserID: userID, TenantID: tenantID}
	ctxWithGUC := withGUC(ctx, rc)

	// T-62: List returns the row with all three fields populated.
	pending, err := repo.ListSignatureErasurePending(ctxWithGUC, 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	assert.Equal(t, tenantID, pending[0].TenantID)
	assert.Equal(t, userID, pending[0].UserID)
	assert.Equal(t, key, pending[0].SignatureKey)

	// T-63: Count matches list size.
	count, err := repo.CountSignatureErasurePending(ctxWithGUC)
	require.NoError(t, err)
	assert.EqualValues(t, 1, count)

	// T-64: Clear flips the flag; subsequent list is empty.
	require.NoError(t, repo.ClearSignatureErasurePending(ctxWithGUC, tenantID, userID, pending[0].SignatureKey))
	pending, err = repo.ListSignatureErasurePending(ctxWithGUC, 10)
	require.NoError(t, err)
	assert.Empty(t, pending, "flag must be cleared → list empty")
	count, err = repo.CountSignatureErasurePending(ctxWithGUC)
	require.NoError(t, err)
	assert.EqualValues(t, 0, count)
}

// ── GAP-01: signature_version_id persists through Update, survives FindByID,
// and is cleared alongside signature_key/signature_image_hash on confirmed
// erasure ────────────────────────────────────────────────────────────────

func TestUserRepository_SignatureVersionID_RoundTrip(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewUserRepository(pool)

	tenantID, userID := uuid.New(), uuid.New()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, fmt.Sprintf("sigver-%s@example.com", userID), now,
	)
	require.NoError(t, err)

	rc := &requestctx.RequestContext{UserID: userID, TenantID: tenantID}
	ctxWithGUC := withGUC(ctx, rc)

	// Confirming a signature upload (GetUserForSignatureUpdate's write path)
	// sets signature_key/signature_image_hash/signature_version_id together.
	user, err := repo.FindByID(ctxWithGUC, tenantID, userID)
	require.NoError(t, err)
	user.SignatureKey = fmt.Sprintf("%s/%s/signature", tenantID, userID)
	user.SignatureImageHash = "aabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccddaabbccdd"
	user.SignatureVersionID = "s3-version-1"
	require.NoError(t, repo.Update(ctxWithGUC, user, nil))

	got, err := repo.FindByID(ctxWithGUC, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "s3-version-1", got.SignatureVersionID,
		"signature_version_id must round-trip through Update/FindByID")

	// A second confirm (re-upload/replace) overwrites the stored version.
	got.SignatureVersionID = "s3-version-2"
	require.NoError(t, repo.Update(ctxWithGUC, got, nil))
	replaced, err := repo.FindByID(ctxWithGUC, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, "s3-version-2", replaced.SignatureVersionID)

	// ClearSignatureErasurePending (confirmed S3 erasure) clears
	// signature_version_id alongside signature_key/signature_image_hash —
	// only while the row is still pending on the erased key.
	replaced.SignatureErasurePending = true
	require.NoError(t, repo.Update(ctxWithGUC, replaced, nil))
	require.NoError(t, repo.ClearSignatureErasurePending(ctxWithGUC, tenantID, userID, replaced.SignatureKey))
	cleared, err := repo.FindByID(ctxWithGUC, tenantID, userID)
	require.NoError(t, err)
	assert.Empty(t, cleared.SignatureVersionID)
	assert.Empty(t, cleared.SignatureKey)
	assert.Empty(t, cleared.SignatureImageHash)
}

// ── GAP-02: ListActiveUserIDs enumerates a tenant's non-deleted users ────────

func TestUserRepository_ListActiveUserIDs(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewUserRepository(pool)

	tenantID := uuid.New()
	otherTenantID := uuid.New()
	active1, active2 := uuid.New(), uuid.New()
	deleted := uuid.New()
	otherTenantUser := uuid.New()
	now := time.Now().UTC()

	for _, u := range []struct {
		id, tenant uuid.UUID
		deletedAt  *time.Time
	}{
		{active1, tenantID, nil},
		{active2, tenantID, nil},
		{deleted, tenantID, &now},
		{otherTenantUser, otherTenantID, nil},
	} {
		_, err := rawPool.Exec(ctx, `
			INSERT INTO users (id, tenant_id, email, status, deleted_at, record_version, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, 1, $6, $6)`,
			u.id, u.tenant, fmt.Sprintf("u-%s@example.com", u.id),
			map[bool]string{true: "deleted", false: "active"}[u.deletedAt != nil],
			u.deletedAt, now,
		)
		require.NoError(t, err)
	}

	rc := &requestctx.RequestContext{UserID: active1, TenantID: tenantID}
	ctxWithGUC := withGUC(ctx, rc)

	ids, err := repo.ListActiveUserIDs(ctxWithGUC, tenantID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{active1, active2}, ids,
		"must return only non-deleted users scoped to tenantID")
}

// ── LLD-v10 T-65..66: ClearInboundDelegates sweep ────────────────────────────

func TestAvailabilityRepository_ClearInboundDelegates(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	availRepo := pgadapter.NewAvailabilityRepository(pool)

	tenantID := uuid.New()
	target := uuid.New()
	delegatorA := uuid.New()
	delegatorB := uuid.New()
	unrelatedTarget := uuid.New()
	unrelatedDelegator := uuid.New()
	now := time.Now().UTC()

	// Seed target + two delegators + unrelated pair via superuser.
	for _, id := range []uuid.UUID{target, delegatorA, delegatorB, unrelatedTarget, unrelatedDelegator} {
		_, err := rawPool.Exec(ctx, `
			INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
			VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
			id, tenantID, fmt.Sprintf("u-%s@example.com", id), now,
		)
		require.NoError(t, err)
	}
	// Both delegatorA and delegatorB point at `target`; unrelatedDelegator points at unrelatedTarget.
	for _, row := range []struct {
		user, delegate uuid.UUID
	}{
		{delegatorA, target},
		{delegatorB, target},
		{unrelatedDelegator, unrelatedTarget},
	} {
		_, err := rawPool.Exec(ctx, `
			INSERT INTO user_availability (user_id, tenant_id, status, delegate_user_id, ooo_from, ooo_until)
			VALUES ($1, $2, 'ooo', $3, $4, $5)`,
			row.user, tenantID, row.delegate, now, now.Add(24*time.Hour),
		)
		require.NoError(t, err)
	}

	rc := &requestctx.RequestContext{UserID: uuid.New(), TenantID: tenantID}
	ctxWithGUC := withGUC(ctx, rc)

	// T-65: Sweep returns exactly the two delegators that pointed at target.
	affected, err := availRepo.ClearInboundDelegates(ctxWithGUC, tenantID, target)
	require.NoError(t, err)
	affectedIDs := make([]uuid.UUID, len(affected))
	for i, a := range affected {
		affectedIDs[i] = a.UserID
	}
	assert.ElementsMatch(t, []uuid.UUID{delegatorA, delegatorB}, affectedIDs,
		"ClearInboundDelegates must return every user_id whose delegate_user_id was cleared")

	// Bug 2 regression: both delegators were seeded 'ooo' (with ooo_from/
	// ooo_until) — ClearInboundDelegates must return their ACTUAL status,
	// not a synthetic 'available', so downstream events aren't built from
	// fabricated data.
	for _, a := range affected {
		assert.Equal(t, domain.AvailabilityOOO, a.Status,
			"delegator %s's returned status must reflect its actual row, not a hardcoded 'available' (Bug 2)", a.UserID)
		require.NotNil(t, a.OOOFrom)
		require.NotNil(t, a.OOOUntil)
		assert.WithinDuration(t, now, *a.OOOFrom, time.Second)
		assert.WithinDuration(t, now.Add(24*time.Hour), *a.OOOUntil, time.Second)
		assert.Nil(t, a.DelegateUserID, "returned row must reflect the just-cleared delegate_user_id")
	}

	// T-66: unrelated delegator's pointer is untouched.
	var stillDelegating uuid.UUID
	err = rawPool.QueryRow(ctx, `SELECT delegate_user_id FROM user_availability WHERE user_id = $1`,
		unrelatedDelegator).Scan(&stillDelegating)
	require.NoError(t, err)
	assert.Equal(t, unrelatedTarget, stillDelegating,
		"delegators pointing at a different user must not be swept")

	// Verify the affected rows' delegate_user_id is now NULL.
	for _, uid := range []uuid.UUID{delegatorA, delegatorB} {
		var d *uuid.UUID
		err = rawPool.QueryRow(ctx, `SELECT delegate_user_id FROM user_availability WHERE user_id = $1`, uid).Scan(&d)
		require.NoError(t, err)
		assert.Nil(t, d, "delegator %s must have delegate_user_id=NULL after sweep", uid)
	}
}

// ── LLD-v10 T-67..69: ClaimRLSViolations (exactly-once export) ──────────────

func seedRLSViolations(t *testing.T, rawPool *dbseed.Pool, vTypes ...string) {
	t.Helper()
	for _, vType := range vTypes {
		_, err := rawPool.Exec(context.Background(), `
			INSERT INTO rls_violation_log (table_name, row_tenant_id, app_tenant_id, violation_type)
			VALUES ('users', $1, $2, $3)`,
			uuid.New(), uuid.New(), vType,
		)
		require.NoError(t, err)
	}
}

func TestMaintenanceSweeper_ClaimRLSViolations(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	sw := pgadapter.NewMaintenanceSweeper(pool)

	seedRLSViolations(t, rawPool, "missing_or_invalid_guc", "missing_or_invalid_guc", "cross_tenant_access")

	// T-67: the first claim returns every unexported row, by type.
	counts, err := sw.ClaimRLSViolations(ctx, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 2, counts["missing_or_invalid_guc"])
	assert.EqualValues(t, 1, counts["cross_tenant_access"])

	// T-68: claimed rows are never returned again — the bug was every
	// replica (and every tick inside the window) re-reporting the same rows.
	again, err := sw.ClaimRLSViolations(ctx, 0)
	require.NoError(t, err)
	assert.Empty(t, again, "already-exported rows must not be counted twice")

	var unexported int
	require.NoError(t, rawPool.QueryRow(ctx,
		`SELECT count(*) FROM rls_violation_log WHERE exported_at IS NULL`).Scan(&unexported))
	assert.Zero(t, unexported)

	// T-69: only rows logged after the last claim are counted.
	seedRLSViolations(t, rawPool, "cross_tenant_access")
	next, err := sw.ClaimRLSViolations(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"cross_tenant_access": 1}, next)
}

func TestMaintenanceSweeper_ClaimRLSViolations_DrainsInBatches(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	sw := pgadapter.NewMaintenanceSweeper(pool)

	types := make([]string, 7)
	for i := range types {
		types[i] = "missing_or_invalid_guc"
	}
	seedRLSViolations(t, rawPool, types...)

	counts, err := sw.ClaimRLSViolations(context.Background(), 3) // 3 + 3 + 1
	require.NoError(t, err)
	assert.EqualValues(t, 7, counts["missing_or_invalid_guc"])
}

// Replicas export concurrently; the per-replica counts must add up to the
// number of logged rows — not rows × replicas.
func TestMaintenanceSweeper_ClaimRLSViolations_ConcurrentReplicasCountOnce(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	const rows, replicas = 400, 4
	types := make([]string, rows)
	for i := range types {
		types[i] = "cross_tenant_access"
	}
	seedRLSViolations(t, rawPool, types...)

	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		total int64
	)
	for range replicas {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sw := pgadapter.NewMaintenanceSweeper(pool)
			counts, err := sw.ClaimRLSViolations(context.Background(), 25)
			assert.NoError(t, err)
			mu.Lock()
			total += counts["cross_tenant_access"]
			mu.Unlock()
		}()
	}
	wg.Wait()
	assert.EqualValues(t, rows, total, "sum over replicas must equal the rows logged")
}

// ── LLD-v10 T-72: ListSignatureErasurePending default limit branch ──────────

func TestUserRepository_ListSignatureErasurePending_ZeroLimitUsesDefault(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewUserRepository(pool)

	// Seed 101 pending rows in one tenant: one more than the default limit,
	// so the default (100) is observable.
	tenantID := uuid.New()
	now := time.Now().UTC()
	var firstUser uuid.UUID
	for i := 0; i < 101; i++ {
		userID := uuid.New()
		if i == 0 {
			firstUser = userID
		}
		_, err := rawPool.Exec(ctx, `
			INSERT INTO users (id, tenant_id, email, status, signature_key,
			                    signature_erasure_pending, record_version, created_at, updated_at)
			VALUES ($1, $2, $3, 'active', $4, true, 1, $5, $5)`,
			userID, tenantID, fmt.Sprintf("z-%s@example.com", userID), tenantID.String()+"/"+userID.String()+"/signature", now,
		)
		require.NoError(t, err)
	}

	rc := &requestctx.RequestContext{UserID: firstUser, TenantID: tenantID}
	ctxWithGUC := withGUC(ctx, rc)

	// limit=0 → the repository applies its default of 100.
	pending, err := repo.ListSignatureErasurePending(ctxWithGUC, 0)
	require.NoError(t, err)
	require.Len(t, pending, 100, "limit 0 must return exactly the default 100 of 101 pending rows")
	seen := make(map[uuid.UUID]bool, len(pending))
	for _, p := range pending {
		assert.Equal(t, tenantID, p.TenantID)
		assert.NotEmpty(t, p.SignatureKey)
		assert.False(t, seen[p.UserID], "no duplicate rows")
		seen[p.UserID] = true
	}

	// Control: an explicit limit above 101 returns every pending row.
	all, err := repo.ListSignatureErasurePending(ctxWithGUC, 500)
	require.NoError(t, err)
	assert.Len(t, all, 101)
}

// ── LLD-v10 T-73: ResetExpiredOOOAtomic without sysPool errors ──────────────

func TestAvailabilityRepository_ResetExpiredOOOAtomic_NoSysPool_ReturnsError(t *testing.T) {
	pool, _ := setupTestDB(t)
	ctx := context.Background()

	// Build the repo via the non-sysPool constructor so the guard fires.
	availRepo := pgadapter.NewAvailabilityRepository(pool)
	count, err := availRepo.ResetExpiredOOOAtomic(ctx, func(context.Context, *domain.Availability) error {
		return nil
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sysPool required")
	assert.Equal(t, 0, count)
}

// ── LLD-v10 T-74: ResetExpiredOOOAtomic — enqueueFn error rolls back the row ─

func TestAvailabilityRepository_ResetExpiredOOOAtomic_EnqueueError_KeepsRowOOO(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, context.Background(), rawPool))

	tenantID, userID := uuid.New(), uuid.New()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, fmt.Sprintf("e-%s@example.com", userID), now,
	)
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
		VALUES ($1, $2, 'ooo', $3, $4)`,
		userID, tenantID, now.Add(-2*time.Hour), now.Add(-1*time.Minute),
	)
	require.NoError(t, err)

	// enqueueFn returns an error → the per-row tx rolls back → the row must
	// remain OOO for the next sweep tick.
	enqErr := fmt.Errorf("outbox insert failed")
	count, sweepErr := availRepo.ResetExpiredOOOAtomic(ctx, func(context.Context, *domain.Availability) error {
		return enqErr
	})
	require.Error(t, sweepErr)
	assert.ErrorIs(t, sweepErr, enqErr)
	assert.Equal(t, 0, count, "no rows should be counted as reset when enqueue fails")

	var status string
	err = rawPool.QueryRow(ctx, `SELECT status FROM user_availability WHERE user_id = $1`, userID).Scan(&status)
	require.NoError(t, err)
	assert.Equal(t, "ooo", status, "rolled-back row must remain OOO")
}

// ── LLD-v10 T-88: ResetExpiredOOOAtomic — concurrent update → pgx.ErrNoRows ──
//
// Deterministically triggers the "row is no longer expired between candidate
// SELECT and per-row UPDATE" branch. The enqueueFn callback runs INSIDE the
// per-row transaction for row A — before that tx commits, we use the raw
// superuser pool to flip row B's ooo_until to a future timestamp. When the
// sweep loop then processes B, its UPDATE ... WHERE ooo_until < now() matches
// 0 rows and pgx returns ErrNoRows, hitting the errors.Is(err, pgx.ErrNoRows)
// branch. Result: count = 1 (row A only), no error surfaced.

func TestAvailabilityRepository_ResetExpiredOOOAtomic_ConcurrentUpdate_SilentSkip(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, context.Background(), rawPool))

	tenantID := uuid.New()
	userA, userB := uuid.New(), uuid.New()
	now := time.Now().UTC()

	// Seed two users + two expired OOO rows.
	for _, u := range []uuid.UUID{userA, userB} {
		_, err := rawPool.Exec(ctx, `
			INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
			VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
			u, tenantID, fmt.Sprintf("u-%s@example.com", u), now,
		)
		require.NoError(t, err)
		_, err = rawPool.Exec(ctx, `
			INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
			VALUES ($1, $2, 'ooo', $3, $4)`,
			u, tenantID, now.Add(-2*time.Hour), now.Add(-1*time.Minute),
		)
		require.NoError(t, err)
	}

	// enqueueFn: when row A is being processed, flip row B's ooo_until into
	// the future via the raw pool. This runs inside A's per-row tx BUT
	// affects B's row through a separate connection (rawPool), so the flip
	// commits immediately.
	var enqueued []uuid.UUID
	flipped := false
	enqueueFn := func(cbCtx context.Context, a *domain.Availability) error {
		enqueued = append(enqueued, a.UserID)
		if !flipped {
			_, err := rawPool.Exec(cbCtx, `
				UPDATE user_availability SET ooo_until = $1
				WHERE tenant_id = $2 AND user_id != $3`,
				now.Add(1*time.Hour), tenantID, a.UserID,
			)
			require.NoError(t, err)
			flipped = true
		}
		return nil
	}

	count, err := availRepo.ResetExpiredOOOAtomic(ctx, enqueueFn)
	require.NoError(t, err, "concurrent-update path must be silent (no error surfaced)")
	assert.Equal(t, 1, count,
		"only the first row is reset; second returns pgx.ErrNoRows and is skipped")
	assert.Len(t, enqueued, 1, "enqueueFn fires once — for the row that actually updated")
}

// ── LLD-v10 T-80: postgres methods surface query errors on cancelled ctx ────
//
// A cancelled context makes every pgx query return an error, which lets us
// exercise the `if err != nil { return err }` branches in every repository
// method without introducing a mock DB driver.

func TestPostgres_CancelledCtx_QueryErrors(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	userRepo := pgadapter.NewUserRepository(pool)
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, context.Background(), rawPool))
	sw := pgadapter.NewMaintenanceSweeper(pool)

	// Cancelled parent → every query aborts before hitting the wire.
	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	rc := &requestctx.RequestContext{UserID: uuid.New(), TenantID: uuid.New()}
	ctxWithGUC := withGUC(cancelledCtx, rc)

	t.Run("ListSignatureErasurePending", func(t *testing.T) {
		_, err := userRepo.ListSignatureErasurePending(ctxWithGUC, 10)
		require.Error(t, err)
	})
	t.Run("CountSignatureErasurePending", func(t *testing.T) {
		_, err := userRepo.CountSignatureErasurePending(ctxWithGUC)
		require.Error(t, err)
	})
	t.Run("ClearInboundDelegates", func(t *testing.T) {
		_, err := availRepo.ClearInboundDelegates(ctxWithGUC, rc.TenantID, uuid.New())
		require.Error(t, err)
	})
	t.Run("ClaimRLSViolations", func(t *testing.T) {
		_, err := sw.ClaimRLSViolations(cancelledCtx, 0)
		require.Error(t, err)
	})
	t.Run("ResetExpiredOOOAtomic", func(t *testing.T) {
		_, err := availRepo.ResetExpiredOOOAtomic(cancelledCtx, func(context.Context, *domain.Availability) error {
			return nil
		})
		require.Error(t, err)
	})
	t.Run("TouchLastIdpSync", func(t *testing.T) {
		err := userRepo.TouchLastIdpSync(ctxWithGUC, rc.TenantID, uuid.New(), time.Now())
		require.Error(t, err)
	})
	t.Run("ClearSignatureErasurePending", func(t *testing.T) {
		err := userRepo.ClearSignatureErasurePending(ctxWithGUC, rc.TenantID, uuid.New(), "")
		require.Error(t, err)
	})
}

// ── LLD-v10 T-70..71: ResetExpiredOOOAtomic (transactional outbox contract) ──

func TestAvailabilityRepository_ResetExpiredOOOAtomic(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	// ResetExpiredOOOAtomic needs the sysPool constructor variant so it can
	// run cross-tenant reads. Use the superuser pgxpool as the sysPool.
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, context.Background(), rawPool))

	tenantID := uuid.New()
	expiredUser := uuid.New()
	activeUser := uuid.New()
	now := time.Now().UTC()

	// Seed both users' availability rows: one already-expired, one still current.
	for _, u := range []uuid.UUID{expiredUser, activeUser} {
		_, err := rawPool.Exec(ctx, `
			INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
			VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
			u, tenantID, fmt.Sprintf("u-%s@example.com", u), now,
		)
		require.NoError(t, err)
	}
	// expiredUser: ooo_until = 1 minute ago → sweep-eligible.
	_, err := rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
		VALUES ($1, $2, 'ooo', $3, $4)`,
		expiredUser, tenantID, now.Add(-2*time.Hour), now.Add(-1*time.Minute),
	)
	require.NoError(t, err)
	// activeUser: ooo_until = 1 hour in the future → skip.
	_, err = rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
		VALUES ($1, $2, 'ooo', $3, $4)`,
		activeUser, tenantID, now, now.Add(1*time.Hour),
	)
	require.NoError(t, err)

	// T-70: sweep resets exactly the expired row and calls enqueueFn for it.
	var enqueued []uuid.UUID
	count, err := availRepo.ResetExpiredOOOAtomic(ctx,
		func(_ context.Context, a *domain.Availability) error {
			enqueued = append(enqueued, a.UserID)
			return nil
		})
	require.NoError(t, err)
	assert.Equal(t, 1, count, "one row was expired → one reset")
	assert.Equal(t, []uuid.UUID{expiredUser}, enqueued,
		"enqueueFn must be invoked exactly for the reset row")

	// T-71: expired row is now `available` with ooo fields nulled; active row untouched.
	var expiredStatus string
	var expiredOOOUntil *time.Time
	err = rawPool.QueryRow(ctx, `SELECT status, ooo_until FROM user_availability WHERE user_id = $1`,
		expiredUser).Scan(&expiredStatus, &expiredOOOUntil)
	require.NoError(t, err)
	assert.Equal(t, "available", expiredStatus)
	assert.Nil(t, expiredOOOUntil)

	var activeStatus string
	err = rawPool.QueryRow(ctx, `SELECT status FROM user_availability WHERE user_id = $1`,
		activeUser).Scan(&activeStatus)
	require.NoError(t, err)
	assert.Equal(t, "ooo", activeStatus, "non-expired row must remain OOO")
}

// Update compare-and-swaps on the snapshot's record_version even when the
// caller pins none: a write from a stale snapshot must fail with
// version_conflict instead of silently reverting a newer commit (e.g. an IdP
// disable flipped back to active by a concurrent profile edit).
func TestUserRepository_Update_StaleSnapshot_VersionConflict(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewUserRepository(pool)

	tenantID, userID := uuid.New(), uuid.New()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, fmt.Sprintf("cas-%s@example.com", userID), now)
	require.NoError(t, err)
	ctxWithGUC := withGUC(ctx, &requestctx.RequestContext{UserID: userID, TenantID: tenantID})

	stale, err := repo.FindByID(ctxWithGUC, tenantID, userID)
	require.NoError(t, err)
	fresh, err := repo.FindByID(ctxWithGUC, tenantID, userID)
	require.NoError(t, err)

	fresh.Status = domain.UserStatusDisabled
	require.NoError(t, repo.Update(ctxWithGUC, fresh, nil))

	stale.DisplayName = "edited from a stale snapshot"
	err = repo.Update(ctxWithGUC, stale, nil)
	require.ErrorIs(t, err, domain.ErrVersionConflict)

	got, err := repo.FindByID(ctxWithGUC, tenantID, userID)
	require.NoError(t, err)
	assert.Equal(t, domain.UserStatusDisabled, got.Status, "the concurrent disable must survive")
}

// ClearSignatureErasurePending only clears a row still pending on the key the
// reconciler erased; a row whose key changed after the list keeps it.
func TestUserRepository_ClearSignatureErasurePending_KeyMismatch_NoOp(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewUserRepository(pool)

	tenantID, userID := uuid.New(), uuid.New()
	key := fmt.Sprintf("%s/%s/signature", tenantID, userID)
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at,
		                   signature_key, signature_image_hash, signature_erasure_pending)
		VALUES ($1, $2, $3, 'active', 1, $4, $4, $5, 'aa', true)`,
		userID, tenantID, fmt.Sprintf("clr-%s@example.com", userID), now, key)
	require.NoError(t, err)
	ctxWithGUC := withGUC(ctx, &requestctx.RequestContext{UserID: userID, TenantID: tenantID})

	require.NoError(t, repo.ClearSignatureErasurePending(ctxWithGUC, tenantID, userID, "some/other/key"))
	got, err := repo.FindByID(ctxWithGUC, tenantID, userID)
	require.NoError(t, err)
	assert.True(t, got.SignatureErasurePending, "a different key must not clear the pending row")
	assert.Equal(t, key, got.SignatureKey)

	require.NoError(t, repo.ClearSignatureErasurePending(ctxWithGUC, tenantID, userID, key))
	got, err = repo.FindByID(ctxWithGUC, tenantID, userID)
	require.NoError(t, err)
	assert.False(t, got.SignatureErasurePending)
	assert.Empty(t, got.SignatureKey)
}

// SoftDelete on an already-deleted row affects nothing and reports not-found,
// so a concurrent second delete emits no second UserDeleted.
func TestUserRepository_SoftDelete_AlreadyDeleted_NotFound(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewUserRepository(pool)

	tenantID, userID := uuid.New(), uuid.New()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, fmt.Sprintf("sd-%s@example.com", userID), now)
	require.NoError(t, err)
	ctxWithGUC := withGUC(ctx, &requestctx.RequestContext{UserID: userID, TenantID: tenantID})

	require.NoError(t, repo.SoftDelete(ctxWithGUC, tenantID, userID))
	require.ErrorIs(t, repo.SoftDelete(ctxWithGUC, tenantID, userID), domain.ErrUserNotFound)
}

// PoolRolePosture is the startup guard's input (cmd/server checkPoolRoles):
// the app pool (user_profile_app) must not bypass RLS, and the role behind
// the system pool here (the bootstrap superuser) is reported as bypassing it.
func TestPoolRolePosture(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()

	app, err := pgadapter.PoolRolePosture(ctx, pool)
	require.NoError(t, err)
	assert.Equal(t, "user_profile_app", app.Role)
	assert.False(t, app.BypassesRLS(), "the application role must be subject to row-level security")

	sys, err := pgadapter.PoolRolePosture(ctx, sysPoolFrom(t, ctx, rawPool))
	require.NoError(t, err)
	assert.True(t, sys.BypassesRLS())
}
