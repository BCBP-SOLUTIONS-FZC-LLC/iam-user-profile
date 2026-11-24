//go:build integration

package postgres_test

// Integration tests for AvailabilityRepository.ActivatePendingOOOAtomic —
// the forward-sweep half of the cross-service future-OOO bug fix (LLD
// §8.6a), counterpart to repository_test.go's ResetExpiredOOOAtomic
// coverage. Mirrors that file's setup/assertion style exactly.

import (
	"context"
	"fmt"
	"testing"
	"time"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAvailabilityRepository_ActivatePendingOOOAtomic_NoSysPool_ReturnsError(t *testing.T) {
	pool, _ := setupTestDB(t)
	ctx := context.Background()

	availRepo := pgadapter.NewAvailabilityRepository(pool)
	count, err := availRepo.ActivatePendingOOOAtomic(ctx, func(context.Context, *domain.Availability) error {
		return nil
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sysPool required")
	assert.Equal(t, 0, count)
}

func TestAvailabilityRepository_ActivatePendingOOOAtomic_ActivatesReachedWindow(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, context.Background(), rawPool))

	tenantID := uuid.New()
	dueUser := uuid.New()
	notYetUser := uuid.New()
	now := time.Now().UTC()

	for _, u := range []uuid.UUID{dueUser, notYetUser} {
		_, err := rawPool.Exec(ctx, `
			INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
			VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
			u, tenantID, fmt.Sprintf("u-%s@example.com", u), now,
		)
		require.NoError(t, err)
	}
	// dueUser: ooo_from = 1 minute ago, ooo_until = 1 hour from now, status
	// still 'available' (never activated) — sweep-eligible.
	_, err := rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
		VALUES ($1, $2, 'available', $3, $4)`,
		dueUser, tenantID, now.Add(-1*time.Minute), now.Add(1*time.Hour),
	)
	require.NoError(t, err)
	// notYetUser: ooo_from = 1 hour in the future — not yet due, must be skipped.
	_, err = rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
		VALUES ($1, $2, 'available', $3, $4)`,
		notYetUser, tenantID, now.Add(1*time.Hour), now.Add(2*time.Hour),
	)
	require.NoError(t, err)

	var enqueued []uuid.UUID
	count, err := availRepo.ActivatePendingOOOAtomic(ctx,
		func(_ context.Context, a *domain.Availability) error {
			enqueued = append(enqueued, a.UserID)
			assert.Equal(t, domain.AvailabilityOOO, a.Status, "activated row's reported status must be ooo")
			return nil
		})
	require.NoError(t, err)
	assert.Equal(t, 1, count, "only the due row activates")
	assert.Equal(t, []uuid.UUID{dueUser}, enqueued)

	var dueStatus string
	var dueFrom, dueUntil *time.Time
	err = rawPool.QueryRow(ctx, `SELECT status, ooo_from, ooo_until FROM user_availability WHERE user_id = $1`,
		dueUser).Scan(&dueStatus, &dueFrom, &dueUntil)
	require.NoError(t, err)
	assert.Equal(t, "ooo", dueStatus, "due row must be activated")
	require.NotNil(t, dueFrom)
	require.NotNil(t, dueUntil)

	var notYetStatus string
	err = rawPool.QueryRow(ctx, `SELECT status FROM user_availability WHERE user_id = $1`,
		notYetUser).Scan(&notYetStatus)
	require.NoError(t, err)
	assert.Equal(t, "available", notYetStatus, "not-yet-due row must be left untouched")
}

func TestAvailabilityRepository_ActivatePendingOOOAtomic_MissedWindow_ClearsInsteadOfActivating(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, context.Background(), rawPool))

	tenantID := uuid.New()
	missedUser := uuid.New()
	now := time.Now().UTC()

	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		missedUser, tenantID, fmt.Sprintf("u-%s@example.com", missedUser), now,
	)
	require.NoError(t, err)
	// Both ooo_from and ooo_until are already in the past, and status was
	// never flipped to 'ooo' (simulates a long outage spanning the whole
	// scheduled window) — must clear, not activate a window that's closed.
	delegateUserID := uuid.New()
	_, err = rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		delegateUserID, tenantID, fmt.Sprintf("d-%s@example.com", delegateUserID), now,
	)
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until, delegate_user_id, note)
		VALUES ($1, $2, 'busy', $3, $4, $5, 'missed window')`,
		missedUser, tenantID, now.Add(-48*time.Hour), now.Add(-1*time.Hour), delegateUserID,
	)
	require.NoError(t, err)

	var enqueued []uuid.UUID
	count, err := availRepo.ActivatePendingOOOAtomic(ctx,
		func(_ context.Context, a *domain.Availability) error {
			enqueued = append(enqueued, a.UserID)
			assert.Equal(t, domain.AvailabilityBusy, a.Status,
				"missed-window row's reported status must be its prior status, not ooo")
			return nil
		})
	require.NoError(t, err)
	assert.Equal(t, 1, count)
	assert.Equal(t, []uuid.UUID{missedUser}, enqueued)

	var status, note string
	var from, until *time.Time
	var delegate *uuid.UUID
	err = rawPool.QueryRow(ctx,
		`SELECT status, ooo_from, ooo_until, delegate_user_id, note FROM user_availability WHERE user_id = $1`,
		missedUser).Scan(&status, &from, &until, &delegate, &note)
	require.NoError(t, err)
	assert.Equal(t, "busy", status, "prior status must be preserved, not forced to available or ooo")
	assert.Nil(t, from, "stale ooo_from must be cleared")
	assert.Nil(t, until, "stale ooo_until must be cleared")
	assert.Nil(t, delegate, "stale delegate_user_id must be cleared")
	assert.Empty(t, note, "stale note must be cleared")
}

func TestAvailabilityRepository_ActivatePendingOOOAtomic_EnqueueError_RowUnchanged(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, context.Background(), rawPool))

	tenantID, userID := uuid.New(), uuid.New()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, fmt.Sprintf("e-%s@example.com", userID), now,
	)
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
		VALUES ($1, $2, 'available', $3, $4)`,
		userID, tenantID, now.Add(-1*time.Minute), now.Add(1*time.Hour),
	)
	require.NoError(t, err)

	enqErr := fmt.Errorf("outbox insert failed")
	count, sweepErr := availRepo.ActivatePendingOOOAtomic(ctx, func(context.Context, *domain.Availability) error {
		return enqErr
	})
	require.Error(t, sweepErr)
	assert.ErrorIs(t, sweepErr, enqErr)
	assert.Equal(t, 0, count, "no rows should be counted when enqueue fails")

	var status string
	err = rawPool.QueryRow(ctx, `SELECT status FROM user_availability WHERE user_id = $1`, userID).Scan(&status)
	require.NoError(t, err)
	assert.Equal(t, "available", status, "rolled-back row must not have activated")
}

func TestAvailabilityRepository_ActivatePendingOOOAtomic_CancelledCtx_Errors(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, context.Background(), rawPool))

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := availRepo.ActivatePendingOOOAtomic(cancelledCtx, func(context.Context, *domain.Availability) error {
		return nil
	})
	require.Error(t, err)
}

func TestAvailabilityRepository_ActivatePendingOOOAtomic_NoCandidates(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPoolFrom(t, context.Background(), rawPool))

	count, err := availRepo.ActivatePendingOOOAtomic(ctx, func(context.Context, *domain.Availability) error {
		t.Fatal("enqueue must not fire when there are no candidates")
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, 0, count)
}
