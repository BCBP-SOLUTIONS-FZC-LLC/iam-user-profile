package postgres

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Covers both branches of SystemDSNFromEnv — env var set vs falls back to
// DSNFromEnv(). The DSN itself is not connected to; we only assert the
// selection logic.
func TestSystemDSNFromEnv_UsesEnvVarWhenSet(t *testing.T) {
	const want = "postgres://sys:sys@sysdb:5432/user_profile?sslmode=disable"
	t.Setenv("SYSTEM_DATABASE_URL", want)
	got := SystemDSNFromEnv()
	assert.Equal(t, want, got)
}

func TestSystemDSNFromEnv_FallsBackToAppDSN(t *testing.T) {
	// Ensure the sys var is unset; leave DATABASE_URL to whatever DSNFromEnv
	// yields (may be empty in test env — that's fine, we're testing selection).
	t.Setenv("SYSTEM_DATABASE_URL", "")
	want := DSNFromEnv()
	got := SystemDSNFromEnv()
	assert.Equal(t, want, got, "unset SYSTEM_DATABASE_URL must return DSNFromEnv()")
}
