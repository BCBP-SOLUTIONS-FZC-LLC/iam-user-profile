//go:build integration

package integration_test

import (
	"context"
	"testing"
	"time"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var errRollback = domain.ErrRateLimited // any non-nil sentinel to trigger transaction rollback

func TestOutboxPublisher_Enqueue_WritesRow(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	// Seed a user so we have a valid tenant+user for the event.
	tenantID, userID := uuid.New(), uuid.New()
	now := time.Now().UTC()
	_, err := rawPool.Exec(ctx, `
		INSERT INTO users (id, tenant_id, email, status, record_version, created_at, updated_at)
		VALUES ($1, $2, $3, 'active', 1, $4, $4)`,
		userID, tenantID, "outbox@example.com", now,
	)
	require.NoError(t, err)

	pub := pgadapter.NewOutboxPublisher("iam-user-profile")
	evt := &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserProvisioned,
		TenantID:   tenantID,
		UserID:     userID,
		OccurredAt: now,
		Payload:    domain.UserProvisionedPayload{UserID: userID, TenantID: tenantID, Email: "outbox@example.com"},
	}

	// Enqueue inside a transaction.
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	err = pool.WithTx(appCtx, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		return pub.Enqueue(ctx, tx, evt)
	})
	require.NoError(t, err)

	// Verify the outbox_events row was written (superuser rawPool can read it).
	var count int
	err = rawPool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE event_type = $1`, domain.EventUserProvisioned).Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 1, count, "outbox row must be persisted in the same transaction")
}

func TestOutboxPublisher_Enqueue_RollsBackWithTx(t *testing.T) {
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	pub := pgadapter.NewOutboxPublisher("iam-user-profile")
	evt := &domain.DomainEvent{
		ID:       uuid.New().String(),
		Type:     domain.EventUserUpdated,
		TenantID: tenantID,
		UserID:   userID,
		Payload:  domain.UserUpdatedPayload{UserID: userID, TenantID: tenantID},
	}

	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))
	_ = pool.WithTx(appCtx, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		_ = pub.Enqueue(ctx, tx, evt)
		return errRollback // rollback the whole tx
	})

	var count int
	err := rawPool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events`).Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 0, count, "outbox row must not persist when transaction is rolled back")
}

// ── ResetExpiredOOO: fallback path (no sysPool) ───────────────────────────────

func TestAvailabilityRepository_ResetExpiredOOO_FallbackPath_ReturnsZero(t *testing.T) {
	// Without sysPool, the app pool is used with no GUC → RLS sees 0 rows.
	// This covers the fallback branch in ResetExpiredOOO.
	ctx := context.Background()
	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	tenantID, userID := uuid.New(), uuid.New()
	seedUserForAvail(ctx, t, rawPool, tenantID, userID)
	past := time.Now().UTC().Add(-1 * time.Hour)
	_, err := rawPool.Exec(ctx, `
		INSERT INTO user_availability (user_id, tenant_id, status, ooo_from, ooo_until)
		VALUES ($1, $2, 'ooo', $3, $4)`,
		userID, tenantID, past.Add(-24*time.Hour), past)
	require.NoError(t, err)

	// No sysPool — fallback to app pool; RLS filters → 0 rows updated.
	repo := pgadapter.NewAvailabilityRepository(pool)
	n, err := repo.ResetExpiredOOO(ctx) // ctx has no GUC
	require.NoError(t, err)
	assert.Equal(t, int64(0), n, "without sysPool RLS filters all rows; 0 rows updated")
}

