package postgres

import (
	"context"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
	"github.com/jackc/pgx/v5"
)

// MaintenanceSweeper deletes old rows from unbounded housekeeping tables.
// These tables have no tenant partitioning — they are cluster-wide system tables.
type MaintenanceSweeper struct {
	pool *pgcommon.Pool
}

func NewMaintenanceSweeper(pool *pgcommon.Pool) *MaintenanceSweeper {
	return &MaintenanceSweeper{pool: pool}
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

		tag, e = tx.Exec(ctx, `DELETE FROM rls_violation_log WHERE logged_at < $1`, now.Add(-rlsLogTTL))
		if e != nil {
			return e
		}
		rlsDel = tag.RowsAffected()
		return nil
	})
	return peDel, rlsDel, err
}
