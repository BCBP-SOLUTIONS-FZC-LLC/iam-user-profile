//go:build integration

package postgres_test

import (
	"context"
	"testing"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProcessedEventsRepository_IsProcessed_MarkProcessed_Roundtrip(t *testing.T) {
	pool, _ := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewProcessedEventsRepository(pool)
	consumer := domain.ConsumerTenantLifecycle

	eventID := uuid.New().String()

	processed, err := repo.IsProcessed(ctx, consumer, eventID)
	require.NoError(t, err)
	assert.False(t, processed, "unseen event id must not be reported as processed")

	require.NoError(t, repo.MarkProcessed(ctx, consumer, eventID))

	processed, err = repo.IsProcessed(ctx, consumer, eventID)
	require.NoError(t, err)
	assert.True(t, processed, "event id must be reported as processed after MarkProcessed")
}

func TestProcessedEventsRepository_MarkProcessed_IsIdempotent(t *testing.T) {
	pool, _ := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewProcessedEventsRepository(pool)
	consumer := domain.ConsumerTenantLifecycle

	eventID := uuid.New().String()

	require.NoError(t, repo.MarkProcessed(ctx, consumer, eventID))
	require.NoError(t, repo.MarkProcessed(ctx, consumer, eventID))

	processed, err := repo.IsProcessed(ctx, consumer, eventID)
	require.NoError(t, err)
	assert.True(t, processed)
}

func TestProcessedEventsRepository_DifferentEventIDs_AreIndependent(t *testing.T) {
	pool, _ := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewProcessedEventsRepository(pool)
	consumer := domain.ConsumerTenantLifecycle

	seen, unseen := uuid.New().String(), uuid.New().String()
	require.NoError(t, repo.MarkProcessed(ctx, consumer, seen))

	processed, err := repo.IsProcessed(ctx, consumer, unseen)
	require.NoError(t, err)
	assert.False(t, processed, "marking one event id must not affect another")
}

func TestDefaultProcessedEventsConsumer(t *testing.T) {
	assert.Equal(t, domain.ConsumerTenantLifecycle, pgadapter.DefaultProcessedEventsConsumer())
}

// Cancelled context makes every pgx query error before it reaches the wire —
// exercises the `if err != nil { ... }` wrap branches without a mock driver,
// same technique as TestPostgres_CancelledCtx_QueryErrors in repository_test.go.
func TestProcessedEventsRepository_CancelledCtx_QueryErrors(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	repo := pgadapter.NewProcessedEventsRepository(pool)
	consumer := domain.ConsumerTenantLifecycle

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	t.Run("IsProcessed", func(t *testing.T) {
		_, err := repo.IsProcessed(cancelledCtx, consumer, uuid.New().String())
		require.Error(t, err)
	})

	t.Run("MarkProcessedInTx", func(t *testing.T) {
		// MarkProcessedInTx takes an already-open tx directly (it does not
		// call withPool itself), so a cancelled context has to be handed
		// to Exec on a live tx to force the wrap-error branch — open the
		// tx with a live context, then pass the cancelled one to Exec.
		err := rawPool.WithTx(context.Background(), func(_ context.Context, tx pgx.Tx) error {
			return repo.MarkProcessedInTx(cancelledCtx, tx, consumer, uuid.New().String())
		})
		require.Error(t, err)
	})
}
