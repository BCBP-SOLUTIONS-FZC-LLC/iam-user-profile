package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type AvailabilityRepository struct {
	pool *pgcommon.Pool
	// sysPool is the privileged *pgcommon.Pool (BYPASSRLS role, no
	// GUCProvider) used for the cross-tenant OOO sweep; optional.
	sysPool *pgcommon.Pool
}

func NewAvailabilityRepository(pool *pgcommon.Pool) *AvailabilityRepository {
	return &AvailabilityRepository{pool: pool}
}

// NewAvailabilityRepositoryWithSysPool attaches a privileged pgcommon.Pool used
// exclusively by ResetExpiredOOO so the sweep can UPDATE across all tenants without
// being filtered by the per-tenant RLS policy.
func NewAvailabilityRepositoryWithSysPool(pool *pgcommon.Pool, sysPool *pgcommon.Pool) *AvailabilityRepository {
	return &AvailabilityRepository{pool: pool, sysPool: sysPool}
}

func (r *AvailabilityRepository) FindByUserID(ctx context.Context, tenantID, userID uuid.UUID) (*domain.Availability, error) {
	var a domain.Availability
	err := withPool(ctx, r.pool, func(tx pgx.Tx) error {
		row := tx.QueryRow(ctx, `
			SELECT user_id, tenant_id, status, ooo_from, ooo_until,
			       delegate_id, note, record_version, updated_at
			FROM user_availability
			WHERE user_id = $1 AND tenant_id = $2`, userID, tenantID)
		return row.Scan(
			&a.UserID, &a.TenantID, &a.Status,
			&a.OOOFrom, &a.OOOUntil, &a.DelegateID,
			&a.Note, &a.RecordVersion, &a.UpdatedAt,
		)
	})
	if err != nil {
		if isNoRows(err) {
			return &domain.Availability{
				UserID:    userID,
				TenantID:  tenantID,
				Status:    domain.AvailabilityAvailable,
				UpdatedAt: time.Now().UTC(),
			}, nil
		}
		return nil, err
	}
	return &a, nil
}

func (r *AvailabilityRepository) Upsert(ctx context.Context, a *domain.Availability, expectedVersion *int64) error {
	return withPool(ctx, r.pool, func(tx pgx.Tx) error {
		args := []any{a.UserID, a.TenantID, a.Status, a.OOOFrom, a.OOOUntil, a.DelegateID, a.Note}
		var q string
		if expectedVersion != nil {
			q = `INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until, delegate_id, note)
				VALUES ($1,$2,$3,$4,$5,$6,$7)
				ON CONFLICT (user_id, tenant_id) DO UPDATE SET
					status      = EXCLUDED.status,
					ooo_from    = EXCLUDED.ooo_from,
					ooo_until   = EXCLUDED.ooo_until,
					delegate_id = EXCLUDED.delegate_id,
					note        = EXCLUDED.note
				WHERE user_availability.record_version = $8`
			args = append(args, *expectedVersion)
		} else {
			q = `INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until, delegate_id, note)
				VALUES ($1,$2,$3,$4,$5,$6,$7)
				ON CONFLICT (user_id, tenant_id) DO UPDATE SET
					status      = EXCLUDED.status,
					ooo_from    = EXCLUDED.ooo_from,
					ooo_until   = EXCLUDED.ooo_until,
					delegate_id = EXCLUDED.delegate_id,
					note        = EXCLUDED.note`
		}
		result, err := tx.Exec(ctx, q, args...)
		if err != nil {
			return err
		}
		if result.RowsAffected() == 0 && expectedVersion != nil {
			return domain.NewError(domain.ErrVersionConflict, "availability record_version mismatch")
		}
		return nil
	})
}

// ResetExpiredOOO is the legacy bulk-reset entry point. It commits all UPDATEs in
// a single non-transactional pass with no event emission, so callers must emit
// events separately — a crash between the two loses events. Prefer
// ResetExpiredOOOAtomic for the transactional-outbox contract (LLD §8.9).
//
// Kept only for compatibility with any caller that does not require atomic
// event emission (currently none in the codebase — SweepExpiredOOO uses the
// atomic variant).
func (r *AvailabilityRepository) ResetExpiredOOO(ctx context.Context) ([]*domain.Availability, error) {
	const q = `
		UPDATE user_availability
		SET status = 'available', ooo_from = NULL, ooo_until = NULL, delegate_id = NULL, note = ''
		WHERE status = 'ooo' AND ooo_until IS NOT NULL AND ooo_until < now()
		RETURNING user_id, tenant_id`

	scanRows := func(rows pgx.Rows) ([]*domain.Availability, error) {
		defer rows.Close()
		var result []*domain.Availability
		for rows.Next() {
			a := &domain.Availability{Status: domain.AvailabilityAvailable}
			if err := rows.Scan(&a.UserID, &a.TenantID); err != nil {
				return nil, err
			}
			result = append(result, a)
		}
		return result, rows.Err()
	}

	// Use the privileged system pool when available so the sweep can touch all
	// tenants' rows without being filtered by the per-tenant RLS policy.
	if r.sysPool != nil {
		var result []*domain.Availability
		err := withPool(ctx, r.sysPool, func(tx pgx.Tx) error {
			rows, err := tx.Query(ctx, q)
			if err != nil {
				return err
			}
			result, err = scanRows(rows)
			return err
		})
		return result, err
	}

	var result []*domain.Availability
	err := withPool(ctx, r.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return err
		}
		result, err = scanRows(rows)
		return err
	})
	return result, err
}

// ResetExpiredOOOAtomic implements LLD §8.9's transactional-outbox contract:
// for each expired OOO row it opens an independent transaction, conditionally
// UPDATEs the row, calls enqueueFn to enqueue the availability-changed event
// inside the same transaction, and commits atomically. A crash between UPDATE
// and event enqueue is impossible — either both persist or neither does.
//
// The candidate SELECT runs on the privileged sysPool (bypasses RLS so the
// cross-tenant sweep sees all expired rows). Per-row transactions also run on
// sysPool with the same rationale; RLS is not needed because the sweep is a
// system-level operation with no per-tenant identity in context.
//
// enqueueFn receives a ctx with the per-row tx attached via WithTx so
// EventPublisher.Enqueue can INSERT into outbox_events on the same
// transaction. If enqueueFn returns an error, the transaction rolls back —
// the row remains OOO and will be retried on the next sweep tick.
//
// Returns the number of successfully reset users and the first error encountered
// (either from the candidate query, an UPDATE, or an enqueueFn callback). One
// failing row does not abort processing of the remaining candidates.
func (r *AvailabilityRepository) ResetExpiredOOOAtomic(
	ctx context.Context,
	enqueueFn func(ctx context.Context, avail *domain.Availability) error,
) (int, error) {
	if r.sysPool == nil {
		return 0, errors.New("availability_repository: sysPool required for atomic OOO sweep")
	}

	const selectCandidates = `
		SELECT user_id, tenant_id
		FROM user_availability
		WHERE status = 'ooo' AND ooo_until IS NOT NULL AND ooo_until < now()`
	var candidates []candidatePair
	err := withPool(ctx, r.sysPool, func(tx pgx.Tx) error {
		var innerErr error
		candidates, innerErr = queryAndDrain(
			func() (scanRows, error) { return tx.Query(ctx, selectCandidates) },
			scanCandidatePairs,
		)
		return innerErr
	})
	if err != nil {
		return 0, err
	}

	// Per-row transaction: re-check expiry inside the UPDATE so a concurrent
	// user PUT that flips the row back to 'available' between the candidate
	// SELECT and the UPDATE does not double-emit an event. UPDATE ... RETURNING
	// with the same WHERE predicate as the SELECT is our compare-and-swap.
	const updateOne = `
		UPDATE user_availability
		SET status = 'available', ooo_from = NULL, ooo_until = NULL, delegate_id = NULL, note = ''
		WHERE user_id = $1 AND tenant_id = $2
		  AND status = 'ooo' AND ooo_until IS NOT NULL AND ooo_until < now()
		RETURNING user_id, tenant_id`

	runInTx := r.newRunInTxFn()
	adaptedEnqueue := func(ctx context.Context, _ resetOneRowTx, a *availabilityPayload) error {
		return enqueueFn(ctx, &domain.Availability{
			UserID: a.UserID, TenantID: a.TenantID,
			Status: domain.AvailabilityAvailable,
		})
	}
	var (
		count    int
		firstErr error
	)
	for _, c := range candidates {
		updated, txErr := resetOneExpiredRow(ctx, runInTx, updateOne, c, adaptedEnqueue)
		if txErr != nil && firstErr == nil {
			firstErr = txErr
		}
		if updated {
			count++
		}
	}
	return count, firstErr
}

// newRunInTxFn returns the per-row transaction runner used by
// ResetExpiredOOOAtomic. Extracted as a method so tests can exercise the
// failure branches without racing an in-flight pool close. The default
// closure routes through withPool and attaches the tx to ctx via WithTx so
// EventPublisher.Enqueue joins the same transaction.
func (r *AvailabilityRepository) newRunInTxFn() runInTxFunc {
	return func(ctx context.Context, fn func(context.Context, resetOneRowTx) error) error {
		return withPool(ctx, r.sysPool, func(tx pgx.Tx) error {
			return fn(WithTx(ctx, tx), &pgxTxWrapper{inner: tx})
		})
	}
}

// ActivatePendingOOOAtomic implements port.OOOActivator — the forward half
// of LLD §8.6a's OOO window management (cross-service future-OOO bug fix):
// for each row whose ooo_from has been reached but whose status is not yet
// 'ooo', it opens an independent transaction and either activates the
// window (status -> ooo) or, if ooo_until also already elapsed before the
// row was ever activated (e.g. a long service outage spanned the whole
// window), clears the stale scheduling fields back to their prior status
// instead of activating a window that has already closed. Either way it
// calls enqueueFn to enqueue the availability-changed event inside the same
// transaction and commits atomically — a crash between the UPDATE and the
// event enqueue is impossible.
//
// The candidate SELECT and each per-row transaction run on the privileged
// sysPool for the same cross-tenant reason as ResetExpiredOOOAtomic.
func (r *AvailabilityRepository) ActivatePendingOOOAtomic(
	ctx context.Context,
	enqueueFn func(ctx context.Context, avail *domain.Availability) error,
) (int, error) {
	if r.sysPool == nil {
		return 0, errors.New("availability_repository: sysPool required for atomic OOO activation sweep")
	}

	const selectCandidates = `
		SELECT user_id, tenant_id
		FROM user_availability
		WHERE status <> 'ooo' AND ooo_from IS NOT NULL AND ooo_from <= now()`
	var candidates []candidatePair
	err := withPool(ctx, r.sysPool, func(tx pgx.Tx) error {
		var innerErr error
		candidates, innerErr = queryAndDrain(
			func() (scanRows, error) { return tx.Query(ctx, selectCandidates) },
			scanCandidatePairs,
		)
		return innerErr
	})
	if err != nil {
		return 0, err
	}

	// Re-check both conditions inside the UPDATE so a concurrent user PUT
	// between the candidate SELECT and this UPDATE cannot double-activate or
	// clear a row the caller has since changed. Two outcomes, both covered
	// by the same statement:
	//   - ooo_until still in the future (or unset): activate -> status='ooo',
	//     window fields untouched.
	//   - ooo_until has also already elapsed: the window was never activated
	//     in time -- clear the stale scheduling fields and leave status as
	//     it already is, rather than activating a window that has already
	//     closed.
	//   - no ooo_until at all (a half window stored before SetAvailability
	//     required one): cleared like an elapsed window. Activating it would
	//     violate chk_ooo_window (status=ooo needs ooo_until), fail on every
	//     tick, and back the whole sweep off for every tenant.
	const updateOne = `
		UPDATE user_availability
		SET status = CASE WHEN ooo_until > now() THEN 'ooo' ELSE status END,
		    ooo_from = CASE WHEN ooo_until IS NULL OR ooo_until <= now() THEN NULL ELSE ooo_from END,
		    ooo_until = CASE WHEN ooo_until IS NULL OR ooo_until <= now() THEN NULL ELSE ooo_until END,
		    delegate_id = CASE WHEN ooo_until IS NULL OR ooo_until <= now() THEN NULL ELSE delegate_id END,
		    note = CASE WHEN ooo_until IS NULL OR ooo_until <= now() THEN '' ELSE note END
		WHERE user_id = $1 AND tenant_id = $2
		  AND status <> 'ooo' AND ooo_from IS NOT NULL AND ooo_from <= now()
		RETURNING user_id, tenant_id, status, ooo_from, ooo_until, delegate_id, note`

	runInTx := r.newRunInTxFn()
	adaptedEnqueue := func(ctx context.Context, _ resetOneRowTx, a *activationPayload) error {
		return enqueueFn(ctx, &domain.Availability{
			UserID: a.UserID, TenantID: a.TenantID, Status: a.Status,
			OOOFrom: a.OOOFrom, OOOUntil: a.OOOUntil, DelegateID: a.DelegateID, Note: a.Note,
		})
	}
	var (
		count    int
		firstErr error
	)
	for _, c := range candidates {
		activated, txErr := activateOnePendingRow(ctx, runInTx, updateOne, c, adaptedEnqueue)
		if txErr != nil && firstErr == nil {
			firstErr = txErr
		}
		if activated {
			count++
		}
	}
	return count, firstErr
}

// pgxTxWrapper adapts pgx.Tx to the resetOneRowTx interface (just
// QueryRow) — the rest of pgx.Tx is accessible via .inner for callers that
// need to reach through (e.g., the enqueueFn callback which speaks the full
// pgx.Tx interface).
type pgxTxWrapper struct{ inner pgx.Tx }

func (w *pgxTxWrapper) QueryRow(ctx context.Context, sql string, args ...any) resetOneRow {
	return w.inner.QueryRow(ctx, sql, args...)
}

// ClearInboundDelegates clears every delegate_id pointer that targets
// targetUserID within tenantID and returns the affected delegators' actual,
// post-clear availability rows (status/ooo_from/ooo_until/note as they
// already stood — clearing the delegate pointer does not itself change the
// delegator's own status) so the caller (§8.7 / §8.8.16) can emit an
// accurate UserAvailabilityChanged per delegator instead of a synthetic
// "available" one (Bug 2), and invalidate their caches. The write uses the
// current tenant's RLS context — the sweep runs on the caller's connection,
// so tenant scoping is enforced by the policy in addition to the WHERE
// clause.
func (r *AvailabilityRepository) ClearInboundDelegates(ctx context.Context, tenantID, targetUserID uuid.UUID) ([]*domain.Availability, error) {
	var affected []*domain.Availability
	err := withPool(ctx, r.pool, func(tx pgx.Tx) error {
		var innerErr error
		affected, innerErr = queryAndDrain(
			func() (scanRows, error) {
				return tx.Query(ctx, `
					UPDATE user_availability
					SET delegate_id = NULL
					WHERE tenant_id = $1 AND delegate_id = $2
					RETURNING user_id, status, ooo_from, ooo_until, note`,
					tenantID, targetUserID,
				)
			},
			scanClearedDelegateRows(tenantID),
		)
		return innerErr
	})
	return affected, err
}
