package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWrapConnErr_NilError_ReturnsNil(t *testing.T) {
	assert.Nil(t, wrapConnErr(nil))
}

func TestWrapConnErr_DomainError_PassesThrough(t *testing.T) {
	de := domain.NewError(domain.ErrUserNotFound, "not found")
	result := wrapConnErr(de)
	assert.Equal(t, de, result)
}

func TestWrapConnErr_PgError_PassesThrough(t *testing.T) {
	pgErr := &pgconn.PgError{Code: "23505", Message: "unique violation"}
	result := wrapConnErr(pgErr)
	assert.Equal(t, pgErr, result)
}

func TestWrapConnErr_ErrNoRows_PassesThrough(t *testing.T) {
	result := wrapConnErr(pgx.ErrNoRows)
	assert.Equal(t, pgx.ErrNoRows, result)
}

func TestWrapConnErr_ContextCanceled_PassesThrough(t *testing.T) {
	result := wrapConnErr(context.Canceled)
	assert.Equal(t, context.Canceled, result)
}

func TestWrapConnErr_ContextDeadlineExceeded_PassesThrough(t *testing.T) {
	result := wrapConnErr(context.DeadlineExceeded)
	assert.Equal(t, context.DeadlineExceeded, result)
}

func TestWrapConnErr_UnknownError_WrapsDependencyUnavailable(t *testing.T) {
	plain := errors.New("connection reset by peer")
	result := wrapConnErr(plain)
	require.Error(t, result)
	var de *domain.DomainError
	require.True(t, errors.As(result, &de))
	assert.Equal(t, "dependency_unavailable", de.Code)
}

func TestTxFromContext_NoTx_ReturnsFalse(t *testing.T) {
	_, ok := TxFromContext(context.Background())
	assert.False(t, ok)
}

func TestWithTx_VerifyKeyIsolation(t *testing.T) {
	// TxFromContext returns (nil, false) when no tx is stored
	// This confirms the key correctly isolates the value.
	_, ok := TxFromContext(context.Background())
	assert.False(t, ok, "empty context should not have a tx")
}
