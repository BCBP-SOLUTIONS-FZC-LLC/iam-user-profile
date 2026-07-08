// Package postgres_test — additional DSN construction tests.
// Covers DSN statement_timeout handling and NewOutboxPublisher construction,
// which complement the baseline cases already in db_test.go.
package postgres_test

import (
	"testing"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestDSNFromEnv_StatementTimeout verifies that a valid PG_STATEMENT_TIMEOUT
// duration is appended to the DSN as a millisecond integer in the options
// query parameter.
func TestDSNFromEnv_StatementTimeout(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("PG_HOST", "localhost")
	t.Setenv("PG_PORT", "5432")
	t.Setenv("PG_USER", "u")
	t.Setenv("PG_PASSWORD", "p")
	t.Setenv("PG_DBNAME", "db")
	t.Setenv("PG_SSLMODE", "disable")
	t.Setenv("PG_STATEMENT_TIMEOUT", "5s")

	dsn := pgadapter.DSNFromEnv()
	require.NotEmpty(t, dsn)
	// DSNFromEnv encodes the timeout as milliseconds in the options parameter.
	assert.Contains(t, dsn, "statement_timeout", "DSN must include statement_timeout option")
	assert.Contains(t, dsn, "5000", "5s must be encoded as 5000 ms")
}

// TestDSNFromEnv_InvalidTimeout_Ignored verifies that an unparseable
// PG_STATEMENT_TIMEOUT value is silently ignored and does not appear in
// the generated DSN.
func TestDSNFromEnv_InvalidTimeout_Ignored(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("PG_HOST", "localhost")
	t.Setenv("PG_PORT", "5432")
	t.Setenv("PG_USER", "u")
	t.Setenv("PG_PASSWORD", "p")
	t.Setenv("PG_DBNAME", "db")
	t.Setenv("PG_SSLMODE", "disable")
	t.Setenv("PG_STATEMENT_TIMEOUT", "notaduration")

	dsn := pgadapter.DSNFromEnv()
	require.NotEmpty(t, dsn)
	assert.NotContains(t, dsn, "statement_timeout", "invalid timeout must be ignored")
}

// TestDSNFromEnv_ZeroDuration_Ignored verifies that a zero-duration timeout
// (e.g. "0s") is not appended to the DSN.
func TestDSNFromEnv_ZeroDuration_Ignored(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("PG_HOST", "localhost")
	t.Setenv("PG_PORT", "5432")
	t.Setenv("PG_USER", "u")
	t.Setenv("PG_PASSWORD", "p")
	t.Setenv("PG_DBNAME", "db")
	t.Setenv("PG_SSLMODE", "disable")
	t.Setenv("PG_STATEMENT_TIMEOUT", "0s")

	dsn := pgadapter.DSNFromEnv()
	require.NotEmpty(t, dsn)
	assert.NotContains(t, dsn, "statement_timeout", "zero duration must be ignored")
}

// TestDSNFromEnv_DATABASE_URL_TakesPrecedence verifies that DATABASE_URL
// is returned verbatim and PG_STATEMENT_TIMEOUT is not applied to it
// (comment in source says "Ignored when DATABASE_URL is used").
func TestDSNFromEnv_DATABASE_URL_TakesPrecedence(t *testing.T) {
	const rawDSN = "postgres://user:pass@host:5432/db?sslmode=disable"
	t.Setenv("DATABASE_URL", rawDSN)
	t.Setenv("PG_STATEMENT_TIMEOUT", "10s")

	dsn := pgadapter.DSNFromEnv()
	assert.Equal(t, rawDSN, dsn, "DATABASE_URL must be returned verbatim, no timeout appended")
}

// TestDSNFromEnv_MillisecondTimeout verifies sub-second durations are
// correctly converted (e.g. "500ms" → 500).
func TestDSNFromEnv_MillisecondTimeout(t *testing.T) {
	t.Setenv("DATABASE_URL", "")
	t.Setenv("PG_HOST", "pghost")
	t.Setenv("PG_PORT", "5432")
	t.Setenv("PG_USER", "u")
	t.Setenv("PG_PASSWORD", "p")
	t.Setenv("PG_DBNAME", "db")
	t.Setenv("PG_SSLMODE", "disable")
	t.Setenv("PG_STATEMENT_TIMEOUT", "500ms")

	dsn := pgadapter.DSNFromEnv()
	require.NotEmpty(t, dsn)
	assert.Contains(t, dsn, "statement_timeout")
	assert.Contains(t, dsn, "500") // 500 ms
}

// TestNewOutboxPublisher_NotNil verifies that NewOutboxPublisher returns a
// non-nil publisher for any source string, including the empty string.
func TestNewOutboxPublisher_NotNil(t *testing.T) {
	cases := []string{"iam-user-profile", "test-source", ""}
	for _, src := range cases {
		pub := pgadapter.NewOutboxPublisher(src)
		assert.NotNil(t, pub, "NewOutboxPublisher(%q) must not return nil", src)
	}
}
