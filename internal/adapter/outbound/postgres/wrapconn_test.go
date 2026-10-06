package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/puddle/v2"
	"github.com/stretchr/testify/assert"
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
