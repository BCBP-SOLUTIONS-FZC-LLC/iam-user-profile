package postgres_test

import (
	"strings"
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
	assert.Contains(t, dsn, "host=myhost")
	assert.Contains(t, dsn, "port=5433")
	assert.Contains(t, dsn, "user=appuser")
	assert.Contains(t, dsn, "password=secret")
	assert.Contains(t, dsn, "dbname=mydb")
	assert.Contains(t, dsn, "sslmode=disable")
}

func TestDSNFromEnv_Defaults(t *testing.T) {
	// Clear all relevant env vars so defaults are used.
	for _, k := range []string{"DATABASE_URL", "PG_HOST", "PG_PORT", "PG_USER", "PG_PASSWORD", "PG_DBNAME", "PG_SSLMODE"} {
		t.Setenv(k, "")
	}

	dsn := pgadapter.DSNFromEnv()
	require.NotEmpty(t, dsn)
	assert.True(t, strings.Contains(dsn, "host=localhost"), "default host must be localhost")
	assert.True(t, strings.Contains(dsn, "port=5432"), "default port must be 5432")
	assert.True(t, strings.Contains(dsn, "sslmode=require"), "default sslmode must be require")
}
