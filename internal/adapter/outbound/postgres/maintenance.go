package postgres

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
	"github.com/jackc/pgx/v5"
)

// MaintenanceSweeper deletes old rows from unbounded housekeeping tables and
// exports cluster-wide compliance metrics. Both operations run cross-tenant.
//
// pool     — plain app pool for housekeeping (processed_events, rls_violation_log
//
//	are non-tenant tables so RLS is irrelevant here).
//
// sysPool  — optional BYPASSRLS *pgcommon.Pool (no GUCProvider, so it sees
//
//	across every tenant) for gauge exports that read tenant tables (e.g.
//	iam_provisional_users_stale). Falls back to pool when unset.
type MaintenanceSweeper struct {
	pool    *pgcommon.Pool
	sysPool *pgcommon.Pool
}

func NewMaintenanceSweeper(pool *pgcommon.Pool) *MaintenanceSweeper {
	return &MaintenanceSweeper{pool: pool}
}

// WithSysPool attaches a BYPASSRLS pool used for cross-tenant compliance
// gauges. Nil clears it.
func (s *MaintenanceSweeper) WithSysPool(sysPool *pgcommon.Pool) *MaintenanceSweeper {
	s.sysPool = sysPool
	return s
}

// CleanOldRows removes rows older than the given TTLs from housekeeping tables
// and returns the number of rows deleted from each table.
func (s *MaintenanceSweeper) CleanOldRows(ctx context.Context, processedEventsTTL, rlsLogTTL time.Duration) (peDel, rlsDel int64, err error) {
	err = withPool(ctx, s.pool, func(tx pgx.Tx) error {
		now := time.Now().UTC()

		tag, e := tx.Exec(ctx, `DELETE FROM processed_events WHERE processed_at < $1`, now.Add(-processedEventsTTL))
		if e != nil {
			return e
		}
		peDel = tag.RowsAffected()

		tag, e = tx.Exec(ctx, `DELETE FROM rls_violation_log WHERE occurred_at < $1`, now.Add(-rlsLogTTL))
		if e != nil {
			return e
		}
		rlsDel = tag.RowsAffected()
		return nil
	})
	return peDel, rlsDel, err
}

// CountProvisionalStale returns the number of provisional users whose
// creation is older than the given cutoff. Populates iam_provisional_users_stale
// per LLD §11.2 J3 — used by the operator alert
// `IAMUserProfileProvisionalUsersStale`, which fires when this metric is
// non-zero for 15+ minutes. Runs cross-tenant with BYPASSRLS by relying on
// the sysPool caller (no GUCs set); safe because it only reads a scalar count.
func (s *MaintenanceSweeper) CountProvisionalStale(ctx context.Context, olderThan time.Duration) (int64, error) {
	// Cross-tenant scalar — needs BYPASSRLS to see every tenant's provisional
	// rows. Prefer sysPool; app pool would zero out under RLS.
	if s.sysPool != nil {
		var count int64
		err := withPool(ctx, s.sysPool, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, `
				SELECT COUNT(*)::bigint
				FROM users
				WHERE provisional = true
				  AND deleted_at IS NULL
				  AND created_at < $1`,
				time.Now().UTC().Add(-olderThan),
			).Scan(&count)
		})
		return count, err
	}
	var count int64
	err := withPool(ctx, s.pool, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `
			SELECT COUNT(*)::bigint
			FROM users
			WHERE provisional = true
			  AND deleted_at IS NULL
			  AND created_at < $1`,
			time.Now().UTC().Add(-olderThan),
		).Scan(&count)
	})
	return count, err
}

// RLSViolationCounts returns violation-count-by-type over the given window,
// so the caller can update the iam_rls_violations_total counter without
// exposing the underlying audit table (LLD §11.2). Called every ~5m by the
// server's background loop.
func (s *MaintenanceSweeper) RLSViolationCounts(ctx context.Context, window time.Duration) (map[string]int64, error) {
	var counts map[string]int64
	err := withPool(ctx, s.pool, func(tx pgx.Tx) error {
		var innerErr error
		counts, innerErr = queryAndDrain(
			func() (scanRows, error) {
				return tx.Query(ctx, `
					SELECT violation_type, COUNT(*)
					FROM rls_violation_log
					WHERE occurred_at >= $1
					GROUP BY violation_type`,
					time.Now().UTC().Add(-window),
				)
			},
			scanViolationCountRows,
		)
		return innerErr
	})
	if counts == nil {
		counts = make(map[string]int64)
	}
	return counts, err
}
