//go:build e2e

package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	inboundhttp "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/inbound/http"
	eventbusadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/eventschema"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/dbseed"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/outbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// glueHeaderSize is the Glue Schema Registry wire-format prefix:
// [0x03][0x00][16-byte schema version UUID] = 18 bytes.
const glueHeaderSize = 18

// ── TestE2E_EventPublishing_OutboxPipeline ────────────────────────────────────
//
// Full service → transactional outbox pipeline. The outbox stores plain,
// schema-validated JSON regardless of which events.Codec (if any) is
// eventually configured via events.WithCodec at SNS-publish time — wire
// format encoding (e.g. GlueCodec's 18-byte binary header) never touches
// outbox_events.payload. GlueCodec's own Encode contract is tested separately
// in TestE2E_EventPublishing_GlueEncoding.
func TestE2E_EventPublishing_OutboxPipeline(t *testing.T) {
	ctx := context.Background()

	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()

	validator, verr := eventbusadapter.NewSchemaValidator()
	require.NoError(t, verr, "must construct schema validator")
	publisher := eventbusadapter.New("iam-user-profile", validator)
	txRunner := pgadapter.NewTxRunner(pool, publisher)
	cache := fixtures.NewMockCache()

	userRepo := pgadapter.NewUserRepository(pool)
	availRepo := pgadapter.NewAvailabilityRepository(pool)
	prefsRepo := pgadapter.NewPreferencesRepository(pool)

	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, nil, txRunner)

	tenantID := uuid.New()
	userID := uuid.New()
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// ── 1. Provision → UserProvisioned ─────────────────────────────────────
	_, err := provSvc.Provision(appCtx, service.ProvisionInput{
		UserID: userID, TenantID: tenantID,
		Email: "pub-test@example.com", DisplayName: "Pub User",
	})
	require.NoError(t, err)

	rows := queryOutboxByType(ctx, t, rawPool, domain.EventUserProvisioned)
	require.Len(t, rows, 1, "Provision must enqueue exactly one UserProvisioned event")

	env := decodeEnvelope(t, rows[0])
	assert.Equal(t, domain.EventUserProvisioned, env.Type)
	assert.Equal(t, tenantID.String(), env.TenantID)
	assert.Equal(t, "iam-user-profile", env.Source)

	var provPayload domain.UserProvisionedPayload
	require.NoError(t, json.Unmarshal(env.Payload, &provPayload))
	assert.Equal(t, userID, provPayload.UserID)
	assert.Equal(t, "pub-test@example.com", provPayload.Email)

	// ── 2. Update → UserUpdated ─────────────────────────────────────────────
	_, err = userSvc.UpdateUser(appCtx, tenantID, userID, service.UpdateUserInput{
		DisplayName: strPtr("Pub Updated"),
	})
	require.NoError(t, err)

	rows = queryOutboxByType(ctx, t, rawPool, domain.EventUserUpdated)
	require.Len(t, rows, 1, "UpdateUser must enqueue exactly one UserUpdated event")

	env = decodeEnvelope(t, rows[0])
	assert.Equal(t, domain.EventUserUpdated, env.Type)
	assert.Equal(t, tenantID.String(), env.TenantID)

	var updPayload domain.UserUpdatedPayload
	require.NoError(t, json.Unmarshal(env.Payload, &updPayload))
	assert.Equal(t, userID, updPayload.UserID)
	assert.Contains(t, updPayload.ChangedFields, domain.FieldDisplayName)

	// ── 3. Availability change → UserAvailabilityChanged ───────────────────
	_, err = availSvc.SetAvailability(appCtx, tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityBusy,
	})
	require.NoError(t, err)

	rows = queryOutboxByType(ctx, t, rawPool, domain.EventUserAvailabilityChanged)
	require.Len(t, rows, 1, "SetAvailability must enqueue exactly one UserAvailabilityChanged event")

	env = decodeEnvelope(t, rows[0])
	assert.Equal(t, domain.EventUserAvailabilityChanged, env.Type)

	var availPayload domain.UserAvailabilityChangedPayload
	require.NoError(t, json.Unmarshal(env.Payload, &availPayload))
	assert.Equal(t, userID, availPayload.UserID)
	assert.Equal(t, domain.AvailabilityBusy, availPayload.Status)

	// ── 4. Soft delete → UserDeleted ────────────────────────────────────────
	err = provSvc.SoftDelete(appCtx, tenantID, userID)
	require.NoError(t, err)

	rows = queryOutboxByType(ctx, t, rawPool, domain.EventUserDeleted)
	require.Len(t, rows, 1, "SoftDelete must enqueue exactly one UserDeleted event")

	env = decodeEnvelope(t, rows[0])
	assert.Equal(t, domain.EventUserDeleted, env.Type)
	assert.Equal(t, tenantID.String(), env.TenantID)

	var delPayload domain.UserDeletedPayload
	require.NoError(t, json.Unmarshal(env.Payload, &delPayload))
	assert.Equal(t, userID, delPayload.UserID)
}

// ── TestE2E_EventPublishing_GlueEncoding ─────────────────────────────────────
//
// Validates the GlueCodec encoding contract against a real floci Glue
// Schema Registry. For each domain event type it verifies:
//   - The 18-byte Glue wire-format header is prepended (magic 0x03, compression 0x00)
//   - The 16-byte schema version UUID in the header matches the version stored in
//     the registry (i.e. the correct schema was looked up)
//   - The JSON payload after the header is byte-identical to the input
func TestE2E_EventPublishing_GlueEncoding(t *testing.T) {
	ctx := context.Background()
	ls := fixtures.NewFlociGlue(ctx, t)

	codec, err := eventbusadapter.NewGlueCodec(ctx, ls.GlueClient, fixtures.GlueRegistryName, fixtures.GlueEventSchemas)
	require.NoError(t, err, "GlueCodec must initialise from floci registry")

	cases := []struct {
		schemaName string
		payload    string
	}{
		{domain.EventUserProvisioned, `{"user_id":"aabbccdd-0000-0000-0000-000000000001"}`},
		{domain.EventUserUpdated, `{"user_id":"aabbccdd-0000-0000-0000-000000000002","changed_fields":["display_name"]}`},
		{domain.EventUserAvailabilityChanged, `{"user_id":"aabbccdd-0000-0000-0000-000000000003","status":"busy"}`},
		{domain.EventUserDeleted, `{"user_id":"aabbccdd-0000-0000-0000-000000000004"}`},
	}

	for _, tc := range cases {
		t.Run(tc.schemaName, func(t *testing.T) {
			encoded, schemaVersionID, err := codec.Encode(ctx, tc.schemaName, []byte(tc.payload))
			require.NoError(t, err)
			require.NotEmpty(t, schemaVersionID)

			require.Greater(t, len(encoded), glueHeaderSize,
				"encoded length must exceed the 18-byte header")

			// Header magic byte and compression byte.
			assert.Equal(t, byte(0x03), encoded[0], "byte 0 must be Glue magic 0x03")
			assert.Equal(t, byte(0x00), encoded[1], "byte 1 must be 0x00 (uncompressed)")

			// Extract the 16-byte UUID from the header and compare to the registry.
			var raw [16]byte
			copy(raw[:], encoded[2:18])
			headerVersionID := uuid.UUID(raw).String()

			registryVersionID := ls.SchemaVersionID(ctx, t, tc.schemaName)
			assert.Equal(t, registryVersionID, headerVersionID,
				"UUID in header must match the schema version in the registry")
			assert.Equal(t, registryVersionID, schemaVersionID,
				"returned schemaVersionID must match the registry version")

			// Payload bytes after the header must equal the original JSON verbatim.
			assert.Equal(t, tc.payload, string(encoded[glueHeaderSize:]),
				"bytes after the header must be the original JSON payload unchanged")
		})
	}
}

// ── TestE2E_EventPublishing_OutboxSubjectAndActor ─────────────────────────────
//
// Verifies the envelope subject (canonical user URI) and actor (principal that
// triggered the event) fields are populated correctly:
//   - subject is always the target user's UUID
//   - actor is the caller's UserID when a non-nil RequestContext is present;
//     ActorSystem ("iam-system") otherwise
func TestE2E_EventPublishing_OutboxSubjectAndActor(t *testing.T) {
	// E2E-11 (api/asyncapi.yaml envelope.actor; service.actorFromContext):
	// HTTP-triggered events carry the caller's user_id; system-generated ones
	// (provisioning pipeline via the iam-system principal, background OOO
	// sweep) carry "iam-system". Verified from the outbox payload.
	ctx := context.Background()

	pool, rawPool, cleanup := fixtures.NewTestDB(ctx, t)
	defer cleanup()
	// BYPASSRLS pool for the background OOO sweep (production: SYSTEM_DATABASE_URL).
	sysPool, err := pgcommon.NewPool(ctx, pgcommon.Config{DSN: rawPool.DSN()})
	require.NoError(t, err)
	defer sysPool.Close()

	validator, verr := eventbusadapter.NewSchemaValidator()
	require.NoError(t, verr, "must construct schema validator")
	publisher := eventbusadapter.New("iam-user-profile", validator)
	txRunner := pgadapter.NewTxRunner(pool, publisher)
	cache := fixtures.NewMockCache()
	userRepo := pgadapter.NewUserRepository(pool)
	availRepo := pgadapter.NewAvailabilityRepositoryWithSysPool(pool, sysPool)

	tenantID, userID, callerID := uuid.New(), uuid.New(), uuid.New()
	// The Event Consumer's reserved system principal (LLD §4.3 / §5.3).
	systemPrincipal := uuid.MustParse("00000000-0000-0000-0000-0000000000a1")

	provSvc := service.NewProvisioningService(userRepo, availRepo, pgadapter.NewPreferencesRepository(pool), cache, nil, txRunner)
	userSvc := service.NewUserService(userRepo, availRepo, pgadapter.NewPreferencesRepository(pool), cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, publisher, txRunner)

	// 1) Provisioning pipeline: POST /internal/users as the iam-system principal.
	sysCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, systemPrincipal, "iam-system"))
	_, err = provSvc.Provision(sysCtx, service.ProvisionInput{
		UserID: userID, TenantID: tenantID, Email: "actor-test@example.com",
	})
	require.NoError(t, err)
	provRows := queryOutboxByType(ctx, t, rawPool, domain.EventUserProvisioned)
	require.Len(t, provRows, 1)
	provEnv := decodeEnvelope(t, provRows[0])
	assert.Equal(t, domain.ActorSystem, provEnv.Actor, "provisioning pipeline events are attributed to iam-system")
	assert.Equal(t, userID.String(), provEnv.Subject, "subject must always be the target user's UUID")

	// 2) HTTP call: a tenant_admin PATCHes another user through the real handler.
	inboundhttp.RegisterValidators() // production router does this at startup
	h := inboundhttp.NewUserHandler(userSvc, availSvc, &tLogger{t})
	r := gin.New()
	r.PATCH("/users/:id", h.PatchUser)
	callerCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, callerID, "tenant_admin"))
	req := httptest.NewRequestWithContext(callerCtx, http.MethodPatch, "/users/"+userID.String(),
		strings.NewReader(`{"display_name":"Actor Name"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	updRows := queryOutboxByType(ctx, t, rawPool, domain.EventUserUpdated)
	require.Len(t, updRows, 1)
	updEnv := decodeEnvelope(t, updRows[0])
	assert.Equal(t, callerID.String(), updEnv.Actor, "HTTP-triggered event: actor is the caller's user_id")
	assert.Equal(t, userID.String(), updEnv.Subject, "subject must always be the target user's UUID")

	// 3) Background OOO sweep: no request context at all.
	_, err = rawPool.Exec(ctx, `
		UPDATE user_availability SET status = 'ooo', ooo_from = now() - interval '2 hours',
		       ooo_until = now() - interval '1 hour'
		WHERE user_id = $1 AND tenant_id = $2`, userID, tenantID)
	require.NoError(t, err)
	n, err := availSvc.SweepExpiredOOO(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 1, n, "the expired OOO window is swept")
	var sweepEnv *events.Envelope[json.RawMessage]
	for _, row := range queryOutboxByType(ctx, t, rawPool, domain.EventUserAvailabilityChanged) {
		env := decodeEnvelope(t, row)
		var data map[string]any
		require.NoError(t, json.Unmarshal(env.Payload, &data))
		if data["status"] == "available" && env.Subject == userID.String() {
			sweepEnv = &env
		}
	}
	require.NotNil(t, sweepEnv, "the sweep emitted UserAvailabilityChanged(status=available)")
	assert.Equal(t, domain.ActorSystem, sweepEnv.Actor, "background OOO sweep events are attributed to iam-system")
}

// ── helpers ───────────────────────────────────────────────────────────────────

// queryOutboxByType queries outbox_events for unpublished rows with the given
// event_type (superuser pool, bypasses RLS) and returns each row's payload bytes.
func queryOutboxByType(ctx context.Context, t *testing.T, rawPool *dbseed.Pool, eventType string) [][]byte {
	t.Helper()
	rows, err := rawPool.Query(ctx,
		`SELECT payload FROM outbox_events WHERE event_type = $1 AND published_at IS NULL ORDER BY created_at`,
		eventType,
	)
	require.NoError(t, err)
	defer rows.Close()

	var payloads [][]byte
	for rows.Next() {
		var p []byte
		require.NoError(t, rows.Scan(&p))
		payloads = append(payloads, p)
	}
	require.NoError(t, rows.Err())
	return payloads
}

// ── TestE2E_EventPublishing_FullPipeline ──────────────────────────────────────
//
// End-to-end test of the complete event delivery pipeline:
//
//	service call → outbox_events (DB) → outbox runner → SNS (floci) → SQS → verify
//
// Two testcontainers are started: one for PostgreSQL (test DB) and one for
// floci (SNS + SQS). The outbox runner polls outbox_events using the same
// app pool as the services and publishes to floci SNS. The SQS queue is
// subscribed with RawMessageDelivery=true so the message body is the raw
// envelope JSON. After the runner signals it has completed its first poll cycle
// (runner.Ready()), we drain SQS to confirm the events arrived.
func TestE2E_EventPublishing_FullPipeline(t *testing.T) {
	ctx := context.Background()

	// Supply static credentials so events.NewSNSPublisher / awsconfig.LoadDefaultConfig
	// has something to sign with — floci does not validate credentials.
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")

	pool, rawPool, dbCleanup := fixtures.NewTestDB(ctx, t)
	defer dbCleanup()

	// Create a separate pool for the outbox runner without GUC injection.
	// The app pool's GUCProvider is context-aware; contexts lacking GUC values
	// are handled gracefully, but a plain pool avoids any interaction between
	// the GUC session state and the runner's background polling.
	runnerPool, runnerPoolErr := pgcommon.NewPool(ctx, pgcommon.Config{
		DSN: rawPool.DSN(),
	})
	require.NoError(t, runnerPoolErr, "must create runner pool")
	defer runnerPool.Close()

	ls := fixtures.NewFlociSNSSQS(ctx, t)

	// ── Wire up services with a schema validator (plain JSON outbox writes). ──
	// The eventbus publisher validates and writes JSON envelopes to
	// outbox_events. The outbox runner (below) reads them and publishes to
	// SNS; wire-format encoding (Glue, etc.) would be applied there via
	// events.WithCodec, not here.
	validator, verr := eventbusadapter.NewSchemaValidator()
	require.NoError(t, verr, "must construct schema validator")
	outboxPublisher := eventbusadapter.New("iam-user-profile", validator)
	txRunner := pgadapter.NewTxRunner(pool, outboxPublisher)
	cache := fixtures.NewMockCache()

	provSvc := service.NewProvisioningService(
		pgadapter.NewUserRepository(pool),
		pgadapter.NewAvailabilityRepository(pool),
		pgadapter.NewPreferencesRepository(pool),
		cache, nil, txRunner)
	userSvc := service.NewUserService(
		pgadapter.NewUserRepository(pool),
		pgadapter.NewAvailabilityRepository(pool),
		pgadapter.NewPreferencesRepository(pool),
		cache, txRunner,
	)

	tenantID := uuid.New()
	userID := uuid.New()
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	availSvc := service.NewAvailabilityService(
		pgadapter.NewAvailabilityRepository(pool),
		pgadapter.NewUserRepository(pool),
		cache, outboxPublisher, txRunner,
	)

	// ── E2E-01: Provision + Update + SetAvailability + SoftDelete. ───────────
	_, err := provSvc.Provision(appCtx, service.ProvisionInput{
		UserID: userID, TenantID: tenantID,
		Email: "pipeline-test@example.com", DisplayName: "Pipeline User",
	})
	require.NoError(t, err)

	_, err = userSvc.UpdateUser(appCtx, tenantID, userID, service.UpdateUserInput{
		DisplayName: strPtr("Pipeline Updated"),
	})
	require.NoError(t, err)

	oooFrom := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	oooUntil := oooFrom.Add(48 * time.Hour)
	_, err = availSvc.SetAvailability(appCtx, tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityOOO, OOOFrom: &oooFrom, OOOUntil: &oooUntil, Note: "pipeline",
	})
	require.NoError(t, err)

	require.NoError(t, provSvc.SoftDelete(appCtx, tenantID, userID))

	// The four row events plus the UserStatusChanged that every status
	// transition — deletion included — emits (LLD §7.4, rev 0.65).
	wantTypes := []string{
		domain.EventUserProvisioned, domain.EventUserUpdated,
		domain.EventUserAvailabilityChanged, domain.EventUserDeleted, domain.EventUserStatusChanged,
	}

	// Verify events were written before starting the runner.
	var outboxCount int
	require.NoError(t, rawPool.QueryRow(ctx, `SELECT COUNT(*) FROM outbox_events WHERE published_at IS NULL`).Scan(&outboxCount))
	require.Equal(t, len(wantTypes), outboxCount, "unpublished outbox events after provision+update+availability+delete")

	// ── Create SNS publisher pointing at floci. ──────────────────────────
	// events.NewSNSPublisher loads AWS config from the environment; the Setenv
	// calls above ensure credentials are present.
	snsPublisher, err := events.NewSNSPublisher(events.SNSConfig{
		TopicARN:    ls.TopicARN,
		Region:      ls.Region,
		EndpointURL: ls.EndpointURL,
	})
	require.NoError(t, err, "must construct SNS publisher for floci")

	// ── Create outbox runner: reads outbox_events → publishes to SNS. ────────
	// PublishTimeout is set to 5s per record so the runner can tolerate floci
	// warm-up latency without holding the test for the full 10s default.
	runner, err := outbox.NewRunner(outbox.Config{
		Pool:           runnerPool,
		Publisher:      snsPublisher,
		PollInterval:   100 * time.Millisecond,
		BatchSize:      50,
		PublishTimeout: 5 * time.Second,
		Logger:         &tLogger{t},
	})
	require.NoError(t, err)

	// Start runner in background; cancel its context on test exit.
	runCtx, cancelRunner := context.WithCancel(ctx)
	t.Cleanup(func() { cancelRunner(); _ = runner.Stop() })
	go func() { _ = runner.Start(runCtx) }()

	// runner.Start() replaces the internal readyCh under a mutex on every call.
	// Evaluating runner.Ready() before the goroutine has run returns the old
	// (pre-Start) channel which is never closed. Poll ready in a loop so we
	// always observe the channel installed by the current Start invocation.
	waitReady := func(timeout time.Duration) bool {
		deadline := time.NewTimer(timeout)
		defer deadline.Stop()
		for {
			select {
			case <-runner.Ready():
				return true
			case <-deadline.C:
				return false
			case <-time.After(10 * time.Millisecond):
				// re-fetch Ready() in case Start() just replaced readyCh
			}
		}
	}
	if !waitReady(30 * time.Second) {
		t.Fatal("outbox runner did not become ready within 30s")
	}

	// ── Poll the audit queue (no filter) until every event arrives. ──────────
	bodies := ls.PollQueue(ctx, t, ls.AuditQueueURL, len(wantTypes), 20*time.Second)
	require.Len(t, bodies, len(wantTypes), "every outbox event must reach user-audit-q")

	// ── Decode and assert envelope fields and the promised payload keys. ─────
	var receivedTypes []string
	for _, body := range bodies {
		var env events.Envelope[json.RawMessage]
		require.NoError(t, json.Unmarshal([]byte(body), &env),
			"SQS message body must be valid envelope JSON")
		require.NotEmpty(t, env.ID)
		require.NotEmpty(t, env.Type)
		assert.Equal(t, "iam-user-profile", env.Source)
		assert.Equal(t, tenantID.String(), env.TenantID)
		assert.Equal(t, userID.String(), env.Subject)
		receivedTypes = append(receivedTypes, env.Type)

		var data map[string]any
		require.NoError(t, json.Unmarshal(env.Payload, &data), "%s data must be a JSON object", env.Type)
		for _, key := range requiredPayloadKeys(t, env.Type) {
			assert.Contains(t, data, key, "%s payload must carry %q (schema required)", env.Type, key)
		}
		assert.Equal(t, userID.String(), data["user_id"], "%s payload user_id", env.Type)
		switch env.Type {
		case domain.EventUserAvailabilityChanged:
			assert.Equal(t, "ooo", data["status"])
			assert.Contains(t, data, "ooo_from", "ooo_from present when status=ooo")
			assert.Contains(t, data, "ooo_until", "ooo_until present when status=ooo")
		case domain.EventUserStatusChanged:
			assert.Equal(t, "deleted", data["new_status"])
		}
	}
	assert.ElementsMatch(t, wantTypes, receivedTypes, "exactly one SQS message per event")
}

// requiredPayloadKeys returns the "required" list of the embedded event
// schema (internal/eventschema, derived from api/asyncapi.yaml).
func requiredPayloadKeys(t *testing.T, eventType string) []string {
	t.Helper()
	raw, ok := eventschema.ByEventType[eventType]
	require.True(t, ok, "no embedded schema for %s", eventType)
	var sch struct {
		Required []string `json:"required"`
	}
	require.NoError(t, json.Unmarshal(raw, &sch))
	require.NotEmpty(t, sch.Required, "%s schema lists required keys", eventType)
	return sch.Required
}

// ── TestE2E_SNSFilterPolicies_QueueRouting ────────────────────────────────────
//
// Verifies that SNS filter policies route each event type to only the correct
// fan-out queues as declared in api/asyncapi.yaml:
//
//	user-audit-q   — all four event types (no filter)
//	user-authz-q   — UserUpdated, UserAvailabilityChanged, UserDeleted  (NOT UserProvisioned)
//	user-wf-q      — UserAvailabilityChanged, UserDeleted               (NOT UserProvisioned, NOT UserUpdated)
//
// All four event types are triggered in a single user lifecycle run so a single
// outbox runner flush exercises every filter branch in one pass.
func TestE2E_SNSFilterPolicies_QueueRouting(t *testing.T) {
	ctx := context.Background()

	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")

	pool, rawPool2, dbCleanup := fixtures.NewTestDB(ctx, t)
	defer dbCleanup()

	// Separate runner pool without GUC injection for outbox runner.
	snsFitlerRunnerPool, snsFitlerRunnerPoolErr := pgcommon.NewPool(ctx, pgcommon.Config{
		DSN: rawPool2.DSN(),
	})
	require.NoError(t, snsFitlerRunnerPoolErr, "must create runner pool")
	defer snsFitlerRunnerPool.Close()

	ls := fixtures.NewFlociSNSSQS(ctx, t)

	validator, verr := eventbusadapter.NewSchemaValidator()
	require.NoError(t, verr, "must construct schema validator")
	outboxPublisher := eventbusadapter.New("iam-user-profile", validator)
	txRunner := pgadapter.NewTxRunner(pool, outboxPublisher)
	cache := fixtures.NewMockCache()

	userRepo := pgadapter.NewUserRepository(pool)
	availRepo := pgadapter.NewAvailabilityRepository(pool)
	prefsRepo := pgadapter.NewPreferencesRepository(pool)

	provSvc := service.NewProvisioningService(userRepo, availRepo, prefsRepo, cache, nil, txRunner)
	userSvc := service.NewUserService(userRepo, availRepo, prefsRepo, cache, txRunner)
	availSvc := service.NewAvailabilityService(availRepo, userRepo, cache, nil, txRunner)

	tenantID := uuid.New()
	userID := uuid.New()
	appCtx := fixtures.WithGUC(ctx, fixtures.NewRC(tenantID, userID))

	// Trigger all five event types in lifecycle order.
	_, err := provSvc.Provision(appCtx, service.ProvisionInput{
		UserID: userID, TenantID: tenantID,
		Email: "filter-test@example.com", DisplayName: "Filter User",
	})
	require.NoError(t, err)

	_, err = userSvc.UpdateUser(appCtx, tenantID, userID, service.UpdateUserInput{
		DisplayName: strPtr("Filter Updated"),
	})
	require.NoError(t, err)

	_, err = availSvc.SetAvailability(appCtx, tenantID, userID, service.SetAvailabilityInput{
		Status: domain.AvailabilityBusy,
	})
	require.NoError(t, err)

	// Keycloak disable → UserUpdated + UserStatusChanged{active→disabled}.
	disabled := domain.UserStatusDisabled
	_, err = provSvc.PatchIdentity(appCtx, service.PatchIdentityInput{
		UserID: userID, TenantID: tenantID, Status: &disabled,
	})
	require.NoError(t, err)

	// GDPR delete → UserDeleted + UserStatusChanged{disabled→deleted}.
	err = provSvc.SoftDelete(appCtx, tenantID, userID)
	require.NoError(t, err)

	// Wire outbox runner → floci SNS.
	snsPublisher, err := events.NewSNSPublisher(events.SNSConfig{
		TopicARN:    ls.TopicARN,
		Region:      ls.Region,
		EndpointURL: ls.EndpointURL,
	})
	require.NoError(t, err)

	runner, err := outbox.NewRunner(outbox.Config{
		Pool:           snsFitlerRunnerPool,
		Publisher:      snsPublisher,
		PollInterval:   100 * time.Millisecond,
		BatchSize:      50,
		PublishTimeout: 5 * time.Second,
		Logger:         &tLogger{t},
	})
	require.NoError(t, err)

	runCtx, cancelRunner := context.WithCancel(ctx)
	t.Cleanup(func() { cancelRunner(); _ = runner.Stop() })
	go func() { _ = runner.Start(runCtx) }()

	// Poll runner.Ready() in a loop: runner.Start() replaces readyCh under a mutex
	// on each call, so evaluating runner.Ready() before the goroutine starts gets
	// the old (pre-Start) channel which is never closed.
	waitReady2 := func(timeout time.Duration) bool {
		deadline := time.NewTimer(timeout)
		defer deadline.Stop()
		for {
			select {
			case <-runner.Ready():
				return true
			case <-deadline.C:
				return false
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	if !waitReady2(30 * time.Second) {
		t.Fatal("outbox runner did not become ready within 30s")
	}

	// ── user-audit-q: must receive all five event types (no filter). ──────────
	// Provisioned, Updated ×2, AvailabilityChanged, StatusChanged ×2, Deleted.
	auditBodies := ls.PollQueue(ctx, t, ls.AuditQueueURL, 7, 15*time.Second)
	require.GreaterOrEqual(t, len(auditBodies), 7, "user-audit-q must receive all 7 events")
	auditTypes := extractEventTypes(t, auditBodies)
	assert.True(t, auditTypes[domain.EventUserStatusChanged], "audit queue: UserStatusChanged expected")
	assert.True(t, auditTypes[domain.EventUserProvisioned], "audit queue: UserProvisioned expected")
	assert.True(t, auditTypes[domain.EventUserUpdated], "audit queue: UserUpdated expected")
	assert.True(t, auditTypes[domain.EventUserAvailabilityChanged], "audit queue: UserAvailabilityChanged expected")
	assert.True(t, auditTypes[domain.EventUserDeleted], "audit queue: UserDeleted expected")

	// ── user-authz-q: UserUpdated + UserAvailabilityChanged + UserDeleted only. ─
	authzBodies := ls.PollQueue(ctx, t, ls.AuthZQueueURL, 4, 10*time.Second)
	require.GreaterOrEqual(t, len(authzBodies), 4, "user-authz-q must receive 4 events")
	authzTypes := extractEventTypes(t, authzBodies)
	assert.False(t, authzTypes[domain.EventUserStatusChanged], "authz queue: UserStatusChanged must be filtered out")
	assert.True(t, authzTypes[domain.EventUserUpdated], "authz queue: UserUpdated expected")
	assert.True(t, authzTypes[domain.EventUserAvailabilityChanged], "authz queue: UserAvailabilityChanged expected")
	assert.True(t, authzTypes[domain.EventUserDeleted], "authz queue: UserDeleted expected")
	assert.False(t, authzTypes[domain.EventUserProvisioned], "authz queue: UserProvisioned must be filtered out")

	// ── user-wf-q: UserAvailabilityChanged + UserDeleted only. ───────────
	wfBodies := ls.PollQueue(ctx, t, ls.WorkflowQueueURL, 2, 10*time.Second)
	require.GreaterOrEqual(t, len(wfBodies), 2, "user-wf-q must receive 2 events")
	wfTypes := extractEventTypes(t, wfBodies)
	assert.True(t, wfTypes[domain.EventUserAvailabilityChanged], "workflow queue: UserAvailabilityChanged expected")
	assert.True(t, wfTypes[domain.EventUserDeleted], "workflow queue: UserDeleted expected")
	assert.False(t, wfTypes[domain.EventUserProvisioned], "workflow queue: UserProvisioned must be filtered out")
	assert.False(t, wfTypes[domain.EventUserUpdated], "workflow queue: UserUpdated must be filtered out")
	assert.False(t, wfTypes[domain.EventUserStatusChanged], "workflow queue: UserStatusChanged must be filtered out")

	// ── delegation-cascade-q (cutover complete, DLG-AL-GAP-003): UserStatusChanged only.
	// UserUpdated is no longer routed here — filter is [UserStatusChanged] per
	// scripts/init-floci.sh and test/fixtures/floci_snssqs.go.
	cascadeBodies := ls.PollQueue(ctx, t, ls.DelegationCascadeQueueURL, 2, 10*time.Second)
	// The audit queue already holds all 7 events, so SNS has fanned out
	// everything; anything else bound for this queue would have arrived.
	cascadeBodies = append(cascadeBodies, ls.DrainQueue(ctx, t, ls.DelegationCascadeQueueURL)...)
	require.Len(t, cascadeBodies, 2, "delegation-cascade-q: 2 UserStatusChanged only (cutover complete)")
	var transitions []string
	for _, b := range cascadeBodies {
		var env events.Envelope[json.RawMessage]
		require.NoError(t, json.Unmarshal([]byte(b), &env))
		assert.Equal(t, tenantID.String(), env.TenantID)
		switch env.Type {
		case domain.EventUserStatusChanged:
			var p domain.UserStatusChangedPayload
			require.NoError(t, json.Unmarshal(env.Payload, &p))
			assert.Equal(t, userID, p.UserID)
			transitions = append(transitions, string(p.PreviousStatus)+"->"+string(p.NewStatus))
		default:
			t.Errorf("delegation-cascade-q received %s, which its filter excludes", env.Type)
		}
	}
	assert.ElementsMatch(t, []string{"active->disabled", "disabled->deleted"}, transitions)
}

// decodeEnvelope decodes an outbox_events.payload JSONB value into a generic
// envelope whose Payload is kept as raw JSON for subsequent type-specific decode.
func decodeEnvelope(t *testing.T, payload []byte) events.Envelope[json.RawMessage] {
	t.Helper()
	var env events.Envelope[json.RawMessage]
	require.NoError(t, json.Unmarshal(payload, &env),
		"outbox payload must be a valid envelope JSON (the outbox always stores plain JSON)")
	require.NotEmpty(t, env.ID)
	require.NotEmpty(t, env.Type)
	return env
}

// tLogger implements the outbox runner's port.Logger interface for test output.
type tLogger struct{ t *testing.T }

func (l *tLogger) Debug(msg string, fields map[string]interface{}) {
	l.t.Logf("runner DEBUG: %s %v", msg, fields)
}
func (l *tLogger) Info(msg string, fields map[string]interface{}) {
	l.t.Logf("runner INFO: %s %v", msg, fields)
}
func (l *tLogger) Warn(msg string, fields map[string]interface{}) {
	l.t.Logf("runner WARN: %s %v", msg, fields)
}
func (l *tLogger) Error(msg string, fields map[string]interface{}) {
	l.t.Logf("runner ERROR: %s %v", msg, fields)
}

// extractEventTypes unmarshals a slice of SQS message bodies (envelope JSON) and
// returns the set of event types present.
func extractEventTypes(t *testing.T, bodies []string) map[string]bool {
	t.Helper()
	types := make(map[string]bool)
	for _, body := range bodies {
		var env events.Envelope[json.RawMessage]
		require.NoError(t, json.Unmarshal([]byte(body), &env))
		types[env.Type] = true
	}
	return types
}

// ── TestE2E_DLQ_PoisonMessage_E2E13 ─────────────────────────────────────────
//
// Verifies E2E-13: a poison message that consistently fails processing is moved
// to the DLQ after maxReceiveCount=5 attempts.
//
// The test:
//  1. Sends a raw "poison" JSON message directly to user-audit-q (bypassing SNS).
//  2. Receives it 5 times WITHOUT deleting it — each receive increments the
//     ApproximateReceiveCount attribute. After the 5th receive, SQS/floci
//     moves it to user-audit-q-dlq automatically.
//  3. Uses ChangeMessageVisibility(0) after each receive to make the message
//     immediately visible again (avoids waiting for the default 30s timeout).
//  4. Asserts the message appears in the DLQ and is absent from the main queue.
//
// Run: go test -tags=e2e ./test/e2e/... -run TestE2E_DLQ_PoisonMessage_E2E13 -v
func TestE2E_DLQ_PoisonMessage_E2E13(t *testing.T) {
	ctx := context.Background()
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")

	ls := fixtures.NewFlociSNSSQS(ctx, t)

	// ── 1. Resolve the DLQ URL for user-audit-q-dlq ───────────────────────────
	dlqOut, err := ls.SQSClient.GetQueueUrl(ctx, &sqs.GetQueueUrlInput{
		QueueName: aws.String(fixtures.AuditDLQName),
	})
	require.NoError(t, err, "E2E-13: must resolve DLQ URL for %s", fixtures.AuditDLQName)
	dlqURL := aws.ToString(dlqOut.QueueUrl)

	// ── 2. Send a poison message directly to the audit queue ──────────────────
	poisonBody := fmt.Sprintf(`{"type":"poison.pill","id":"e2e13-%s","source":"test"}`, t.Name())
	_, err = ls.SQSClient.SendMessage(ctx, &sqs.SendMessageInput{
		QueueUrl:    aws.String(ls.AuditQueueURL),
		MessageBody: aws.String(poisonBody),
	})
	require.NoError(t, err, "E2E-13: must send poison message to audit queue")

	// ── 3. Receive message 5 times without deleting (simulates consumer failure) ─
	// After maxReceiveCount=5 receives, SQS/floci moves it to the DLQ.
	const maxReceiveCount = 5
	var receiptHandle *string
	for attempt := 1; attempt <= maxReceiveCount; attempt++ {
		// Short visibility timeout poll
		out, receiveErr := ls.SQSClient.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
			QueueUrl:            aws.String(ls.AuditQueueURL),
			MaxNumberOfMessages: 1,
			WaitTimeSeconds:     2,
			VisibilityTimeout:   1, // 1-second timeout so message returns quickly
		})
		require.NoError(t, receiveErr, "E2E-13: attempt %d: ReceiveMessage must not error", attempt)
		require.Len(t, out.Messages, 1, "E2E-13: attempt %d: must receive the poison message", attempt)

		receiptHandle = out.Messages[0].ReceiptHandle
		t.Logf("E2E-13: attempt %d/%d — received message, NOT deleting (simulating failure)",
			attempt, maxReceiveCount)

		// Make the message immediately visible again rather than waiting out the
		// timeout — including after the final attempt. Unlike real AWS SQS,
		// floci does not run a background sweep that redrives a message
		// once it becomes visible again; it only evaluates the RedrivePolicy
		// lazily, when something next attempts to receive it from the source
		// queue. So the redrive still needs one more explicit receive below.
		_, visErr := ls.SQSClient.ChangeMessageVisibility(ctx, &sqs.ChangeMessageVisibilityInput{
			QueueUrl:          aws.String(ls.AuditQueueURL),
			ReceiptHandle:     receiptHandle,
			VisibilityTimeout: 0,
		})
		require.NoError(t, visErr, "E2E-13: must reset visibility for next attempt")
	}

	// ── 4. Trigger floci redrive evaluation ────────────────────────────
	// ReceiveCount is now at maxReceiveCount; floci only checks it against
	// the RedrivePolicy when a receive is attempted against the source queue,
	// so issue one more receive here. It must come back empty — the message
	// should be redirected to the DLQ instead of being redelivered.
	triggerOut, err := ls.SQSClient.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
		QueueUrl:            aws.String(ls.AuditQueueURL),
		MaxNumberOfMessages: 1,
		WaitTimeSeconds:     3,
	})
	require.NoError(t, err, "E2E-13: receive attempt that triggers the redrive must not error")
	assert.Empty(t, triggerOut.Messages,
		"E2E-13: message must not be redelivered from the main queue once ReceiveCount reaches maxReceiveCount")

	// ── 5. Assert: message is in the DLQ ─────────────────────────────────────
	dlqMessages := ls.PollQueue(ctx, t, dlqURL, 1, 10*time.Second)
	require.NotEmpty(t, dlqMessages,
		"E2E-13: poison message must appear in DLQ (%s) after %d failed attempts",
		fixtures.AuditDLQName, maxReceiveCount)
	assert.Contains(t, dlqMessages[0], "poison.pill",
		"E2E-13: DLQ message must be the original poison message body")
	t.Logf("E2E-13: poison message confirmed in DLQ after %d failed attempts", maxReceiveCount)

	// ── 6. Assert: main queue is now empty ────────────────────────────────────
	mainQueueMessages := ls.DrainQueue(ctx, t, ls.AuditQueueURL)
	assert.Empty(t, mainQueueMessages,
		"E2E-13: main audit queue must be empty after DLQ redrive")
}

// ── TestE2E_GlueCodec_ResolvesOwnVersion_NotLatest ──────────────────────────
//
// GlueCodec resolves each schema's version by definition
// (GetSchemaByDefinition with the embedded schema), not the registry's
// latest: a build keeps stamping the version it ships even after a newer
// version is registered — the rollback / registered-ahead-of-deploy case the
// retired LatestVersion prefetch + 5-minute refresher got wrong.
func TestE2E_GlueCodec_ResolvesOwnVersion_NotLatest(t *testing.T) {
	ctx := context.Background()
	ls := fixtures.NewFlociGlue(ctx, t)
	name := domain.EventUserProvisioned
	v1 := ls.SchemaVersionID(ctx, t, name)

	// Register a BACKWARD-compatible v2 (annotation only).
	var doc map[string]any
	require.NoError(t, json.Unmarshal(eventschema.ByEventType[name], &doc))
	doc["description"] = "v2"
	v2Def, err := json.Marshal(doc)
	require.NoError(t, err)
	v2Out, err := ls.GlueClient.RegisterSchemaVersion(ctx, &glue.RegisterSchemaVersionInput{
		SchemaId:         &gluetypes.SchemaId{RegistryName: aws.String(fixtures.GlueRegistryName), SchemaName: aws.String(name)},
		SchemaDefinition: aws.String(string(v2Def)),
	})
	require.NoError(t, err)
	require.NotEqual(t, v1, aws.ToString(v2Out.SchemaVersionId))

	codec, err := eventbusadapter.NewGlueCodec(ctx, ls.GlueClient, fixtures.GlueRegistryName, []string{name})
	require.NoError(t, err)
	_, got, err := codec.Encode(ctx, name, []byte(`{}`))
	require.NoError(t, err)
	assert.Equal(t, v1, got, "must stamp the version matching the embedded (v1) schema, not latest (v2)")
}

// ── TestE2E_GlueCodec_UnregisteredDefinition_FailsStartup ───────────────────
//
// A deploy that outruns schema registration fails startup instead of
// stamping a wrong version: a registry holding a different definition for
// the name never resolves.
func TestE2E_GlueCodec_UnregisteredDefinition_FailsStartup(t *testing.T) {
	ctx := context.Background()
	ls := fixtures.NewFlociGlue(ctx, t)
	registry := "iam-events-stale"
	_, err := ls.GlueClient.CreateRegistry(ctx, &glue.CreateRegistryInput{RegistryName: aws.String(registry)})
	require.NoError(t, err)
	_, err = ls.GlueClient.CreateSchema(ctx, &glue.CreateSchemaInput{
		RegistryId:       &gluetypes.RegistryId{RegistryName: aws.String(registry)},
		SchemaName:       aws.String(domain.EventUserDeleted),
		DataFormat:       gluetypes.DataFormatJson,
		Compatibility:    gluetypes.CompatibilityBackward,
		SchemaDefinition: aws.String(`{"$schema":"http://json-schema.org/draft-07/schema#","type":"object","additionalProperties":true}`),
	})
	require.NoError(t, err)

	_, err = eventbusadapter.NewGlueCodec(ctx, ls.GlueClient, registry, []string{domain.EventUserDeleted})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "isn't registered yet")
}
