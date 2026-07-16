package postgres

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// Covers the BeginTx error branch of newBeginTxFn (the closure returned by
// ResetExpiredOOOAtomic). A closed sysPool makes BeginTx fail deterministically
// so the `if err != nil { return nil, err }` block executes.
func TestAvailabilityRepository_NewBeginTxFn_BeginTxError(t *testing.T) {
	t.Parallel()
	// Unreachable DSN — pgxpool.New succeeds without a live connection
	// because pool creation is lazy; Close then makes any BeginTx fail
	// immediately with "closed pool".
	cfg, err := pgxpool.ParseConfig("postgres://x:x@127.0.0.1:1/x?sslmode=disable&connect_timeout=1")
	require.NoError(t, err)
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	pool.Close()

	r := &AvailabilityRepository{sysPool: pool}
	begin := r.newBeginTxFn()

	_, err = begin(context.Background())
	require.Error(t, err, "closed sysPool must surface as BeginTx error")
}
