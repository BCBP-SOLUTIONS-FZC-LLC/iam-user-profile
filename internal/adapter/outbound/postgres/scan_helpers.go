package postgres

// scan_helpers.go — extracted rows-drainage functions.
//
// Every function here takes a scanRows (minimal pgx.Rows subset) rather than
// the concrete pgx interface, so tests can drive them with an inline mock and
// force the error branches deterministically. The four production repository
// methods delegate their for-rows-Next loops to these helpers, which makes
// the loops themselves reachable through unit tests without a full pgx mock
// driver.

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/google/uuid"
)

// scanRows is the minimal subset of pgx.Rows used by the drainage helpers.
// Defined locally so tests can implement it in ~30 lines.
type scanRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close()
}

// queryFn is the small subset of tx.Query() we call. Extracted so the
// query-then-scan combinator below can be tested against a fake without
// standing up a real pgx.Tx.
type queryFn func() (scanRows, error)

// queryAndDrain runs queryFn, then feeds the resulting rows to drainer. If
// queryFn errors, drainer is never called. Any errors surface unchanged.
// Every caller in this package uses this shape, so having a single helper
// makes the outer `if err != nil { return err }` branch reachable from a
// unit test that supplies a failing queryFn.
func queryAndDrain[T any](q queryFn, drainer func(scanRows) (T, error)) (T, error) {
	var zero T
	rows, err := q()
	if err != nil {
		return zero, err
	}
	return drainer(rows)
}

// scanPendingErasureRows drains a ListSignatureErasurePending query result.
// Returns the accumulated rows and the first error encountered (either from
// Scan mid-loop or from rows.Err() after the loop drains).
func scanPendingErasureRows(rows scanRows) ([]port.PendingErasure, error) {
	defer rows.Close()
	var out []port.PendingErasure
	for rows.Next() {
		var p port.PendingErasure
		if err := rows.Scan(&p.TenantID, &p.UserID, &p.SignatureKey); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// scanUUIDRows drains a RETURNING user_id query result into a []uuid.UUID.
// Used by ClearInboundDelegates.
func scanUUIDRows(rows scanRows) ([]uuid.UUID, error) {
	defer rows.Close()
	var out []uuid.UUID
	for rows.Next() {
		var uid uuid.UUID
		if err := rows.Scan(&uid); err != nil {
			return nil, err
		}
		out = append(out, uid)
	}
	return out, rows.Err()
}

// scanClearedDelegateRows drains a ClearInboundDelegates
// UPDATE ... RETURNING user_id, status, ooo_from, ooo_until, note result into
// full domain.Availability values (Bug 2 fix: the caller needs the
// delegator's actual, current status to build an accurate
// UserAvailabilityChanged event — not a synthetic 'available' one).
// tenantID is the caller's known tenant (not itself a RETURNING column,
// since ClearInboundDelegates already scopes the UPDATE to a single tenant).
// DelegateUserID is left nil: this row's delegate_user_id was just cleared.
func scanClearedDelegateRows(tenantID uuid.UUID) func(scanRows) ([]*domain.Availability, error) {
	return func(rows scanRows) ([]*domain.Availability, error) {
		defer rows.Close()
		var out []*domain.Availability
		for rows.Next() {
			a := &domain.Availability{TenantID: tenantID}
			if err := rows.Scan(&a.UserID, &a.Status, &a.OOOFrom, &a.OOOUntil, &a.Note); err != nil {
				return nil, err
			}
			out = append(out, a)
		}
		return out, rows.Err()
	}
}

// scanViolationCountRows drains ClaimRLSViolations's GROUP BY result.
func scanViolationCountRows(rows scanRows) (map[string]int64, error) {
	defer rows.Close()
	out := make(map[string]int64)
	for rows.Next() {
		var vType string
		var n int64
		if err := rows.Scan(&vType, &n); err != nil {
			return nil, err
		}
		out[vType] = n
	}
	return out, rows.Err()
}

// candidatePair is the (userID, tenantID) tuple returned by the candidate
// SELECT in ResetExpiredOOOAtomic.
type candidatePair struct{ UserID, TenantID uuid.UUID }

// resetOneRowTx is the minimal pgx.Tx subset used by the per-row reset
// helper below. Locally defined so tests can back it with a ~15-line fake
// without pulling in pgxmock. Commit/Rollback are no longer part of this
// interface — pgcommon.Pool.WithTx (via runInTxFunc below) owns that
// lifecycle now, since *pgcommon.Pool has no BeginTx that can hand back a
// tx for the caller to commit/rollback manually across two separate calls.
type resetOneRowTx interface {
	QueryRow(ctx context.Context, sql string, args ...any) resetOneRow
}

// resetOneRow is the tiny subset of pgx.Row we call — just Scan.
type resetOneRow interface {
	Scan(dest ...any) error
}

// runInTxFunc runs fn inside a transaction and commits on a nil return,
// rolls back on non-nil — matching withPool / pgcommon.RunInTx's contract
// (production wiring attaches the tx via WithTx). Function-typed, not a full
// interface, so production wiring is a simple closure and tests inject
// their own fake without an adapter type.
type runInTxFunc func(ctx context.Context, fn func(ctx context.Context, tx resetOneRowTx) error) error

// enqueueOnTxFn matches the caller-provided enqueue callback shape used
// inside the per-row transaction. It receives the raw pgx.Tx from production
// (so it can INSERT into outbox_events using the caller's real driver);
// tests wrap this in a small adapter so the fake tx type flows through.
type enqueueOnTxFn func(ctx context.Context, tx resetOneRowTx, a *availabilityPayload) error

// availabilityPayload is the subset of domain.Availability that
// resetOneExpiredRow needs to build and hand to enqueueFn. Keeping this
// type local to the helper avoids a domain-package import from tests that
// only want to unit-test the branching logic.
type availabilityPayload struct {
	UserID, TenantID uuid.UUID
}

// resetOneExpiredRow runs one iteration of the ResetExpiredOOOAtomic
// per-row loop. Returns (true, nil) if the row was reset and committed;
// (false, nil) if the row is no longer expired (pgx.ErrNoRows on the
// UPDATE ... RETURNING); (false, err) on any other failure path.
//
// Every branch of this function is unit-testable via the fake runInTxFunc /
// resetOneRowTx / resetOneRow implementations in reset_one_row_test.go.
func resetOneExpiredRow(
	ctx context.Context,
	runInTx runInTxFunc,
	updateSQL string,
	cand candidatePair,
	enqueueFn enqueueOnTxFn,
) (bool, error) {
	var updated bool
	err := runInTx(ctx, func(ctx context.Context, tx resetOneRowTx) error {
		a := &availabilityPayload{}
		if err := tx.QueryRow(ctx, updateSQL, cand.UserID, cand.TenantID).
			Scan(&a.UserID, &a.TenantID); err != nil {
			if isNoRows(err) {
				// Row is no longer expired (concurrent update); nothing to
				// do — commit the (empty) transaction rather than error.
				return nil
			}
			return err
		}
		if err := enqueueFn(ctx, tx, a); err != nil {
			return err
		}
		updated = true
		return nil
	})
	if err != nil {
		// Guard against a post-fn commit failure: fn may have already set
		// updated = true before WithTx's own Commit call failed.
		updated = false
	}
	return updated, err
}

// scanExpiredOOORows drains a ResetExpiredOOO RETURNING query into Availability
// values reset to 'available'. Mirrors the shape of scanClearedDelegateRows but
// uses the package-level scanRows interface rather than taking pgx.Rows directly.
func scanExpiredOOORows(rows scanRows) ([]*domain.Availability, error) {
	defer rows.Close()
	var out []*domain.Availability
	for rows.Next() {
		a := &domain.Availability{Status: domain.AvailabilityAvailable}
		if err := rows.Scan(&a.UserID, &a.TenantID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// scanCandidatePairs drains the ResetExpiredOOOAtomic candidate SELECT.
func scanCandidatePairs(rows scanRows) ([]candidatePair, error) {
	defer rows.Close()
	var out []candidatePair
	for rows.Next() {
		var c candidatePair
		if err := rows.Scan(&c.UserID, &c.TenantID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// activationPayload is the subset of domain.Availability that
// activateOnePendingRow needs to build and hand to enqueueFn. Unlike
// availabilityPayload (always 'available' after a reset), the resulting
// status here varies per row — either 'ooo' (activated) or the row's prior
// status (a missed window was cleared instead) — so it must be scanned back
// from the UPDATE ... RETURNING rather than assumed by the caller.
//
// The OOO window, delegate and note are scanned too: an activation is the
// moment work starts routing to the delegate, so the UserAvailabilityChanged
// it emits must carry them (consumers route on delegate_user_id).
type activationPayload struct {
	UserID, TenantID  uuid.UUID
	Status            domain.AvailabilityStatus
	OOOFrom, OOOUntil *time.Time
	DelegateUserID    *uuid.UUID
	Note              string
}

// activateOnTxFn matches the caller-provided enqueue callback shape used
// inside activateOnePendingRow's per-row transaction. Mirrors enqueueOnTxFn.
type activateOnTxFn func(ctx context.Context, tx resetOneRowTx, a *activationPayload) error

// activateOnePendingRow runs one iteration of the ActivatePendingOOOAtomic
// per-row loop — the activation-sweep counterpart to resetOneExpiredRow,
// kept as a separate function (rather than generalizing resetOneExpiredRow
// to a variable column count) so the well-covered reset path is untouched.
//
// Returns (true, nil) if the row was activated or cleared and committed;
// (false, nil) if the row no longer matches (pgx.ErrNoRows on the
// UPDATE ... RETURNING — e.g. a concurrent user PUT already changed it);
// (false, err) on any other failure path.
func activateOnePendingRow(
	ctx context.Context,
	runInTx runInTxFunc,
	updateSQL string,
	cand candidatePair,
	enqueueFn activateOnTxFn,
) (bool, error) {
	var updated bool
	err := runInTx(ctx, func(ctx context.Context, tx resetOneRowTx) error {
		a := &activationPayload{}
		if err := tx.QueryRow(ctx, updateSQL, cand.UserID, cand.TenantID).
			Scan(&a.UserID, &a.TenantID, &a.Status, &a.OOOFrom, &a.OOOUntil, &a.DelegateUserID, &a.Note); err != nil {
			if isNoRows(err) {
				// Row no longer matches (concurrent update); nothing to do —
				// commit the (empty) transaction rather than error.
				return nil
			}
			return err
		}
		if err := enqueueFn(ctx, tx, a); err != nil {
			return err
		}
		updated = true
		return nil
	})
	if err != nil {
		// Guard against a post-fn commit failure: fn may have already set
		// updated = true before WithTx's own Commit call failed.
		updated = false
	}
	return updated, err
}
