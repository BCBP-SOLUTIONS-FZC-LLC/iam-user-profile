package postgres

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// Closing the sysPool causes Query to fail; covers the wrapConnErr branch of
// ListSignatureErasurePending in the sysPool code path.
func TestUserRepository_ListSignatureErasurePending_SysPoolQueryError(t *testing.T) {
	t.Parallel()
	// Point at a definitely-unreachable DSN, then close immediately. Any
	// call to Query will fail without hitting the network.
	cfg, err := pgxpool.ParseConfig("postgres://x:x@127.0.0.1:1/x?sslmode=disable&connect_timeout=1")
	require.NoError(t, err)
	// Force pool exhaustion immediately by capping to 0.
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	pool.Close()

	repo := (&UserRepository{}).WithSysPool(pool)
	_, err = repo.ListSignatureErasurePending(context.Background(), 10)
	require.Error(t, err, "closed sysPool must surface as an error")
}
