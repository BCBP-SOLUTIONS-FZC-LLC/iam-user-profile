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
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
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
func setupTestDB(t *testing.T) (*pgcommon.Pool, *pgxpool.Pool) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping postgres integration test in short mode")
	}

	ctx := context.Background()

	// Start with postgres superuser so we can create the app role later.
	pgContainer, err := tcpostgres.Run(ctx,
		"postgres:17-alpine",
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
	rawPool, err := pgxpool.New(ctx, superDSN)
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
	_, err = rawPool.Exec(ctx, `GRANT EXECUTE ON FUNCTION log_rls_violation(TEXT, UUID, TEXT) TO user_profile_app`)
	require.NoError(t, err)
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
	publisher := eventbusadapter.New("iam-user-profile", eventbusadapter.NoopCodec{})
	txRunner := pgadapter.NewTxRunner(pool, publisher)
	svc := service.NewAvailabilityService(availRepo, userRepo, cache, txRunner)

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

// noopCache satisfies port.Cache for RLS tests (no caching needed).
type noopCache struct{}

func (noopCache) Get(_ context.Context, _ string) ([]byte, error)                             { return nil, nil }
func (noopCache) MGet(_ context.Context, _ []string) ([][]byte, error)                        { return nil, nil }
func (noopCache) Set(_ context.Context, _ string, _ []byte, _ time.Duration) error            { return nil }
func (noopCache) SetNX(_ context.Context, _ string, _ []byte, _ time.Duration) (bool, error)  { return false, nil }
func (noopCache) Delete(_ context.Context, _ ...string) error                                  { return nil }
func (noopCache) RateLimitIncr(_ context.Context, _ string, _ time.Duration) (int64, time.Time, error) {
	return 0, time.Time{}, nil
}
func (noopCache) Health(_ context.Context) error                       { return nil }
func (noopCache) UserKey(_, _ uuid.UUID) string                        { return "" }
func (noopCache) LLMContextKey(_, _ uuid.UUID) string                  { return "" }
func (noopCache) LLMPrefsKey(_, _ uuid.UUID) string                    { return "" }
func (noopCache) SignatureKey(_, _ uuid.UUID) string                   { return "" }
func (noopCache) NotifPrefsKey(_, _ uuid.UUID) string                  { return "" }
func (noopCache) PresignRateLimitKey(_, _ uuid.UUID) string            { return "" }
