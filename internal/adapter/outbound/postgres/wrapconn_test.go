package postgres

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/puddle/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// wrapConnErr remaps SQLSTATE class 08/53/57/58 (availability failures,
// including 57014 statement_timeout, and 55P03 lock_timeout) to domain.ErrDependencyUnavailable. Other PgErrors (e.g. 23505 unique_violation)
// still pass through so the service layer can classify them.
func TestWrapConnErr_AvailabilitySQLStateMapsToDependencyUnavailable(t *testing.T) {
	for _, code := range []string{"08006", "53300", "55P03", "57P01", "57014", "58030"} {
		t.Run(code, func(t *testing.T) {
			pgErr := &pgconn.PgError{Code: code}
			got := wrapConnErr(pgErr)
			assert.ErrorIs(t, got, domain.ErrDependencyUnavailable)
		})
	}
}

func TestWrapConnErr_ConstraintPgErrorPassesThroughUnchanged(t *testing.T) {
	pgErr := &pgconn.PgError{Code: "23505"}
	got := wrapConnErr(pgErr)
	assert.Same(t, pgErr, got, "non-availability PgError must pass through, not get remapped")
}

func TestWrapConnErr_DomainErrorPassesThroughUnchanged(t *testing.T) {
	de := domain.NewError(domain.ErrUserNotFound, "not found")
	got := wrapConnErr(de)
	assert.Same(t, error(de), got)
}

func TestWrapConnErr_PgxNoRowsPassesThroughUnchanged(t *testing.T) {
	got := wrapConnErr(pgx.ErrNoRows)
	assert.ErrorIs(t, got, pgx.ErrNoRows)
}

// CRITICAL: an unrecognized plain Go error — the shape a caller's own
// RunInTx/withPool callback returns for its own business reasons — must
// pass through completely unchanged, not get silently reclassified as
// ErrDependencyUnavailable.
func TestWrapConnErr_UnrecognizedGenericErrorPassesThroughUnchanged(t *testing.T) {
	businessErr := errors.New("dial tcp: connection refused")

	got := wrapConnErr(businessErr)

	assert.Same(t, businessErr, got)
	assert.ErrorIs(t, got, businessErr)
}

func TestWrapConnErr_ClosedPoolMapsToDependencyUnavailable(t *testing.T) {
	got := wrapConnErr(puddle.ErrClosedPool)
	assert.ErrorIs(t, got, domain.ErrDependencyUnavailable)
}

func TestWrapConnErr_ContextCanceledPassesThroughUnchanged(t *testing.T) {
	got := wrapConnErr(context.Canceled)
	assert.ErrorIs(t, got, context.Canceled)
}

func TestWrapConnErr_DeadlineExceededPassesThroughUnchanged(t *testing.T) {
	got := wrapConnErr(context.DeadlineExceeded)
	assert.ErrorIs(t, got, context.DeadlineExceeded)
}

func TestWrapConnErr_NilPassesThrough(t *testing.T) {
	assert.NoError(t, wrapConnErr(nil))
}

func TestTxFromContext_NoTx_ReturnsFalse(t *testing.T) {
	_, ok := TxFromContext(context.Background())
	assert.False(t, ok)
}

func TestWithTx_VerifyKeyIsolation(t *testing.T) {
	_, ok := TxFromContext(context.Background())
	assert.False(t, ok, "empty context should not have a tx")
}

// GAP-6: a refused connection (PgBouncer/Postgres down) arrives as a real
// *pgconn.ConnectError wrapping a *net.OpError, with no SQLSTATE. It must be
// classified as unavailable so the API answers 503 DEPENDENCY_UNAVAILABLE.
func refusedConnectErr(t *testing.T) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close()) // nothing listens there now → connection refused
	_, err = pgconn.Connect(ctx, "postgres://u:p@"+addr+"/db?sslmode=disable&connect_timeout=2")
	require.Error(t, err)
	var ce *pgconn.ConnectError
	require.ErrorAs(t, err, &ce, "precondition: pgx reports a *pgconn.ConnectError")
	return err
}

func TestIsDBUnavailable_RefusedConnection_True(t *testing.T) {
	err := refusedConnectErr(t)
	assert.True(t, isDBUnavailable(err))
	assert.ErrorIs(t, wrapConnErr(err), domain.ErrDependencyUnavailable)
}

func TestIsDBUnavailable_BareNetOpError_True(t *testing.T) {
	opErr := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused")}
	assert.True(t, isDBUnavailable(opErr))
}

func TestIsDBUnavailable_WrappedRefusedConnection_True(t *testing.T) {
	err := fmt.Errorf("find user: %w", fmt.Errorf("acquire: %w", refusedConnectErr(t)))
	assert.True(t, isDBUnavailable(err))
	assert.ErrorIs(t, wrapConnErr(err), domain.ErrDependencyUnavailable)
}

func TestIsDBUnavailable_NormalSQLErrors_False(t *testing.T) {
	for _, code := range []string{"23505", "23503", "42P01", "22007"} {
		assert.False(t, isDBUnavailable(&pgconn.PgError{Code: code}), code)
	}
	assert.False(t, isDBUnavailable(errors.New("dial tcp: connection refused")), "plain string error is not a network error")
	assert.False(t, isDBUnavailable(context.Canceled))
}

// 57014 statement_timeout keeps its existing classification.
func TestIsDBUnavailable_StatementTimeoutUnchanged(t *testing.T) {
	assert.True(t, isDBUnavailable(&pgconn.PgError{Code: "57014"}))
}
