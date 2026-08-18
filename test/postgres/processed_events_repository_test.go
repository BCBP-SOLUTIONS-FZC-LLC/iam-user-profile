//go:build integration

package postgres_test

import (
	"context"
	"testing"

	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProcessedEventsRepository_IsProcessed_MarkProcessed_Roundtrip(t *testing.T) {
	pool, _ := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewProcessedEventsRepository(pool)

	eventID := uuid.New()

	processed, err := repo.IsProcessed(ctx, eventID)
	require.NoError(t, err)
	assert.False(t, processed, "unseen event id must not be reported as processed")

	require.NoError(t, repo.MarkProcessed(ctx, eventID))

	processed, err = repo.IsProcessed(ctx, eventID)
	require.NoError(t, err)
	assert.True(t, processed, "event id must be reported as processed after MarkProcessed")
}

func TestProcessedEventsRepository_MarkProcessed_IsIdempotent(t *testing.T) {
	pool, _ := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewProcessedEventsRepository(pool)

	eventID := uuid.New()

	require.NoError(t, repo.MarkProcessed(ctx, eventID))
	// A second call for the same event id must not error (ON CONFLICT DO NOTHING).
	require.NoError(t, repo.MarkProcessed(ctx, eventID))

	processed, err := repo.IsProcessed(ctx, eventID)
	require.NoError(t, err)
	assert.True(t, processed)
}

func TestProcessedEventsRepository_DifferentEventIDs_AreIndependent(t *testing.T) {
	pool, _ := setupTestDB(t)
	ctx := context.Background()
	repo := pgadapter.NewProcessedEventsRepository(pool)

	seen, unseen := uuid.New(), uuid.New()
	require.NoError(t, repo.MarkProcessed(ctx, seen))

	processed, err := repo.IsProcessed(ctx, unseen)
	require.NoError(t, err)
	assert.False(t, processed, "marking one event id must not affect another")
}
