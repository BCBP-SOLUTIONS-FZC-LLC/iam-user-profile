package postgres

// scan_helpers_test.go — drive every error branch of the four rows-scanning
// helpers with a deterministic in-process mock. No Docker, no pgxmock, no
// network — just a tiny fake that returns whatever Next/Scan/Err values we
// dial in.
//
// Covers the remaining <1% of the merged coverage report: the `Scan mid-loop
// error` and `Err after drain` branches inside every for-rows-Next loop in
// the postgres adapter.

import (
	"context"
	"errors"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockRows implements the local scanRows interface with configurable
// per-row Next() / Scan() outcomes.
type mockRows struct {
	// rows: for each element, provide the sequence of values Scan should
	// write into the dest args on that iteration. Scan(err) can be set for a
	// specific iteration by setting scanErrOn to that iteration's index.
	rows       []func(dest ...any)
	scanErrOn  int   // 1-based index; 0 disables. Scan on this iteration returns scanErr.
	scanErr    error // returned by Scan when iteration == scanErrOn
	errAfter   error // returned by Err() once Next() drains
	nextCount  int   // internal — number of Next() calls issued
	closeCount int   // internal — number of Close() calls (defer safety)
}

func (m *mockRows) Next() bool {
	if m.nextCount >= len(m.rows) {
		return false
	}
	m.nextCount++
	return true
}

func (m *mockRows) Scan(dest ...any) error {
	if m.scanErrOn > 0 && m.nextCount == m.scanErrOn {
		return m.scanErr
	}
	// Delegate to the row-specific writer.
	m.rows[m.nextCount-1](dest...)
	return nil
}

func (m *mockRows) Err() error { return m.errAfter }
func (m *mockRows) Close()     { m.closeCount++ }

// ── scanPendingErasureRows ──────────────────────────────────────────────────

func TestScanPendingErasureRows_HappyPath(t *testing.T) {
	tenantID := uuid.New()
	userA := uuid.New()
	userB := uuid.New()
	m := &mockRows{rows: []func(dest ...any){
		func(dest ...any) {
			*dest[0].(*uuid.UUID) = tenantID
			*dest[1].(*uuid.UUID) = userA
			*dest[2].(*string) = "t/a/sig"
		},
		func(dest ...any) {
			*dest[0].(*uuid.UUID) = tenantID
			*dest[1].(*uuid.UUID) = userB
			*dest[2].(*string) = ""
		},
	}}
	got, err := scanPendingErasureRows(m)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, userA, got[0].UserID)
	assert.Equal(t, "t/a/sig", got[0].SignatureKey)
	assert.Equal(t, userB, got[1].UserID)
	assert.Equal(t, "", got[1].SignatureKey)
	assert.Equal(t, 1, m.closeCount, "defer rows.Close() must fire exactly once")
}

func TestScanPendingErasureRows_ScanMidLoopError(t *testing.T) {
	scanErr := errors.New("column decode failed")
	m := &mockRows{
		rows: []func(dest ...any){
			func(dest ...any) {
				*dest[0].(*uuid.UUID) = uuid.New()
				*dest[1].(*uuid.UUID) = uuid.New()
				*dest[2].(*string) = "t/u/sig"
			},
			func(...any) { /* never called */ },
		},
		scanErrOn: 2, // second Scan fails
		scanErr:   scanErr,
	}
	got, err := scanPendingErasureRows(m)
	require.Error(t, err)
	assert.ErrorIs(t, err, scanErr)
	assert.Nil(t, got, "helper must return (nil, err) on Scan failure")
}

func TestScanPendingErasureRows_ErrAfterDrain(t *testing.T) {
	streamErr := errors.New("cursor stream broken")
	m := &mockRows{
		rows:     []func(dest ...any){},
		errAfter: streamErr,
	}
	got, err := scanPendingErasureRows(m)
	require.Error(t, err)
	assert.ErrorIs(t, err, streamErr)
	assert.Empty(t, got)
}

// ── scanUUIDRows ────────────────────────────────────────────────────────────

func TestScanUUIDRows_HappyPath(t *testing.T) {
	a, b := uuid.New(), uuid.New()
	m := &mockRows{rows: []func(dest ...any){
		func(dest ...any) { *dest[0].(*uuid.UUID) = a },
		func(dest ...any) { *dest[0].(*uuid.UUID) = b },
	}}
	got, err := scanUUIDRows(m)
	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{a, b}, got)
}

func TestScanUUIDRows_ScanError(t *testing.T) {
	scanErr := errors.New("scan boom")
	m := &mockRows{
		rows: []func(dest ...any){
			func(...any) {}, // not reached
		},
		scanErrOn: 1,
		scanErr:   scanErr,
	}
	got, err := scanUUIDRows(m)
	require.ErrorIs(t, err, scanErr)
	assert.Nil(t, got)
}

func TestScanUUIDRows_ErrAfterDrain(t *testing.T) {
	streamErr := errors.New("late error")
	m := &mockRows{errAfter: streamErr}
	_, err := scanUUIDRows(m)
	require.ErrorIs(t, err, streamErr)
}

// ── scanViolationCountRows ──────────────────────────────────────────────────

func TestScanViolationCountRows_HappyPath(t *testing.T) {
	m := &mockRows{rows: []func(dest ...any){
		func(dest ...any) {
			*dest[0].(*string) = "cross_tenant_access"
			*dest[1].(*int64) = 5
		},
		func(dest ...any) {
			*dest[0].(*string) = "missing_or_invalid_guc"
			*dest[1].(*int64) = 12
		},
	}}
	got, err := scanViolationCountRows(m)
	require.NoError(t, err)
	assert.EqualValues(t, 5, got["cross_tenant_access"])
	assert.EqualValues(t, 12, got["missing_or_invalid_guc"])
}

func TestScanViolationCountRows_ScanError(t *testing.T) {
	scanErr := errors.New("bad column type")
	m := &mockRows{
		rows:      []func(dest ...any){func(...any) {}},
		scanErrOn: 1,
		scanErr:   scanErr,
	}
	_, err := scanViolationCountRows(m)
	require.ErrorIs(t, err, scanErr)
}

func TestScanViolationCountRows_ErrAfterDrain(t *testing.T) {
	streamErr := errors.New("stream")
	m := &mockRows{errAfter: streamErr}
	_, err := scanViolationCountRows(m)
	require.ErrorIs(t, err, streamErr)
}

// ── scanCandidatePairs ──────────────────────────────────────────────────────

func TestScanCandidatePairs_HappyPath(t *testing.T) {
	u1, t1 := uuid.New(), uuid.New()
	u2, t2 := uuid.New(), uuid.New()
	m := &mockRows{rows: []func(dest ...any){
		func(dest ...any) {
			*dest[0].(*uuid.UUID) = u1
			*dest[1].(*uuid.UUID) = t1
		},
		func(dest ...any) {
			*dest[0].(*uuid.UUID) = u2
			*dest[1].(*uuid.UUID) = t2
		},
	}}
	got, err := scanCandidatePairs(m)
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, u1, got[0].UserID)
	assert.Equal(t, t1, got[0].TenantID)
	assert.Equal(t, u2, got[1].UserID)
	assert.Equal(t, t2, got[1].TenantID)
}

func TestScanCandidatePairs_ScanError(t *testing.T) {
	scanErr := errors.New("boom")
	m := &mockRows{
		rows:      []func(dest ...any){func(...any) {}},
		scanErrOn: 1,
		scanErr:   scanErr,
	}
	got, err := scanCandidatePairs(m)
	require.ErrorIs(t, err, scanErr)
	assert.Nil(t, got)
}

func TestScanCandidatePairs_ErrAfterDrain(t *testing.T) {
	streamErr := errors.New("late err")
	m := &mockRows{errAfter: streamErr}
	_, err := scanCandidatePairs(m)
	require.ErrorIs(t, err, streamErr)
}

// ── queryAndDrain combinator ────────────────────────────────────────────────

func TestQueryAndDrain_QueryError_ShortCircuits(t *testing.T) {
	queryErr := errors.New("relation does not exist")
	got, err := queryAndDrain(
		func() (scanRows, error) { return nil, queryErr },
		func(scanRows) ([]int, error) {
			t.Fatal("drainer must not be called when query fails")
			return nil, nil
		},
	)
	require.ErrorIs(t, err, queryErr)
	assert.Nil(t, got)
}

func TestQueryAndDrain_DrainerError_Surfaces(t *testing.T) {
	drainErr := errors.New("scan boom")
	m := &mockRows{}
	got, err := queryAndDrain(
		func() (scanRows, error) { return m, nil },
		func(scanRows) ([]int, error) { return nil, drainErr },
	)
	require.ErrorIs(t, err, drainErr)
	assert.Nil(t, got)
}

func TestQueryAndDrain_Success_ReturnsDrained(t *testing.T) {
	m := &mockRows{}
	want := []int{1, 2, 3}
	got, err := queryAndDrain(
		func() (scanRows, error) { return m, nil },
		func(scanRows) ([]int, error) { return want, nil },
	)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// ── scanClearedDelegateRows ─────────────────────────────────────────────────

// TestScanClearedDelegateRows_ScanError covers scan_helpers.go:95.92,97.5.
// When rows.Scan returns an error mid-loop, the function returns (nil, err).
func TestScanClearedDelegateRows_ScanError(t *testing.T) {
	tenantID := uuid.New()
	scanErr := errors.New("column decode error")
	m := &mockRows{
		rows: []func(dest ...any){
			func(...any) {}, // Scan on first row returns scanErr
		},
		scanErrOn: 1,
		scanErr:   scanErr,
	}
	scanner := scanClearedDelegateRows(tenantID)
	got, err := scanner(m)
	require.ErrorIs(t, err, scanErr)
	assert.Nil(t, got, "must return nil slice on Scan error")
}

// TestScanClearedDelegateRows_HappyPath verifies the success path.
func TestScanClearedDelegateRows_HappyPath(t *testing.T) {
	tenantID := uuid.New()
	userID := uuid.New()
	m := &mockRows{rows: []func(dest ...any){
		func(dest ...any) {
			*dest[0].(*uuid.UUID) = userID
			// status, ooo_from, ooo_until, note are written as zero/nil by mockRows
			// since we only test the scan path — the actual values don't matter here.
		},
	}}
	scanner := scanClearedDelegateRows(tenantID)
	got, err := scanner(m)
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, userID, got[0].UserID)
	assert.Equal(t, tenantID, got[0].TenantID)
}

// ── activateOnePendingRow ───────────────────────────────────────────────────

// fakeActivateTx is a resetOneRowTx that returns injectable scan values for
// activateOnePendingRow's three-column Scan(userID, tenantID, status).
type fakeActivateTx struct {
	scanErr    error
	scanValues []any // filled into dest[0], dest[1], dest[2]
}

type fakeActivateRow struct{ tx *fakeActivateTx }

func (r *fakeActivateRow) Scan(dest ...any) error {
	if r.tx.scanErr != nil {
		return r.tx.scanErr
	}
	for i, v := range r.tx.scanValues {
		if i >= len(dest) {
			break
		}
		switch d := dest[i].(type) {
		case *uuid.UUID:
			*d = v.(uuid.UUID)
		case *domain.AvailabilityStatus:
			*d = v.(domain.AvailabilityStatus)
		}
	}
	return nil
}

func (tx *fakeActivateTx) QueryRow(context.Context, string, ...any) resetOneRow {
	return &fakeActivateRow{tx: tx}
}

// fakeRunInTxActivate builds a runInTxFunc backed by any resetOneRowTx
// implementation — unlike fakeRunInTx (reset_one_row_test.go) which is
// tied to the concrete *fakeResetTx type.
func fakeRunInTxActivate(tx resetOneRowTx) runInTxFunc {
	return func(ctx context.Context, fn func(context.Context, resetOneRowTx) error) error {
		return fn(ctx, tx)
	}
}

// TestActivateOnePendingRow_EnqueueError_ReturnsFalse covers scan_helpers.go:248-253.
// When enqueueFn returns an error, activateOnePendingRow returns (false, err).
func TestActivateOnePendingRow_EnqueueError_ReturnsFalse(t *testing.T) {
	uid, tid := uuid.New(), uuid.New()
	tx := &fakeActivateTx{
		scanValues: []any{uid, tid, domain.AvailabilityOOO},
	}
	enqErr := errors.New("enqueue failed")
	updated, err := activateOnePendingRow(
		context.Background(),
		fakeRunInTxActivate(tx),
		"UPDATE …",
		candidatePair{UserID: uid, TenantID: tid},
		func(_ context.Context, _ resetOneRowTx, a *activationPayload) error {
			return enqErr
		},
	)
	require.ErrorIs(t, err, enqErr)
	assert.False(t, updated)
}

// TestActivateOnePendingRow_HappyPath covers scan_helpers.go:254 (updated = true).
// When enqueueFn succeeds and commit succeeds, activateOnePendingRow returns (true, nil).
func TestActivateOnePendingRow_HappyPath_ReturnsTrue(t *testing.T) {
	uid, tid := uuid.New(), uuid.New()
	tx := &fakeActivateTx{
		scanValues: []any{uid, tid, domain.AvailabilityOOO},
	}
	var captured *activationPayload
	updated, err := activateOnePendingRow(
		context.Background(),
		fakeRunInTxActivate(tx),
		"UPDATE …",
		candidatePair{UserID: uid, TenantID: tid},
		func(_ context.Context, _ resetOneRowTx, a *activationPayload) error {
			captured = a
			return nil
		},
	)
	require.NoError(t, err)
	assert.True(t, updated)
	require.NotNil(t, captured)
	assert.Equal(t, uid, captured.UserID)
	assert.Equal(t, tid, captured.TenantID)
	assert.Equal(t, domain.AvailabilityOOO, captured.Status)
}

// TestActivateOnePendingRow_ErrNoRows_ReturnsFalseNil verifies that ErrNoRows
// (concurrent update) is treated as "nothing to do" — (false, nil).
func TestActivateOnePendingRow_ErrNoRows_ReturnsFalseNil(t *testing.T) {
	tx := &fakeActivateTx{scanErr: pgx.ErrNoRows}
	updated, err := activateOnePendingRow(
		context.Background(),
		fakeRunInTxActivate(tx),
		"UPDATE …",
		candidatePair{},
		func(context.Context, resetOneRowTx, *activationPayload) error {
			t.Fatal("enqueue must NOT fire when concurrent update trips ErrNoRows")
			return nil
		},
	)
	require.NoError(t, err)
	assert.False(t, updated)
}

// ── compile-time assertion: the mock actually satisfies scanRows ────────────

var _ scanRows = (*mockRows)(nil)

// unusedPort keeps the port import "used" even though only the exported
// PendingErasure type is referenced in tests via package qualifier form.
var _ = port.PendingErasure{}
