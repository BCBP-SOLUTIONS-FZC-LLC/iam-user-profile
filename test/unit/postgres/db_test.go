package postgres_test

import (
	"testing"
	"time"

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
	// PG_USER/PG_DBNAME still required (pgcommon.ConfigFromEnv has no default
	// for either — see TestDSNFromEnv_MissingUserAndDBName_ReturnsEmpty below);
	// clear only host/port/sslmode so their defaults are exercised.
	t.Setenv("DATABASE_URL", "")
	t.Setenv("PG_USER", "appuser")
	t.Setenv("PG_DBNAME", "mydb")
	for _, k := range []string{"PG_HOST", "PG_PORT", "PG_SSLMODE"} {
		t.Setenv(k, "")
	}

	dsn := pgadapter.DSNFromEnv()
	require.NotEmpty(t, dsn)
	assert.Contains(t, dsn, "localhost", "default host must be localhost")
	assert.Contains(t, dsn, ":5432/", "default port must be 5432")
	assert.Contains(t, dsn, "sslmode=require", "default sslmode must be require")
}

// TestDSNFromEnv_MissingUserAndDBName_ReturnsEmpty documents a deliberate
// behavior change from this repo's former hand-rolled DSN builder (which
// defaulted PG_DBNAME to "user_profile"): DSNFromEnv now delegates to
// pgcommon.ConfigFromEnv, which requires both PG_USER and PG_DBNAME and
// returns an empty DSN (with a ConfigWarning, surfaced by main.go) rather
// than silently connecting to a guessed database name.
func TestDSNFromEnv_MissingUserAndDBName_ReturnsEmpty(t *testing.T) {
	for _, k := range []string{"DATABASE_URL", "PG_HOST", "PG_PORT", "PG_USER", "PG_PASSWORD", "PG_DBNAME", "PG_SSLMODE"} {
		t.Setenv(k, "")
	}

	dsn := pgadapter.DSNFromEnv()
	assert.Empty(t, dsn, "DSNFromEnv must return empty when PG_USER/PG_DBNAME are both unset")
}

func TestMigrationDSNFromEnv_ExplicitURL(t *testing.T) {
	t.Setenv("MIGRATION_DATABASE_URL", "postgres://migrator:pass@dbhost:5432/mydb?sslmode=disable")
	t.Setenv("PG_STATEMENT_TIMEOUT", "")
	dsn := pgadapter.MigrationDSNFromEnv()
	assert.Equal(t, "postgres://migrator:pass@dbhost:5432/mydb?sslmode=disable", dsn)
}

// Migrations get no statement timeout: long DDL and the advisory-lock wait
// must not be cut short.
func TestMigrationDSNFromEnv_NoStatementTimeout(t *testing.T) {
	t.Setenv("MIGRATION_DATABASE_URL", "postgres://migrator:pass@dbhost:5432/mydb?sslmode=disable")
	t.Setenv("PG_STATEMENT_TIMEOUT", "5s")
	assert.Equal(t, "postgres://migrator:pass@dbhost:5432/mydb?sslmode=disable", pgadapter.MigrationDSNFromEnv())
}

func TestMigrationDSNFromEnv_FallsBackToDSNFromEnv(t *testing.T) {
	t.Setenv("MIGRATION_DATABASE_URL", "")
	t.Setenv("DATABASE_URL", "postgres://user:pass@host:5432/db?sslmode=disable")
	dsn := pgadapter.MigrationDSNFromEnv()
	assert.Equal(t, "postgres://user:pass@host:5432/db?sslmode=disable", dsn)
}

func TestSystemPoolConfig_ForcesPGBouncerMode(t *testing.T) {
	t.Setenv("PG_BOUNCER_MODE", "false")
	t.Setenv("PG_MAX_CONNS", "20")
	t.Setenv("PG_SLOW_QUERY_THRESHOLD", "200ms")
	t.Setenv("PG_STATEMENT_TIMEOUT", "")

	cfg := pgadapter.SystemPoolConfig("postgres://sys@host/db", nil)
	assert.Equal(t, "postgres://sys@host/db", cfg.DSN)
	assert.True(t, cfg.PGBouncerMode, "sysPool must force PGBouncerMode:true — zero-value false breaks PgBouncer txn pooling")
	assert.Nil(t, cfg.GUCProvider, "sysPool must not inject tenant GUCs")
	assert.Nil(t, cfg.Tracer, "Tracer is wired by the call site, not SystemPoolConfig")
	assert.Nil(t, cfg.Logger, "nil log must leave Logger unset")
	assert.Equal(t, int32(20), cfg.MaxConns, "sysPool inherits pool sizing from ConfigFromEnv")
}

func TestSystemPoolConfig_InheritsTimeoutsAndOwnPoolName(t *testing.T) {
	t.Setenv("PG_STATEMENT_TIMEOUT", "5s")
	t.Setenv("PG_LOCK_TIMEOUT", "2s")
	cfg := pgadapter.SystemPoolConfig("postgres://sys@host/db?sslmode=disable", nil)
	assert.Equal(t, "postgres://sys@host/db?sslmode=disable", cfg.DSN, "the DSN is used verbatim")
	assert.Equal(t, 5*time.Second, cfg.StatementTimeout)
	assert.Equal(t, 2*time.Second, cfg.LockTimeout)
	assert.Equal(t, pgadapter.SystemPoolName, cfg.PoolName, "platform_db_* series of the two pools must not collide")
}

// PgBouncer mode is forced on after ConfigFromEnv picked its direct-mode
// MinConns default (2); unless PG_MIN_CONNS is set it must drop back to 0.
func TestSystemPoolConfig_MinConnsZeroUnlessSet(t *testing.T) {
	t.Setenv("PG_BOUNCER_MODE", "false")
	cfg := pgadapter.SystemPoolConfig("postgres://sys@host/db", nil)
	assert.Equal(t, int32(0), cfg.MinConns)

	t.Setenv("PG_MIN_CONNS", "3")
	cfg = pgadapter.SystemPoolConfig("postgres://sys@host/db", nil)
	assert.Equal(t, int32(3), cfg.MinConns)
}
