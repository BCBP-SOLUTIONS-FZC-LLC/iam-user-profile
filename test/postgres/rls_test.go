package postgres_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	eventbusadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/dbseed"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

const appRolePassword = "apppassword123"

// withGUC builds a context carrying both a typed RequestContext (for handlers)
// and a pgcommon GUCSet (for the pool's GUCProvider) — mirrors GUCBridgeMiddleware.
func withGUC(ctx context.Context, rc *requestctx.RequestContext) context.Context {
	ctx = requestctx.WithContext(ctx, rc)
	// Obtain a zero GUCSet via type inference (avoids importing the internal package).
	g, _ := pgcommon.GUCSetFromContext(ctx)
	g.UserID = rc.UserID.String()
	g.TenantID = rc.TenantID.String()
	g.TenantRoles = rc.Roles
	return pgcommon.WithGUCSet(ctx, g)
}

// setupTestDB returns two pools:
//   - rawPool  : connects as postgres (superuser) — used for seed inserts; bypasses RLS naturally.
//   - pool     : connects as user_profile_app (no BYPASSRLS) — RLS enforced; used by repositories.
func setupTestDB(t *testing.T) (*pgcommon.Pool, *dbseed.Pool) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping postgres integration test in short mode")
	}

	ctx := context.Background()

	// Start with postgres superuser so we can create the app role later.
	pgContainer, err := tcpostgres.Run(ctx,
		"postgres:19-alpine",
		tcpostgres.WithDatabase("user_profile"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("testpassword"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(30*time.Second),
		),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pgContainer.Terminate(ctx) })

	superDSN, err := pgContainer.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)

	// rawPool = postgres superuser (bypasses RLS by default — used only for seeding).
	rawPool, err := dbseed.New(ctx, superDSN)
	require.NoError(t, err)
	t.Cleanup(rawPool.Close)

	// Run domain migrations as superuser (needed to CREATE EXTENSION, ENABLE ROW LEVEL SECURITY, etc.).
	require.NoError(t, pgadapter.RunMigrations(ctx, superDSN))

	// Create the application role (no BYPASSRLS, no superuser → RLS enforced).
	_, err = rawPool.Exec(ctx, fmt.Sprintf(
		`CREATE ROLE user_profile_app LOGIN PASSWORD '%s'`, appRolePassword))
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `GRANT CONNECT ON DATABASE user_profile TO user_profile_app`)
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `GRANT USAGE ON SCHEMA public TO user_profile_app`)
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `
		GRANT SELECT, INSERT, UPDATE, DELETE
		ON ALL TABLES IN SCHEMA public TO user_profile_app`)
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `
		GRANT USAGE, SELECT
		ON ALL SEQUENCES IN SCHEMA public TO user_profile_app`)
	require.NoError(t, err)
	// Allow app role to call security-definer functions referenced by RLS policies.
	_, err = rawPool.Exec(ctx, `GRANT EXECUTE ON FUNCTION app_tenant_id() TO user_profile_app`)
	require.NoError(t, err)
	// No EXECUTE on log_rls_violation: the schema migration revokes it — only
	// rls_check_tenant (SECURITY DEFINER, runs as owner) calls it.
	_, err = rawPool.Exec(ctx, `GRANT EXECUTE ON FUNCTION rls_check_tenant(UUID, TEXT) TO user_profile_app`)
	require.NoError(t, err)

	// Build the app-role DSN from the superuser DSN.
	appDSN := strings.Replace(superDSN, "postgres:testpassword@", "user_profile_app:"+appRolePassword+"@", 1)

	// pgcommon pool as user_profile_app — RLS is fully enforced here.
	pool, err := pgcommon.NewPool(ctx, pgcommon.Config{
		DSN:           appDSN,
		PGBouncerMode: false,
		GUCProvider:   pgcommon.GUCSetFromContext,
	})
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	return pool, rawPool
}

// TestRLSPolicyEnforcement is the canonical fail-closed test.
func TestRLSPolicyEnforcement(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	userRepo := pgadapter.NewUserRepository(pool)

	tenantA := uuid.New()
	tenantB := uuid.New()
	userInA := uuid.New()

	// Seed as superuser — no GUC needed; superuser bypasses RLS.
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userInA, tenantA, fmt.Sprintf("user-%s@example.com", userInA), now,
	)
	require.NoError(t, err)

	t.Run("same tenant can read user", func(t *testing.T) {
		rc := &requestctx.RequestContext{UserID: userInA, TenantID: tenantA}
		ctxA := withGUC(ctx, rc)
		u, err := userRepo.FindByID(ctxA, tenantA, userInA)
		require.NoError(t, err)
		assert.Equal(t, userInA, u.ID)
	})

	t.Run("different tenant returns not found (RLS fail-closed)", func(t *testing.T) {
		// GUC is set to tenant B → RLS filters out tenant A's row → 0 rows → ErrUserNotFound.
		rc := &requestctx.RequestContext{UserID: uuid.New(), TenantID: tenantB}
		ctxB := withGUC(ctx, rc)
		_, err := userRepo.FindByID(ctxB, tenantB, userInA)
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrUserNotFound)
	})

	t.Run("missing GUC returns not found (fail-closed)", func(t *testing.T) {
		// No RequestContext → GUC not injected → app_tenant_id() returns NULL
		// → tenant_id = NULL is always FALSE → 0 rows → ErrUserNotFound.
		_, err := userRepo.FindByID(ctx, tenantA, userInA)
		require.Error(t, err)
		assert.ErrorIs(t, err, domain.ErrUserNotFound)
	})
}

// TestRLSOnAvailability verifies child tables also enforce tenant isolation.
func TestRLSOnAvailability(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	availRepo := pgadapter.NewAvailabilityRepository(pool)

	tenantA := uuid.New()
	tenantB := uuid.New()
	userID := uuid.New()
	now := time.Now().UTC()

	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantA, "avail-test@example.com", now,
	)
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status)
		VALUES ($1, $2, 'available')`,
		userID, tenantA,
	)
	require.NoError(t, err)

	t.Run("tenant B cannot read tenant A availability", func(t *testing.T) {
		// GUC set to tenant B → RLS filters tenant A's row → FindByUserID returns default.
		rc := &requestctx.RequestContext{UserID: uuid.New(), TenantID: tenantB}
		ctxB := withGUC(ctx, rc)
		avail, err := availRepo.FindByUserID(ctxB, tenantB, userID)
		require.NoError(t, err)
		assert.Equal(t, domain.AvailabilityAvailable, avail.Status)
		assert.Equal(t, userID, avail.UserID)
	})
}

// TestRLSOnAvailability_CrossTenantPUT is the AV-26 regression test.
// Verifies that a cross-tenant PUT /users/{id}/availability returns 404
// via the RLS path: SetAvailability calls users.FindByID(tenantB, userA_ID);
// PostgreSQL RLS filters the row → ErrUserNotFound → 404.
//
// Run with: go test ./test/postgres/... -tags=postgres -v
func TestRLSOnAvailability_CrossTenantPUT(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()

	userRepo := pgadapter.NewUserRepository(pool)
	availRepo := pgadapter.NewAvailabilityRepository(pool)
	cache := &noopCache{}
	publisher := eventbusadapter.New("iam-user-profile", events.NoopCodec{})
	txRunner := pgadapter.NewTxRunner(pool, publisher)
	svc := service.NewAvailabilityService(availRepo, userRepo, cache, nil, txRunner)

	tenantA := uuid.New()
	tenantB := uuid.New()
	userID := uuid.New()
	now := time.Now().UTC()

	// Seed the user in tenantA as superuser (bypasses RLS).
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantA, fmt.Sprintf("av26-%s@example.com", userID), now,
	)
	require.NoError(t, err)

	// Caller is from tenantB — GUC set to tenantB.
	// SetAvailability calls users.FindByID(ctx, tenantB, userID).
	// RLS: tenant_id = tenantA ≠ app.tenant_id = tenantB → 0 rows → ErrUserNotFound.
	rcB := &requestctx.RequestContext{UserID: uuid.New(), TenantID: tenantB}
	ctxB := withGUC(ctx, rcB)

	_, err = svc.SetAvailability(ctxB, tenantB, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityBusy,
	})
	require.Error(t, err, "AV-26: cross-tenant PUT availability must return an error")
	assert.True(t, strings.Contains(err.Error(), "not found"),
		"AV-26: error must be ErrUserNotFound (RLS filtered the user row), got: %v", err)
}

// TestRLSForceEnabledOnTenantTables is the durable schema-level guard behind
// RLS-1. The behavioral tests above (TestRLSPolicyEnforcement etc.) all run
// as the app role, so they only prove ENABLE ROW LEVEL SECURITY is working —
// ENABLE alone already blocks a non-owner role. FORCE additionally closes the
// table-owner/superuser bypass, and nothing behavioral would notice if a
// future migration silently dropped it (e.g. a table rewrite, or someone
// running `ALTER TABLE ... NO FORCE ROW LEVEL SECURITY` by mistake). This
// test asserts the actual pg_class catalog flags directly, so a regression
// fails CI regardless of which role a behavioral test happens to run as.
//
// processed_events is intentionally excluded: it has no tenant_id column
// (global idempotency/dedup table, migration 000001), so it is not
// tenant-scoped and correctly has no RLS applied.
func TestRLSForceEnabledOnTenantTables(t *testing.T) {
	_, rawPool := setupTestDB(t)
	ctx := context.Background()

	tenantScopedTables := []string{
		"users",
		"user_availability",
		"user_llm_preferences",
		"user_notification_preferences",
		"user_emails",
	}

	rows, err := rawPool.Query(ctx, `
		SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind = 'r'`)
	require.NoError(t, err)
	defer rows.Close()

	type flags struct{ rowsecurity, forceRowsecurity bool }
	byTable := make(map[string]flags)
	for rows.Next() {
		var relname string
		var f flags
		require.NoError(t, rows.Scan(&relname, &f.rowsecurity, &f.forceRowsecurity))
		byTable[relname] = f
	}
	require.NoError(t, rows.Err())

	for _, table := range tenantScopedTables {
		t.Run(table, func(t *testing.T) {
			f, ok := byTable[table]
			require.True(t, ok, "table %q not found in pg_class — did migrations run?", table)
			assert.True(t, f.rowsecurity, "table %q: rowsecurity must be true (RLS-1)", table)
			assert.True(t, f.forceRowsecurity,
				"table %q: forcerowsecurity must be true (RLS-1) — table owner/superuser bypass must stay closed", table)
		})
	}

	// rls_violation_log deliberately has RLS disabled — enabling it would make
	// log_rls_violation() (which fires from inside an RLS-check context)
	// recurse into itself via its own INSERT. This asserts that stays true.
	t.Run("rls_violation_log stays RLS-disabled (recursion guard)", func(t *testing.T) {
		f, ok := byTable["rls_violation_log"]
		require.True(t, ok, "rls_violation_log not found in pg_class")
		assert.False(t, f.rowsecurity, "rls_violation_log: rowsecurity must stay false")
		assert.False(t, f.forceRowsecurity, "rls_violation_log: forcerowsecurity must stay false")
	})
}

// TestAppRoleLacksBypassRLS is the enforcement gate behind MIG-3 / RLS-4.
// user_profile_app is the role that serves live multi-tenant HTTP traffic —
// if it ever acquired BYPASSRLS (or SUPERUSER), every policy asserted by
// TestRLSForceEnabledOnTenantTables above would become irrelevant to it,
// silently reopening cross-tenant access regardless of what the tables'
// catalog flags say. The risk isn't hypothetical: two other roles in this
// schema (admin_readonly here, and user_profile_migrator in
// scripts/init-db.sql, not created by these migrations) legitimately DO
// carry BYPASSRLS for their own distinct purposes, so a copy-paste mistake
// or an over-broad grant statement is a realistic way for the app role to
// pick it up.
//
// admin_readonly is checked too, as a positive control: it MUST have
// BYPASSRLS (LLD §4.3 compliance/audit reader). If that ever assert-false
// instead, it means the query below is broken in a way that would make the
// user_profile_app assertion pass trivially.
func TestAppRoleLacksBypassRLS(t *testing.T) {
	_, rawPool := setupTestDB(t)
	ctx := context.Background()

	rows, err := rawPool.Query(ctx, `
		SELECT rolname, rolbypassrls, rolsuper
		FROM pg_roles
		WHERE rolname IN ('user_profile_app', 'admin_readonly')`)
	require.NoError(t, err)
	defer rows.Close()

	type flags struct{ bypassrls, super bool }
	byRole := make(map[string]flags)
	for rows.Next() {
		var rolname string
		var f flags
		require.NoError(t, rows.Scan(&rolname, &f.bypassrls, &f.super))
		byRole[rolname] = f
	}
	require.NoError(t, rows.Err())

	t.Run("user_profile_app has no BYPASSRLS or SUPERUSER", func(t *testing.T) {
		f, ok := byRole["user_profile_app"]
		require.True(t, ok, "user_profile_app role not found")
		assert.False(t, f.bypassrls,
			"user_profile_app must NOT have BYPASSRLS (MIG-3/RLS-4) — a migration or grant conferred it, "+
				"which would let the live application bypass tenant isolation entirely")
		assert.False(t, f.super, "user_profile_app must NOT be SUPERUSER")
	})

	t.Run("admin_readonly retains BYPASSRLS (positive control)", func(t *testing.T) {
		f, ok := byRole["admin_readonly"]
		require.True(t, ok, "admin_readonly role not found — did migration 000005 run?")
		assert.True(t, f.bypassrls,
			"admin_readonly should have BYPASSRLS (LLD §4.3 compliance reader) — "+
				"if this is ever false, the check above may be passing for the wrong reason")
	})
}

// noopCache satisfies port.Cache for RLS tests (no caching needed).
type noopCache struct{}

func (noopCache) Get(_ context.Context, _ string) ([]byte, error)                  { return nil, nil }
func (noopCache) MGet(_ context.Context, _ []string) ([][]byte, error)             { return nil, nil }
func (noopCache) Set(_ context.Context, _ string, _ []byte, _ time.Duration) error { return nil }
func (noopCache) SetNX(_ context.Context, _ string, _ []byte, _ time.Duration) (bool, error) {
	return false, nil
}
func (noopCache) Fill(_ context.Context, _ string, _ []byte, _ time.Duration) error { return nil }
func (noopCache) Refresh(_ context.Context, _ string, _ []byte, _ time.Duration) error {
	return nil
}
func (noopCache) Invalidate(_ context.Context, _ ...string) error { return nil }
func (noopCache) Delete(_ context.Context, _ ...string) error     { return nil }
func (noopCache) RateLimitIncr(_ context.Context, _ string, _ time.Duration) (int64, time.Time, error) {
	return 0, time.Time{}, nil
}
func (noopCache) Health(_ context.Context) error            { return nil }
func (noopCache) UserKey(_, _ uuid.UUID) string             { return "" }
func (noopCache) LLMContextKey(_, _ uuid.UUID) string       { return "" }
func (noopCache) LLMPrefsKey(_, _ uuid.UUID) string         { return "" }
func (noopCache) SignatureKey(_, _ uuid.UUID) string        { return "" }
func (noopCache) NotifPrefsKey(_, _ uuid.UUID) string       { return "" }
func (noopCache) PresignRateLimitKey(_, _ uuid.UUID) string { return "" }
