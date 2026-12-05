package postgres_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	eventbusadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/dbseed"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/migrate"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// setupOutboxPGBouncerTestDB starts a throwaway Postgres container, applies both
// the domain migrations and the platform-events outbox schema, and returns two
// pgcommon pools against the same app role:
//   - simplePool : PGBouncerMode true  → pgx.QueryExecModeSimpleProtocol, mirrors
//     production when the service sits behind PgBouncer transaction pooling.
//   - rawPool    : postgres superuser, used only to read back the inserted row.
func setupOutboxPGBouncerTestDB(t *testing.T) (simplePool *pgcommon.Pool, rawPool *dbseed.Pool) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping postgres integration test in short mode")
	}

	ctx := context.Background()

	pgContainer, err := tcpostgres.Run(ctx,
		"postgres:19-alpine",
		tcpostgres.WithDatabase("user_profile"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("testpassword"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").
				WithOccurrence(2).
				WithStartupTimeout(30*time.Second),
		),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = pgContainer.Terminate(ctx) })

	superDSN, err := pgContainer.ConnectionString(ctx, "sslmode=disable")
	require.NoError(t, err)

	rawPool, err = dbseed.New(ctx, superDSN)
	require.NoError(t, err)
	t.Cleanup(rawPool.Close)

	require.NoError(t, pgadapter.RunMigrations(ctx, superDSN))
	require.NoError(t, outbox.ApplySchema(ctx, &pgmigrate.Runner{DSN: superDSN}))

	_, err = rawPool.Exec(ctx, fmt.Sprintf(
		`CREATE ROLE user_profile_app LOGIN PASSWORD '%s'`, appRolePassword))
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `GRANT CONNECT ON DATABASE user_profile TO user_profile_app`)
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `GRANT USAGE ON SCHEMA public TO user_profile_app`)
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `
		GRANT SELECT, INSERT, UPDATE, DELETE
		ON ALL TABLES IN SCHEMA public TO user_profile_app`)
	require.NoError(t, err)
	_, err = rawPool.Exec(ctx, `
		GRANT USAGE, SELECT
		ON ALL SEQUENCES IN SCHEMA public TO user_profile_app`)
	require.NoError(t, err)

	appDSN := strings.Replace(superDSN, "postgres:testpassword@", "user_profile_app:"+appRolePassword+"@", 1)

	// PGBouncerMode: true — the same setting production uses when the service
	// sits behind PgBouncer's transaction pooling, forcing
	// pgx.QueryExecModeSimpleProtocol (see platform-pgcommon/pkg/pgcommon/pool.go).
	// Under this mode pgx cannot ask Postgres for a parameter's real column
	// type, so it must infer the wire encoding purely client-side: a plain
	// []byte is sent as bytea, which Postgres rejects when bound to a JSONB
	// column (SQLSTATE 22P02). json.RawMessage is sent as JSON text and works.
	simplePool, err = pgcommon.NewPool(ctx, pgcommon.Config{
		DSN:           appDSN,
		PGBouncerMode: true,
	})
	require.NoError(t, err)
	t.Cleanup(simplePool.Close)

	return simplePool, rawPool
}

// TestEventbusPublisher_Enqueue_UnderPGBouncerSimpleProtocol is a regression test
// for SQLSTATE 22P02 under PgBouncer transaction pooling: a plain []byte payload
// passed to pgx in QueryExecModeSimpleProtocol is encoded as bytea, which is not
// valid input for a JSONB column. platform-events' outbox.Enqueue (used by
// eventbus.Publisher.Enqueue) inserts json.RawMessage so the payload stays JSON.
// This test proves that path works end-to-end under the protocol mode production
// uses.
func TestEventbusPublisher_Enqueue_UnderPGBouncerSimpleProtocol(t *testing.T) {
	simplePool, rawPool := setupOutboxPGBouncerTestDB(t)
	ctx := context.Background()

	pub := eventbusadapter.New("iam-user-profile-test", events.NoopCodec{})

	userID := uuid.New()
	tenantID := uuid.New()
	event := &domain.DomainEvent{
		ID:         uuid.New().String(),
		Type:       domain.EventUserUpdated,
		Subject:    userID.String(),
		Actor:      domain.ActorSystem,
		TenantID:   tenantID,
		UserID:     userID,
		OccurredAt: time.Now().UTC(),
		Data: domain.UserUpdatedPayload{
			UserID: userID,
		},
	}

	err := simplePool.WithTx(ctx, pgx.TxOptions{}, func(ctx context.Context, tx pgx.Tx) error {
		return pub.Enqueue(pgadapter.WithTx(ctx, tx), event)
	})
	require.NoError(t, err,
		"Enqueue must succeed under PGBouncerMode:true (simple protocol) — "+
			"a regression here means insertEnvelope started passing []byte instead of json.RawMessage")

	// Publisher.Enqueue builds its envelope via events.NewEnvelope, which mints
	// its own UUIDv7 envelope ID rather than reusing event.ID — so look the row
	// up by event_type on this freshly-migrated, single-row table instead.
	var payload []byte
	var eventType string
	err = rawPool.QueryRow(ctx,
		`SELECT event_type, payload FROM outbox_events WHERE event_type = $1`, domain.EventUserUpdated,
	).Scan(&eventType, &payload)
	require.NoError(t, err, "row must be readable back from outbox_events")
	assert.Equal(t, domain.EventUserUpdated, eventType)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(payload, &decoded),
		"payload column must contain valid JSON — a bytea-encoded []byte would "+
			"have been rejected by Postgres at INSERT time with SQLSTATE 22P02")
	assert.Equal(t, domain.EventUserUpdated, decoded["type"])
}

// TestMaintenanceSweeper_CleanOldRows_UnderPGBouncerSimpleProtocol is a
// regression test for SQLSTATE 22007 under PgBouncer mode: with
// pgx.QueryExecModeSimpleProtocol the cutoff time.Time is sent as a quoted
// literal, so "$1 - interval '7 days'" made Postgres parse the timestamp as an
// interval ("invalid input syntax for type interval"). The explicit
// $1::timestamptz cast in pruneRLSViolationLog fixes it.
func TestMaintenanceSweeper_CleanOldRows_UnderPGBouncerSimpleProtocol(t *testing.T) {
	simplePool, rawPool := setupOutboxPGBouncerTestDB(t)
	ctx := context.Background()

	now := time.Now().UTC()
	for _, row := range []struct {
		age      time.Duration
		exported bool
	}{
		{2 * time.Hour, true},       // expired and counted → deleted
		{time.Minute, true},         // within TTL → kept
		{2 * time.Hour, false},      // expired but never exported → kept (7-day grace)
		{8 * 24 * time.Hour, false}, // past the grace too → deleted
	} {
		var exportedAt *time.Time
		if row.exported {
			exportedAt = &now
		}
		_, err := rawPool.Exec(ctx,
			`INSERT INTO rls_violation_log (table_name, violation_type, occurred_at, exported_at) VALUES ($1, $2, $3, $4)`,
			"users", "tenant_mismatch", now.Add(-row.age), exportedAt,
		)
		require.NoError(t, err)
	}

	sweeper := pgadapter.NewMaintenanceSweeper(simplePool)
	deleted, err := sweeper.CleanOldRows(ctx, time.Hour)
	require.NoError(t, err, "CleanOldRows must work under PGBouncerMode:true (simple protocol)")
	assert.Equal(t, int64(2), deleted)

	var left int
	require.NoError(t, rawPool.QueryRow(ctx, `SELECT count(*) FROM rls_violation_log`).Scan(&left))
	assert.Equal(t, 2, left)
}
