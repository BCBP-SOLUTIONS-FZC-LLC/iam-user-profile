package fixtures

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/dbseed"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

const AppRolePassword = "apppassword123"

// NewTestDB starts a throwaway Postgres 17 container and returns:
//   - pool      : pgcommon.Pool authenticated as user_profile_app (RLS enforced)
//   - rawPool   : dbseed.Pool (pgcommon-backed superuser) for seeding / asserts
//   - cleanup   : terminates the container
//
// The test is skipped automatically when testing.Short() is true.
func NewTestDB(ctx context.Context, t *testing.T) (pool *pgcommon.Pool, rawPool *dbseed.Pool, cleanup func()) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping integration test: -short flag is set (Docker not required)")
	}

	pgContainer, err := tcpostgres.Run(ctx,
		"postgres:17-alpine",
		tcpostgres.WithDatabase("user_profile"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("testpassword"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(120*time.Second),
		),
	)
	if err != nil {
		t.Fatalf("NewTestDB: start container: %v", err)
	}

	superDSN, err := pgContainer.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		_ = pgContainer.Terminate(ctx)
		t.Fatalf("NewTestDB: connection string: %v", err)
	}

	rawPool, err = dbseed.New(ctx, superDSN)
	if err != nil {
		_ = pgContainer.Terminate(ctx)
		t.Fatalf("NewTestDB: raw pool: %v", err)
	}

	// Outbox schema must be applied before domain migrations when the domain
	// migration customises outbox_events — mirrors cmd/server/main.go.
	if err := outbox.ApplySchema(ctx, &pgmigrate.Runner{DSN: superDSN}); err != nil {
		rawPool.Close()
		_ = pgContainer.Terminate(ctx)
		t.Fatalf("NewTestDB: outbox schema: %v", err)
	}
	if err := pgadapter.RunMigrations(ctx, superDSN); err != nil {
		rawPool.Close()
		_ = pgContainer.Terminate(ctx)
		t.Fatalf("NewTestDB: domain migrations: %v", err)
	}

	// Create app role (no BYPASSRLS → RLS enforced)
	for _, stmt := range []string{
		fmt.Sprintf(`CREATE ROLE user_profile_app LOGIN PASSWORD '%s'`, AppRolePassword),
		`GRANT CONNECT ON DATABASE user_profile TO user_profile_app`,
		`GRANT USAGE ON SCHEMA public TO user_profile_app`,
		`GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO user_profile_app`,
		`GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO user_profile_app`,
		`GRANT EXECUTE ON FUNCTION app_tenant_id() TO user_profile_app`,
	} {
		if _, err := rawPool.Exec(ctx, stmt); err != nil {
			rawPool.Close()
			_ = pgContainer.Terminate(ctx)
			t.Fatalf("NewTestDB: role setup: %v", err)
		}
	}

	appDSN := strings.Replace(superDSN, "postgres:testpassword@", "user_profile_app:"+AppRolePassword+"@", 1)
	pool, err = pgcommon.NewPool(ctx, pgcommon.Config{
		DSN:           appDSN,
		PGBouncerMode: false,
		GUCProvider:   pgcommon.GUCSetFromContext,
	})
	if err != nil {
		rawPool.Close()
		_ = pgContainer.Terminate(ctx)
		t.Fatalf("NewTestDB: app pool: %v", err)
	}

	cleanup = func() {
		pool.Close()
		rawPool.Close()
		_ = pgContainer.Terminate(ctx)
	}
	return pool, rawPool, cleanup
}
