// Package postgres_test — additional DSN construction tests.
// Covers where the statement/lock timeouts live and fixtures.OutboxPublisher construction,
// which complement the baseline cases already in db_test.go.
package postgres_test

import (
	"testing"
	"time"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// PG_STATEMENT_TIMEOUT / PG_LOCK_TIMEOUT are platform-pgcommon's: they land
// on pgcommon.Config.StatementTimeout / LockTimeout (applied per transaction
// with SET LOCAL, which holds behind PgBouncer) and are never encoded into
// the DSN, which PgBouncer transaction pooling would not honour.
func TestDSNFromEnv_TimeoutsAreNotInTheDSN(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("PG_HOST", "localhost")
	t.Setenv("PG_PORT", "5432")
	t.Setenv("PG_USER", "u")
	t.Setenv("PG_PASSWORD", "p")
	t.Setenv("PG_DBNAME", "db")
	t.Setenv("PG_SSLMODE", "disable")
	t.Setenv("PG_STATEMENT_TIMEOUT", "5s")
	t.Setenv("PG_LOCK_TIMEOUT", "2s")

	dsn := pgadapter.DSNFromEnv()
	require.NotEmpty(t, dsn)
	assert.NotContains(t, dsn, "statement_timeout")
	assert.NotContains(t, dsn, "lock_timeout")

	cfg, _ := pgcommon.ConfigFromEnv()
	assert.Equal(t, 5*time.Second, cfg.StatementTimeout)
	assert.Equal(t, 2*time.Second, cfg.LockTimeout)
}

// TestDSNFromEnv_DATABASE_URL_TakesPrecedence verifies that DATABASE_URL
// is returned verbatim.
func TestDSNFromEnv_DATABASE_URL_TakesPrecedence(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x:y@h:5432/d?sslmode=disable")
	t.Setenv("PG_STATEMENT_TIMEOUT", "5s")
	assert.Equal(t, "postgres://x:y@h:5432/d?sslmode=disable", pgadapter.DSNFromEnv())
}

// TestNewOutboxPublisher_NotNil verifies that fixtures.NewOutboxPublisher returns a
// non-nil publisher for any source string, including the empty string.
func TestNewOutboxPublisher_NotNil(t *testing.T) {
	cases := []string{"iam-user-profile", "test-source", ""}
	for _, src := range cases {
		pub := fixtures.NewOutboxPublisher(src)
		assert.NotNil(t, pub, "fixtures.NewOutboxPublisher(%q) must not return nil", src)
	}
}
