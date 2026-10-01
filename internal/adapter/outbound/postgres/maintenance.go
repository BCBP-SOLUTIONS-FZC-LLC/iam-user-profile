package postgres

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/jackc/pgx/v5"
)

// DefaultHousekeepingBatchLimit bounds each DELETE so a large backlog of
// expired processed_events / rls_violation_log rows cannot hold a lock for
// the full table scan — matching iam-org-membership's batched prune.
const DefaultHousekeepingBatchLimit = 1000

// MaintenanceSweeper manages two housekeeping concerns that are NOT owned by
// platform-events:
//
//  1. processed_events — the local consumer dedup ledger. platform-events has
//     no dedup-table API; per its doc pattern, consumers own the Envelope.ID +
//     INSERT ON CONFLICT DO NOTHING table and its lifecycle entirely.
//     CleanOldRows/pruneProcessedEvents handles this table exclusively.
//
//  2. rls_violation_log — a local audit log for row-level-security violations,
//     not part of any platform library.
//
// NOTE: outbox_events (the transactional outbox) is NOT touched here. It is
// owned and pruned by platform-events' outbox.Runner.PrunePublished, called
// from runMaintenanceSweep in cmd/server/main.go.
//
// pool    — app pool for housekeeping (processed_events + rls_violation_log are
//
//	non-tenant tables so RLS is irrelevant).
//
// sysPool — optional BYPASSRLS *pgcommon.Pool for gauge exports that read
//
//	tenant tables (e.g. iam_user_profile_provisional_users_stale).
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
// and returns the number of rows deleted from each table. Deletes run in
// batches of DefaultHousekeepingBatchLimit (org-membership PE-1 pattern) so
// a large backlog cannot hold locks for an unbounded DELETE.
func (s *MaintenanceSweeper) CleanOldRows(ctx context.Context, processedEventsTTL, rlsLogTTL time.Duration) (peDel, rlsDel int64, err error) {
	now := time.Now().UTC()
	peCutoff := now.Add(-processedEventsTTL)
	rlsCutoff := now.Add(-rlsLogTTL)

	peDel, err = s.pruneProcessedEvents(ctx, peCutoff, DefaultHousekeepingBatchLimit)
	if err != nil {
		return peDel, 0, err
	}
	rlsDel, err = s.pruneRLSViolationLog(ctx, rlsCutoff, DefaultHousekeepingBatchLimit)
	return peDel, rlsDel, err
}

// pruneProcessedEvents deletes expired processed_events rows in LIMIT batches
// until a short batch is returned (matching iam-org-membership PruneProcessedEvents).
// processed_events is the local SQS consumer dedup ledger — NOT the platform-events
// outbox. outbox_events pruning is handled by outbox.Runner.PrunePublished.
func (s *MaintenanceSweeper) pruneProcessedEvents(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	var total int64
	for {
		var batch int64
		err := withPool(ctx, s.pool, func(tx pgx.Tx) error {
			tag, e := tx.Exec(ctx, `
				DELETE FROM processed_events
				WHERE (event_id, consumer) IN (
					SELECT event_id, consumer FROM processed_events
					WHERE processed_at < $1
					LIMIT $2
				)`, cutoff, limit)
			if e != nil {
				return e
			}
			batch = tag.RowsAffected()
			return nil
		})
		if err != nil {
			return total, err
		}
		total += batch
		if batch < int64(limit) {
			return total, nil
		}
	}
}

func (s *MaintenanceSweeper) pruneRLSViolationLog(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	var total int64
	for {
		var batch int64
		err := withPool(ctx, s.pool, func(tx pgx.Tx) error {
			tag, e := tx.Exec(ctx, `
				DELETE FROM rls_violation_log
				WHERE id IN (
					SELECT id FROM rls_violation_log
					WHERE occurred_at < $1
					LIMIT $2
				)`, cutoff, limit)
			if e != nil {
				return e
			}
			batch = tag.RowsAffected()
			return nil
		})
		if err != nil {
			return total, err
		}
		total += batch
		if batch < int64(limit) {
			return total, nil
		}
	}
}

// CountProvisionalStale returns the number of provisional users whose
// creation is older than the given cutoff. Populates iam_user_profile_provisional_users_stale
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
// so the caller can update the iam_rls_violations_total counter (Tier 2, shared across IAM services) without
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
