//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
)

// The consumer dedup ledger is platform-events' inbox.Store over this
// service's own processed_events table (migration 000001). These tests run
// the library against the real migrated schema and the app role's grants.

func TestInboxStore_IsProcessed_MarkProcessed_Roundtrip(t *testing.T) {
	pool, _ := setupTestDB(t)
	ctx := context.Background()
	store, err := inbox.NewStore(pool, string(domain.ConsumerTenantLifecycle))
	require.NoError(t, err)

	eventID := uuid.New()
	processed, err := store.IsProcessed(ctx, eventID)
	require.NoError(t, err)
	assert.False(t, processed, "unseen event id must not be reported as processed")

	require.NoError(t, store.MarkProcessed(ctx, eventID))
	require.NoError(t, store.MarkProcessed(ctx, eventID), "recording an id twice is a no-op")

	processed, err = store.IsProcessed(ctx, eventID)
	require.NoError(t, err)
	assert.True(t, processed)
}

func TestInboxStore_ConsumersDedupIndependently(t *testing.T) {
	pool, _ := setupTestDB(t)
	ctx := context.Background()
	tenant, err := inbox.NewStore(pool, string(domain.ConsumerTenantLifecycle))
	require.NoError(t, err)
	delegation, err := inbox.NewStore(pool, string(domain.ConsumerDelegationEvents))
	require.NoError(t, err)

	eventID := uuid.New()
	require.NoError(t, tenant.MarkProcessed(ctx, eventID))

	processed, err := delegation.IsProcessed(ctx, eventID)
	require.NoError(t, err)
	assert.False(t, processed, "the same event id is independent per consumer")
}

func TestInboxHandler_SkipsDuplicateDelivery(t *testing.T) {
	pool, _ := setupTestDB(t)
	ctx := context.Background()
	store, err := inbox.NewStore(pool, string(domain.ConsumerDelegationEvents))
	require.NoError(t, err)

	calls := 0
	h := inbox.Handler(store, func(context.Context, events.Envelope[json.RawMessage]) error {
		calls++
		return nil
	})
	env := events.Envelope[json.RawMessage]{ID: uuid.New().String(), Type: "DelegationEnded"}

	require.NoError(t, h(ctx, env))
	require.NoError(t, h(ctx, env))
	assert.Equal(t, 1, calls, "a redelivered message must not run the handler again")

	require.Error(t, h(ctx, events.Envelope[json.RawMessage]{ID: "not-a-uuid", Type: "DelegationEnded"}),
		"a non-UUID envelope id cannot be deduplicated and must be retried / dead-lettered")
}

// TestInboxHandler_HandlerError_DoesNotMarkProcessed verifies a critical dedup
// invariant: when the handler returns an error (e.g., the message is permanently
// invalid and was sent to the DLQ, or a transient failure occurred), the
// processed_events ledger must NOT be updated. If it were, a subsequent valid
// redelivery of the same envelope ID would be silently skipped as a "duplicate",
// causing data loss (GDPR scrubs, delegate-pointer clears would never run).
func TestInboxHandler_HandlerError_DoesNotMarkProcessed(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	store, err := inbox.NewStore(pool, string(domain.ConsumerTenantLifecycle))
	require.NoError(t, err)

	handlerErr := errors.New("permanently invalid: missing required field tenant_id")
	h := inbox.Handler(store, func(context.Context, events.Envelope[json.RawMessage]) error {
		return handlerErr // simulate DLQ-forwarding path returning an error
	})
	env := events.Envelope[json.RawMessage]{ID: uuid.New().String(), Type: "TenantOffboarded"}

	// Handler returns error — message is NOT marked as processed.
	gotErr := h(ctx, env)
	require.Error(t, gotErr, "handler error must propagate so SQS retries / DLQ-forwards the message")

	// The event ID must NOT be in processed_events.
	var n int
	require.NoError(t, rawPool.QueryRow(ctx,
		`SELECT count(*) FROM processed_events WHERE event_id = $1`, env.ID).Scan(&n))
	assert.Equal(t, 0, n, "failed handler must not write to processed_events (would permanently block redelivery)")

	// A subsequent delivery of the same envelope ID must run the handler again,
	// proving the dedup ledger was not poisoned.
	calls := 0
	successH := inbox.Handler(store, func(context.Context, events.Envelope[json.RawMessage]) error {
		calls++
		return nil
	})
	require.NoError(t, successH(ctx, env), "second delivery after handler failure must succeed")
	assert.Equal(t, 1, calls, "handler must run on the second delivery — the first failure must not have blocked it")
}

func TestInboxStore_Prune_DeletesOnlyExpiredRowsOfItsConsumer(t *testing.T) {
	pool, rawPool := setupTestDB(t)
	ctx := context.Background()
	store, err := inbox.NewStore(pool, string(domain.ConsumerTenantLifecycle))
	require.NoError(t, err)

	old, recent, otherConsumer := uuid.New(), uuid.New(), uuid.New()
	for _, row := range []struct {
		id       uuid.UUID
		consumer string
		age      time.Duration
	}{
		{old, string(domain.ConsumerTenantLifecycle), 48 * time.Hour},
		{recent, string(domain.ConsumerTenantLifecycle), time.Minute},
		{otherConsumer, string(domain.ConsumerDelegationEvents), 48 * time.Hour},
	} {
		_, err := rawPool.Exec(ctx,
			`INSERT INTO processed_events (event_id, consumer, processed_at) VALUES ($1, $2, $3)`,
			row.id, row.consumer, time.Now().UTC().Add(-row.age))
		require.NoError(t, err)
	}

	deleted, err := store.Prune(ctx, 24*time.Hour, 100)
	require.NoError(t, err)
	assert.Equal(t, int64(1), deleted)

	for id, want := range map[uuid.UUID]bool{old: false, recent: true} {
		got, err := store.IsProcessed(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	var n int
	require.NoError(t, rawPool.QueryRow(ctx,
		`SELECT count(*) FROM processed_events WHERE event_id = $1`, otherConsumer).Scan(&n))
	assert.Equal(t, 1, n, "another consumer's rows are never pruned")
}
