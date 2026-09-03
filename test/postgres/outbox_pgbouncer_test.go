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
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/outbox"
	pgmigrate "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/migrate"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/pkg/pgcommon"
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
		"postgres:17-alpine",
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

// noopValidator is a permissive eventbus.Validator test double — this test
// exercises the outbox INSERT path under PgBouncer simple protocol, not
// schema validation, so it accepts every payload unconditionally.
type noopValidator struct{}

func (noopValidator) Validate(_ context.Context, _ string, _ json.RawMessage) error { return nil }

// TestEventbusPublisher_Enqueue_UnderPGBouncerSimpleProtocol is a regression test
// for the SQLSTATE 22P02 failure that platform-events' outbox.Enqueue hits under
// PgBouncer transaction pooling: passing a plain []byte payload to pgx in
// QueryExecModeSimpleProtocol gets encoded as bytea, which is not valid input for
// a JSONB column. eventbus.Publisher.Enqueue (internal/adapter/outbound/eventbus/
// publisher.go) exists specifically to avoid platform-events' outbox.Enqueue and
// insert with json.RawMessage instead — this test proves that path actually works
// end-to-end under the exact protocol mode production uses, and would fail if the
// workaround were ever reverted to a plain []byte payload.
func TestEventbusPublisher_Enqueue_UnderPGBouncerSimpleProtocol(t *testing.T) {
	simplePool, rawPool := setupOutboxPGBouncerTestDB(t)
	ctx := context.Background()

	pub := eventbusadapter.New("iam-user-profile-test", noopValidator{})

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
