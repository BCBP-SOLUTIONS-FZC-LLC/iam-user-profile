//go:build integration

package postgres_test

// RunMigrations' rollback tolerance (helm rollback to an image older than
// the applied schema), which nothing exercised.

import (
	"context"
	"sync"
	"testing"
	"time"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/dbseed"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

type warnRecorder struct {
	mu    sync.Mutex
	warns []string
}

func (r *warnRecorder) Debug(string, map[string]interface{}) {}
func (r *warnRecorder) Info(string, map[string]interface{})  {}
func (r *warnRecorder) Error(string, map[string]interface{}) {}
func (r *warnRecorder) Warn(msg string, _ map[string]interface{}) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.warns = append(r.warns, msg)
}

func startMigrationDB(t *testing.T) (string, *dbseed.Pool) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping postgres integration test in short mode")
	}
	ctx := context.Background()
	c, err := tcpostgres.Run(ctx, "postgres:19-alpine",
		tcpostgres.WithDatabase("user_profile"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("testpassword"),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").
			WithOccurrence(2).WithStartupTimeout(30*time.Second)),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Terminate(ctx) })
	dsn, err := c.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)
	raw, err := dbseed.New(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(raw.Close)
	return dsn, raw
}

func TestRunMigrations_IdempotentAndRollbackTolerant(t *testing.T) {
	dsn, raw := startMigrationDB(t)
	ctx := context.Background()

	require.NoError(t, pgadapter.RunMigrations(ctx, dsn))
	require.NoError(t, pgadapter.RunMigrations(ctx, dsn), "re-running is a no-op")

	// A rollback to an image older than the applied schema: the database
	// records a version this image has no migration for. Keep running.
	_, err := raw.Exec(ctx, `UPDATE pgcommon_migrations SET version = 99`)
	require.NoError(t, err)
	log := &warnRecorder{}
	require.NoError(t, pgadapter.RunMigrations(ctx, dsn, log), "a newer schema must not crash-loop a rollback")
	require.Len(t, log.warns, 1)
	assert.Contains(t, log.warns[0], "newer than this image")

	// A dirty schema (a migration that failed half-way) still stops startup.
	_, err = raw.Exec(ctx, `UPDATE pgcommon_migrations SET dirty = true`)
	require.NoError(t, err)
	assert.Error(t, pgadapter.RunMigrations(ctx, dsn))
}
