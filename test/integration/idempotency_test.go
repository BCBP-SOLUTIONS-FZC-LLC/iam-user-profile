package integration_test

import (
	"context"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestProcessedEvents_Idempotency_E2E12 verifies that the processed_events table
// enforces exactly-once delivery semantics via its PRIMARY KEY (event_id, consumer).
//
// When the same SQS message is delivered twice, the consumer:
//  1. First delivery: INSERT INTO processed_events(event_id, consumer) → OK, processes event.
//  2. Second delivery: INSERT INTO processed_events(event_id, consumer) → unique constraint
//     violation → consumer detects duplicate → silently skips re-processing.
//
// This test exercises the DB constraint directly using a real PostgreSQL container.
// No SQS is needed — the constraint is the enforcement mechanism, SQS just triggers it.
//
// Run: go test ./test/integration/... -run TestProcessedEvents_Idempotency_E2E12 -v
func TestProcessedEvents_Idempotency_E2E12(t *testing.T) {
	ctx := context.Background()
	_, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	pool := rawPool
	defer cleanup()

	eventID   := "test-event-" + t.Name()
	consumer  := "user-audit-q"
	now       := time.Now().UTC()

	// ── First delivery: INSERT must succeed ───────────────────────────────────
	_, err := pool.Exec(ctx,
		`INSERT INTO processed_events (event_id, consumer, processed_at) VALUES ($1, $2, $3)`,
		eventID, consumer, now,
	)
	require.NoError(t, err,
		"E2E-12: first delivery must be accepted — processed_events INSERT must succeed")

	// ── Second delivery: same event_id + consumer must be rejected ────────────
	_, err = pool.Exec(ctx,
		`INSERT INTO processed_events (event_id, consumer, processed_at) VALUES ($1, $2, $3)`,
		eventID, consumer, now.Add(time.Second),
	)
	require.Error(t, err,
		"E2E-12: second delivery of the same event must be rejected by the unique constraint")
	assert.Contains(t, err.Error(), "duplicate key",
		"E2E-12: error must be a PostgreSQL unique constraint violation (duplicate key)")

	// ── Different consumer for same event: must be accepted (independent row) ──
	_, err = pool.Exec(ctx,
		`INSERT INTO processed_events (event_id, consumer, processed_at) VALUES ($1, $2, $3)`,
		eventID, "user-authz-q", now,
	)
	require.NoError(t, err,
		"E2E-12: same event_id for a different consumer must succeed — consumers are independent")

	// ── Verify exactly 2 rows exist (1 per consumer, 0 duplicates) ───────────
	var count int
	err = pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM processed_events WHERE event_id = $1`, eventID,
	).Scan(&count)
	require.NoError(t, err)
	assert.Equal(t, 2, count,
		"E2E-12: must have exactly 2 rows (one per consumer), duplicates rejected by PK constraint")
}

// TestProcessedEvents_Idempotency_DifferentEvents verifies that different event IDs
// are stored independently (no cross-event interference).
func TestProcessedEvents_Idempotency_DifferentEvents(t *testing.T) {
	ctx := context.Background()
	_, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	pool := rawPool
	defer cleanup()

	consumer := "user-audit-q"
	now      := time.Now().UTC()

	for i, eventID := range []string{"event-alpha", "event-beta", "event-gamma"} {
		_, err := pool.Exec(ctx,
			`INSERT INTO processed_events (event_id, consumer, processed_at) VALUES ($1, $2, $3)`,
			eventID+t.Name(), consumer, now.Add(time.Duration(i)*time.Millisecond),
		)
		require.NoError(t, err, "E2E-12: distinct event IDs must each insert independently")
	}

	var count int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM processed_events WHERE event_id LIKE $1`, "%"+t.Name(),
	).Scan(&count))
	assert.Equal(t, 3, count, "E2E-12: 3 distinct events must produce 3 rows")
}
