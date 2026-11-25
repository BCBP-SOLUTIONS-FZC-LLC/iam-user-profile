package postgres

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
)

// DefaultHousekeepingBatchLimit bounds each DELETE so a large backlog of
// expired rls_violation_log rows cannot hold a lock for the full table scan —
// matching iam-org-membership's batched prune.
const DefaultHousekeepingBatchLimit = 1000

// MaintenanceSweeper manages housekeeping that no platform library owns:
// rls_violation_log, a local audit log for row-level-security violations.
//
// NOTE: outbox_events (the transactional outbox) and processed_events (the
// consumer dedup ledger) are NOT touched here. They are owned and pruned by
// platform-events — outbox.Runner.PrunePublished and inbox.Store.Prune —
// called from runMaintenanceSweep in cmd/server/main.go.
//
// pool    — app pool for housekeeping (rls_violation_log is a non-tenant
//
//	table so RLS is irrelevant).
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

// CleanOldRows removes rls_violation_log rows older than rlsLogTTL and
// returns the number deleted. Deletes run in batches of
// DefaultHousekeepingBatchLimit so a large backlog cannot hold locks for an
// unbounded DELETE.
func (s *MaintenanceSweeper) CleanOldRows(ctx context.Context, rlsLogTTL time.Duration) (int64, error) {
	return s.pruneRLSViolationLog(ctx, time.Now().UTC().Add(-rlsLogTTL), DefaultHousekeepingBatchLimit)
}

func (s *MaintenanceSweeper) pruneRLSViolationLog(ctx context.Context, cutoff time.Time, limit int) (int64, error) {
	var total int64
	for {
		var batch int64
		err := withPool(ctx, s.pool, func(tx pgcommon.Tx) error {
			tag, e := tx.Exec(ctx, `
				DELETE FROM rls_violation_log
				WHERE id IN (
					SELECT id FROM rls_violation_log
					WHERE occurred_at < $1
					  -- Not-yet-exported rows get a week's grace: an exporter
					  -- outage longer than the retention would otherwise
					  -- delete violations before they ever reach the counter.
					  -- $1::timestamptz: in PgBouncer (simple protocol) mode the
					  -- cutoff arrives as a text literal, which "literal - interval"
					  -- would otherwise parse as an interval (SQLSTATE 22007).
					  AND (exported_at IS NOT NULL OR occurred_at < $1::timestamptz - interval '7 days')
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
		err := withPool(ctx, s.sysPool, func(tx pgcommon.Tx) error {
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
	err := withPool(ctx, s.pool, func(tx pgcommon.Tx) error {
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

// DefaultRLSViolationClaimLimit bounds each claim batch of
// ClaimRLSViolations so one burst of violations cannot hold row locks for an
// unbounded UPDATE.
const DefaultRLSViolationClaimLimit = 5000

// ClaimRLSViolations marks every not-yet-exported rls_violation_log row as
// exported and returns how many it claimed, by violation_type, so the caller
// can add them to iam_rls_violations_total (Tier 2, shared across IAM
// services) without exposing the audit table (LLD §11.2).
//
// Each row is counted exactly once across all replicas: rows are claimed with
// FOR UPDATE SKIP LOCKED and stamped exported_at in the same statement, so two
// replicas exporting concurrently split the rows between them and sum() over
// pods is the true count. (The previous "rows in the last 5 minutes" query
// had every replica report the same rows.) Batches of limit rows are claimed,
// each in its own transaction, until a batch comes back short. On error the
// counts claimed by already-committed batches are still returned.
//
// Prefers the BYPASSRLS sysPool (the migrator role owns the table); falls back
// to the app pool, which then needs UPDATE on rls_violation_log.
func (s *MaintenanceSweeper) ClaimRLSViolations(ctx context.Context, limit int) (map[string]int64, error) {
	if limit <= 0 {
		limit = DefaultRLSViolationClaimLimit
	}
	pool := s.pool
	if s.sysPool != nil {
		pool = s.sysPool
	}
	total := make(map[string]int64)
	for {
		var batch map[string]int64
		err := withPool(ctx, pool, func(tx pgcommon.Tx) error {
			var innerErr error
			batch, innerErr = queryAndDrain(
				func() (scanRows, error) {
					return tx.Query(ctx, `
						WITH claimed AS (
							UPDATE rls_violation_log l
							SET    exported_at = now()
							WHERE  l.id IN (
								SELECT id FROM rls_violation_log
								WHERE  exported_at IS NULL
								ORDER  BY id
								LIMIT  $1
								FOR UPDATE SKIP LOCKED
							)
							RETURNING l.violation_type
						)
						SELECT violation_type, COUNT(*) FROM claimed GROUP BY violation_type`,
						limit,
					)
				},
				scanViolationCountRows,
			)
			return innerErr
		})
		if err != nil {
			return total, err
		}
		var n int64
		for vType, c := range batch {
			total[vType] += c
			n += c
		}
		if n < int64(limit) {
			return total, nil
		}
	}
}
