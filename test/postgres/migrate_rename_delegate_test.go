//go:build integration

package postgres_test

// Migration 000002: user_availability.delegate_id → delegate_user_id.
// Drives the real migration files (the same ones RunMigrations embeds) one
// step at a time: an existing delegate pointer must survive the rename in both
// directions, and idx_user_avail_delegate must follow the column.

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/dbseed"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"
)

const delegateIndex = "idx_user_avail_delegate"

func availabilityColumns(ctx context.Context, t *testing.T, raw *dbseed.Pool) map[string]bool {
	t.Helper()
	rows, err := raw.Query(ctx, `
		SELECT column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name = 'user_availability'`)
	require.NoError(t, err)
	defer rows.Close()
	cols := map[string]bool{}
	for rows.Next() {
		var c string
		require.NoError(t, rows.Scan(&c))
		cols[c] = true
	}
	require.NoError(t, rows.Err())
	return cols
}

func delegateIndexDef(ctx context.Context, t *testing.T, raw *dbseed.Pool) string {
	t.Helper()
	var def string
	require.NoError(t, raw.QueryRow(ctx,
		`SELECT indexdef FROM pg_indexes WHERE schemaname = 'public' AND indexname = $1`, delegateIndex).Scan(&def))
	return def
}

func TestMigration000002_RenamesDelegateColumn_PreservesData_AndReverts(t *testing.T) {
	dsn, raw := startMigrationDB(t)
	ctx := context.Background()

	dir, err := filepath.Abs(filepath.Join("..", "..", "internal", "adapter", "outbound", "postgres", "migrations"))
	require.NoError(t, err)
	runner := &pgmigrate.Runner{FS: os.DirFS(dir), DSN: dsn}

	// ── Version 1: the original column name. ────────────────────────────────
	require.NoError(t, runner.Steps(ctx, 1))
	v, dirty, err := runner.Version(ctx)
	require.NoError(t, err)
	require.False(t, dirty)
	require.EqualValues(t, 1, v)
	require.True(t, availabilityColumns(ctx, t, raw)["delegate_id"])

	tenantID, userID, delegate := uuid.New(), uuid.New(), uuid.New()
	now := time.Now().UTC()
	_, err = raw.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`, userID, tenantID, "mig-"+userID.String()[:8]+"@example.com", now)
	require.NoError(t, err)
	_, err = raw.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until, delegate_id)
		VALUES ($1, $2, 'ooo', $3, $4, $5)`, userID, tenantID, now.Add(-time.Hour), now.Add(48*time.Hour), delegate)
	require.NoError(t, err)

	// ── Up to version 2: renamed, value kept, index follows. ────────────────
	require.NoError(t, runner.Steps(ctx, 1))
	v, dirty, err = runner.Version(ctx)
	require.NoError(t, err)
	require.False(t, dirty)
	require.EqualValues(t, 2, v)

	cols := availabilityColumns(ctx, t, raw)
	assert.True(t, cols["delegate_user_id"], "column renamed to delegate_user_id")
	assert.False(t, cols["delegate_id"], "old column name gone")

	var got uuid.UUID
	require.NoError(t, raw.QueryRow(ctx,
		`SELECT delegate_user_id FROM user_availability WHERE user_id = $1 AND tenant_id = $2`, userID, tenantID).Scan(&got))
	assert.Equal(t, delegate, got, "existing delegate pointer preserved by the rename")

	def := delegateIndexDef(ctx, t, raw)
	assert.Contains(t, def, "(tenant_id, delegate_user_id)", "index columns follow the rename")
	assert.Contains(t, def, "WHERE (delegate_user_id IS NOT NULL)", "partial predicate follows the rename")
	assert.NotContains(t, def, "delegate_id")

	// ── Down to version 1: restored. ────────────────────────────────────────
	require.NoError(t, runner.Down(ctx, 1))
	v, dirty, err = runner.Version(ctx)
	require.NoError(t, err)
	require.False(t, dirty)
	require.EqualValues(t, 1, v)

	cols = availabilityColumns(ctx, t, raw)
	assert.True(t, cols["delegate_id"], "down restores delegate_id")
	assert.False(t, cols["delegate_user_id"])
	require.NoError(t, raw.QueryRow(ctx,
		`SELECT delegate_id FROM user_availability WHERE user_id = $1 AND tenant_id = $2`, userID, tenantID).Scan(&got))
	assert.Equal(t, delegate, got, "value preserved through down")
	def = delegateIndexDef(ctx, t, raw)
	assert.Contains(t, def, "(tenant_id, delegate_id)")
	assert.Contains(t, def, "WHERE (delegate_id IS NOT NULL)")
}
