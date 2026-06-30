package postgres_test

import (
	"testing"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/stretchr/testify/assert"
)

// ── NewMaintenanceSweeper ─────────────────────────────────────────────────────

// TestNewMaintenanceSweeper_NotNil verifies that NewMaintenanceSweeper returns
// a non-nil value when given a nil pool. The constructor only stores the
// reference so no dereference (and therefore no panic) occurs here.
func TestNewMaintenanceSweeper_NotNil(t *testing.T) {
	sweeper := pgadapter.NewMaintenanceSweeper(nil)
	assert.NotNil(t, sweeper)
}

// TestNewMaintenanceSweeper_IsDistinctInstance verifies that two calls to
// NewMaintenanceSweeper return distinct pointers.
func TestNewMaintenanceSweeper_IsDistinctInstance(t *testing.T) {
	a := pgadapter.NewMaintenanceSweeper(nil)
	b := pgadapter.NewMaintenanceSweeper(nil)
	assert.NotSame(t, a, b)
}
