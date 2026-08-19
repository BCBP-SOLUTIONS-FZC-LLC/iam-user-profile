package postgres

// Coverage-closing tests for resetOneExpiredRow — the per-row transaction
// body extracted from ResetExpiredOOOAtomic. Every failure path is
// exercised via a hand-rolled fake runInTxFunc that simulates
// pgcommon.Pool.WithTx's begin/commit-or-rollback contract, returning
// whatever error we dial in for the begin step, Scan, or the post-fn commit.

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── fake tx that returns injectable errors on Scan ──────────────────────────

type fakeResetTx struct {
	scanErr error
	// scanValues: when non-nil, Scan writes these into the dest args (2 uuids).
	scanValues []uuid.UUID
}

type fakeResetRow struct{ tx *fakeResetTx }

func (r *fakeResetRow) Scan(dest ...any) error {
	if r.tx.scanErr != nil {
		return r.tx.scanErr
	}
	if len(r.tx.scanValues) == 2 && len(dest) == 2 {
		*dest[0].(*uuid.UUID) = r.tx.scanValues[0]
		*dest[1].(*uuid.UUID) = r.tx.scanValues[1]
	}
	return nil
}

func (t *fakeResetTx) QueryRow(context.Context, string, ...any) resetOneRow {
	return &fakeResetRow{tx: t}
}

// fakeRunInTx builds a runInTxFunc simulating pgcommon.Pool.WithTx: beginErr
// short-circuits before fn ever runs (the BeginTx-error equivalent); when fn
// returns nil, commitErr simulates a post-fn commit failure (WithTx's own
// Commit call failing even though fn itself succeeded).
func fakeRunInTx(beginErr, commitErr error, tx *fakeResetTx) runInTxFunc {
	return func(ctx context.Context, fn func(context.Context, resetOneRowTx) error) error {
		if beginErr != nil {
			return beginErr
		}
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return commitErr
	}
}

// ── T-90: begin-equivalent error propagates ─────────────────────────────────

func TestResetOneExpiredRow_BeginError_Propagates(t *testing.T) {
	beginErr := errors.New("pool exhausted")
	updated, err := resetOneExpiredRow(
		context.Background(),
		fakeRunInTx(beginErr, nil, nil),
		"UPDATE …",
		candidatePair{UserID: uuid.New(), TenantID: uuid.New()},
		func(context.Context, resetOneRowTx, *availabilityPayload) error { return nil },
	)
	require.ErrorIs(t, err, beginErr)
	assert.False(t, updated)
}

// ── T-91: Scan pgx.ErrNoRows (concurrent update) is silent ─────────────────

func TestResetOneExpiredRow_ScanErrNoRows_ReturnsFalseNil(t *testing.T) {
	tx := &fakeResetTx{scanErr: pgx.ErrNoRows}
	updated, err := resetOneExpiredRow(
		context.Background(),
		fakeRunInTx(nil, nil, tx),
		"UPDATE …",
		candidatePair{},
		func(context.Context, resetOneRowTx, *availabilityPayload) error {
			t.Fatal("enqueue must NOT fire when concurrent update trips ErrNoRows")
			return nil
		},
	)
	require.NoError(t, err, "concurrent-update path must be silent")
	assert.False(t, updated)
}

// ── T-92: Scan generic error propagates ────────────────────────────────────

func TestResetOneExpiredRow_ScanGenericError_Propagates(t *testing.T) {
	scanErr := errors.New("column type mismatch")
	tx := &fakeResetTx{scanErr: scanErr}
	updated, err := resetOneExpiredRow(
		context.Background(),
		fakeRunInTx(nil, nil, tx),
		"UPDATE …",
		candidatePair{},
		func(context.Context, resetOneRowTx, *availabilityPayload) error {
			t.Fatal("enqueue must NOT fire on Scan failure")
			return nil
		},
	)
	require.ErrorIs(t, err, scanErr)
	assert.False(t, updated)
}

// ── T-93: enqueueFn error propagates and prevents commit ───────────────────

func TestResetOneExpiredRow_EnqueueError_NoCommit(t *testing.T) {
	tx := &fakeResetTx{scanValues: []uuid.UUID{uuid.New(), uuid.New()}}
	enqErr := errors.New("outbox insert failed")
	updated, err := resetOneExpiredRow(
		context.Background(),
		fakeRunInTx(nil, nil, tx),
		"UPDATE …",
		candidatePair{},
		func(context.Context, resetOneRowTx, *availabilityPayload) error { return enqErr },
	)
	require.ErrorIs(t, err, enqErr)
	assert.False(t, updated)
}

// ── T-94: commit error propagates ──────────────────────────────────────────

func TestResetOneExpiredRow_CommitError_Propagates(t *testing.T) {
	commitErr := errors.New("commit failed")
	tx := &fakeResetTx{scanValues: []uuid.UUID{uuid.New(), uuid.New()}}
	updated, err := resetOneExpiredRow(
		context.Background(),
		fakeRunInTx(nil, commitErr, tx),
		"UPDATE …",
		candidatePair{},
		func(context.Context, resetOneRowTx, *availabilityPayload) error { return nil },
	)
	require.ErrorIs(t, err, commitErr)
	assert.False(t, updated, "commit failure means the reset is not confirmed")
}

// ── T-95: Happy path — Scan succeeds, enqueue succeeds, commit succeeds ────

func TestResetOneExpiredRow_HappyPath_ReturnsTrueNil(t *testing.T) {
	uid, tid := uuid.New(), uuid.New()
	tx := &fakeResetTx{scanValues: []uuid.UUID{uid, tid}}
	var captured *availabilityPayload
	updated, err := resetOneExpiredRow(
		context.Background(),
		fakeRunInTx(nil, nil, tx),
		"UPDATE …",
		candidatePair{UserID: uid, TenantID: tid},
		func(_ context.Context, _ resetOneRowTx, a *availabilityPayload) error {
			captured = a
			return nil
		},
	)
	require.NoError(t, err)
	assert.True(t, updated)
	require.NotNil(t, captured)
	assert.Equal(t, uid, captured.UserID)
	assert.Equal(t, tid, captured.TenantID)
}
