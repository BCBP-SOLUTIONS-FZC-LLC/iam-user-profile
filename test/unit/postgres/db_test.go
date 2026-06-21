package postgres_test

import (
	"testing"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── DSNFromEnv ────────────────────────────────────────────────────────────────

func TestDSNFromEnv_DATABASE_URL(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://user:pass@host:5432/db?sslmode=disable")
	dsn := pgadapter.DSNFromEnv()
	assert.Equal(t, "postgres://user:pass@host:5432/db?sslmode=disable", dsn)
}

func TestDSNFromEnv_PGVars(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("PG_HOST", "myhost")
	t.Setenv("PG_PORT", "5433")
	t.Setenv("PG_USER", "appuser")
	t.Setenv("PG_PASSWORD", "secret")
	t.Setenv("PG_DBNAME", "mydb")
	t.Setenv("PG_SSLMODE", "disable")

	dsn := pgadapter.DSNFromEnv()
	// DSNFromEnv returns a URL: postgres://user:pass@host:port/dbname?sslmode=...
	assert.Equal(t, "postgres://appuser:secret@myhost:5433/mydb?sslmode=disable", dsn)
}

func TestDSNFromEnv_Defaults(t *testing.T) {
	// Clear all relevant env vars so defaults are used.
	for _, k := range []string{"DATABASE_URL", "PG_HOST", "PG_PORT", "PG_USER", "PG_PASSWORD", "PG_DBNAME", "PG_SSLMODE"} {
		t.Setenv(k, "")
	}

	dsn := pgadapter.DSNFromEnv()
	require.NotEmpty(t, dsn)
	assert.Contains(t, dsn, "localhost", "default host must be localhost")
	assert.Contains(t, dsn, ":5432/", "default port must be 5432")
	assert.Contains(t, dsn, "sslmode=require", "default sslmode must be require")
}

func TestMigrationDSNFromEnv_ExplicitURL(t *testing.T) {
	t.Setenv("MIGRATION_DATABASE_URL", "postgres://migrator:pass@dbhost:5432/mydb?sslmode=disable")
	dsn := pgadapter.MigrationDSNFromEnv()
	assert.Equal(t, "postgres://migrator:pass@dbhost:5432/mydb?sslmode=disable", dsn)
}

func TestMigrationDSNFromEnv_FallsBackToDSNFromEnv(t *testing.T) {
	t.Setenv("MIGRATION_DATABASE_URL", "")
	t.Setenv("DATABASE_URL", "postgres://user:pass@host:5432/db?sslmode=disable")
	dsn := pgadapter.MigrationDSNFromEnv()
	assert.Equal(t, "postgres://user:pass@host:5432/db?sslmode=disable", dsn)
}
