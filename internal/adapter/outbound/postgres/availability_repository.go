package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type AvailabilityRepository struct {
	pool    *pgcommon.Pool
	sysPool *pgxpool.Pool // privileged pool for cross-tenant sweep (bypasses RLS); optional
}

func NewAvailabilityRepository(pool *pgcommon.Pool) *AvailabilityRepository {
	return &AvailabilityRepository{pool: pool}
}

// NewAvailabilityRepositoryWithSysPool attaches a privileged pgxpool connection used
// exclusively by ResetExpiredOOO so the sweep can UPDATE across all tenants without
// being filtered by the per-tenant RLS policy.
func NewAvailabilityRepositoryWithSysPool(pool *pgcommon.Pool, sysPool *pgxpool.Pool) *AvailabilityRepository {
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
		if errors.Is(err, pgx.ErrNoRows) {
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
		rows, err := r.sysPool.Query(ctx, q)
		if err != nil {
			return nil, err
		}
		return scanRows(rows)
	}

	var result []*domain.Availability
	err := r.pool.WithTx(ctx, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, q)
		if err != nil {
			return err
		}
		result, err = scanRows(rows)
		return err
	})
	return result, err
}
