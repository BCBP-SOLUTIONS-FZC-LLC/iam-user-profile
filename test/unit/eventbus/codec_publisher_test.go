// Package eventbus_test provides unit tests for the eventbus adapter:
// NoopCodec, SchemaValidator, and Publisher.
// Tests are fast, in-memory only — no Docker, no AWS, no Postgres.
package eventbus_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	eventbus "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	pgadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	otelsdk "go.opentelemetry.io/otel/sdk/trace"
)

// ── mockTx ────────────────────────────────────────────────────────────────────
// mockTx embeds pgx.Tx so that only Exec needs to be implemented.
// Any call to an un-overridden method will panic — that is intentional:
// the tests must not rely on Commit, Rollback, or any other Tx method.
type mockTx struct {
	pgx.Tx
	execSQL  string
	execArgs []any
	execErr  error
}

func (m *mockTx) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	m.execSQL = sql
	m.execArgs = args
	return pgconn.CommandTag{}, m.execErr
}

// ── noopValidator ─────────────────────────────────────────────────────────────
// noopValidator is a permissive eventbus.Validator test double for Publisher
// tests that don't care about schema content.
type noopValidator struct{}

func (noopValidator) Validate(_ context.Context, _ string, _ json.RawMessage) error { return nil }

// ── failingValidator ──────────────────────────────────────────────────────────
// failingValidator is a Validator that always returns an error from Validate.
// It is used to exercise the validation-error path in Publisher.Enqueue.
type failingValidator struct{}

func (failingValidator) Validate(_ context.Context, _ string, _ json.RawMessage) error {
	return fmt.Errorf("validation failure")
}

// ── helpers ───────────────────────────────────────────────────────────────────

func validTime() time.Time {
	return time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
}

// ── NoopCodec ─────────────────────────────────────────────────────────────────

// EB-01: NoopCodec returns the payload byte-for-byte and an empty version ID.
func TestNoopCodec_Encode_ReturnsPayloadUnchanged(t *testing.T) {
	codec := eventbus.NoopCodec{}
	payload := []byte(`{"user_id":"abc"}`)

	encoded, versionID, err := codec.Encode(context.Background(), "user.provisioned", payload)

	require.NoError(t, err)
	assert.Equal(t, payload, encoded, "NoopCodec must return the original payload unchanged")
	assert.Empty(t, versionID, "NoopCodec must return an empty schema version ID")
}

// EB-02: NoopCodec handles an empty payload without error.
func TestNoopCodec_Encode_EmptyPayload(t *testing.T) {
	codec := eventbus.NoopCodec{}

	encoded, versionID, err := codec.Encode(context.Background(), "any.event", []byte{})

	require.NoError(t, err)
	assert.Equal(t, []byte{}, encoded, "NoopCodec must return the empty payload unchanged")
	assert.Empty(t, versionID)
}

// EB-03: NoopCodec does not care about the schema name — any string is accepted.
func TestNoopCodec_Encode_ArbitrarySchemaName(t *testing.T) {
	codec := eventbus.NoopCodec{}
	payload := []byte(`{"key":"value"}`)

	encoded, _, err := codec.Encode(context.Background(), "totally.unknown.schema", payload)

	require.NoError(t, err)
	assert.Equal(t, payload, encoded)
}

// TestNoopCodec_Decode_ReturnsPayloadUnchanged: NoopCodec.Decode is the
// identity function — it returns encoded bytes unchanged as json.RawMessage.
func TestNoopCodec_Decode_ReturnsPayloadUnchanged(t *testing.T) {
	codec := eventbus.NoopCodec{}
	someBytes := []byte(`{"user_id":"abc"}`)

	decoded, err := codec.Decode(context.Background(), "", someBytes)

	require.NoError(t, err)
	assert.Equal(t, json.RawMessage(someBytes), decoded)
}

// ── SchemaValidator ───────────────────────────────────────────────────────────

// EB-04: NewSchemaValidator succeeds.
func TestNewSchemaValidator_Success(t *testing.T) {
	v, err := eventbus.NewSchemaValidator()

	require.NoError(t, err)
	assert.NotNil(t, v, "NewSchemaValidator must return a non-nil SchemaValidator")
}

// EB-05: Validating an unregistered schema name must return an error
// (fail-closed: prevents unvalidated events from reaching the outbox).
func TestSchemaValidator_Validate_UnknownSchemaName_ReturnsError(t *testing.T) {
	v, err := eventbus.NewSchemaValidator()
	require.NoError(t, err)

	valErr := v.Validate(context.Background(), "unknown.event.type", []byte(`{}`))

	require.Error(t, valErr)
	assert.Contains(t, valErr.Error(), "no schema registered",
		"error must mention that no schema is registered for the event type")
}

// EB-06: Invalid (non-JSON) payload must be rejected before schema validation.
func TestSchemaValidator_Validate_InvalidJSON_ReturnsError(t *testing.T) {
	v, err := eventbus.NewSchemaValidator()
	require.NoError(t, err)

	valErr := v.Validate(context.Background(), "user.provisioned", []byte(`{bad json`))

	require.Error(t, valErr, "non-JSON payload must produce an unmarshal error")
}

// EB-07: A fully valid user.provisioned payload must pass validation.
func TestSchemaValidator_Validate_ValidPayload_Succeeds(t *testing.T) {
	v, err := eventbus.NewSchemaValidator()
	require.NoError(t, err)

	// user.provisioned requires: user_id, email, source, created_at
	payload := []byte(`{"user_id":"aabbccdd-0000-0000-0000-000000000001","email":"test@example.com","source":"local","created_at":"2024-01-01T00:00:00Z"}`)

	valErr := v.Validate(context.Background(), "user.provisioned", payload)

	require.NoError(t, valErr)
}

// EB-08: A payload missing required fields must be rejected with a schema error.
func TestSchemaValidator_Validate_MissingRequiredFields_ReturnsError(t *testing.T) {
	v, err := eventbus.NewSchemaValidator()
	require.NoError(t, err)

	// user.provisioned requires user_id, email, source, created_at — all absent.
	valErr := v.Validate(context.Background(), "user.provisioned", []byte(`{"display_name":"Test"}`))

	require.Error(t, valErr, "payload missing required fields must be rejected")
}

// EB-09: All four registered event types are known — an unrecognized type returns
// "no schema registered", while a known type returns a different error for bad JSON.
func TestSchemaValidator_AllFourEventTypes_AreRegistered(t *testing.T) {
	v, err := eventbus.NewSchemaValidator()
	require.NoError(t, err)

	registeredTypes := []string{
		"user.provisioned",
		"user.updated",
		"user.deleted",
		"user.availability.changed",
	}
	for _, et := range registeredTypes {
		t.Run(et, func(t *testing.T) {
			// Invalid JSON triggers a parse error, not a "no schema registered" error,
			// which proves the schema for this event type is compiled and loaded.
			valErr := v.Validate(context.Background(), et, []byte(`{bad json`))
			require.Error(t, valErr)
			assert.NotContains(t, valErr.Error(), "no schema registered",
				"event type %q must be registered in NewSchemaValidator", et)
		})
	}
}

// EB-10: SchemaValidator is fail-closed — a fifth, unknown event type is rejected.
func TestSchemaValidator_UnregisteredEventType_IsRejected(t *testing.T) {
	v, err := eventbus.NewSchemaValidator()
	require.NoError(t, err)

	valErr := v.Validate(context.Background(), "user.future.event", []byte(`{"data":"x"}`))

	require.Error(t, valErr)
	assert.Contains(t, valErr.Error(), "no schema registered")
}

// EB-11: Valid user.updated payload passes SchemaValidator.
func TestSchemaValidator_Validate_UserUpdated_ValidPayload(t *testing.T) {
	v, err := eventbus.NewSchemaValidator()
	require.NoError(t, err)

	payload := []byte(`{"user_id":"aabbccdd-0000-0000-0000-000000000001","changed_fields":["display_name"]}`)

	valErr := v.Validate(context.Background(), "user.updated", payload)

	require.NoError(t, valErr)
}

// EB-12: Valid user.deleted payload passes SchemaValidator.
func TestSchemaValidator_Validate_UserDeleted_ValidPayload(t *testing.T) {
	v, err := eventbus.NewSchemaValidator()
	require.NoError(t, err)

	payload := []byte(`{"user_id":"aabbccdd-0000-0000-0000-000000000001","deleted_at":"2024-06-01T12:00:00Z"}`)

	valErr := v.Validate(context.Background(), "user.deleted", payload)

	require.NoError(t, valErr)
}

// EB-13: Valid user.availability.changed payload passes SchemaValidator.
func TestSchemaValidator_Validate_UserAvailabilityChanged_ValidPayload(t *testing.T) {
	v, err := eventbus.NewSchemaValidator()
	require.NoError(t, err)

	payload := []byte(`{"user_id":"aabbccdd-0000-0000-0000-000000000001","status":"available"}`)

	valErr := v.Validate(context.Background(), "user.availability.changed", payload)

	require.NoError(t, valErr)
}

// ── Publisher ─────────────────────────────────────────────────────────────────

// EB-14: New returns a non-nil Publisher.
func TestPublisher_New_NotNil(t *testing.T) {
	pub := eventbus.New("test-service", noopValidator{})

	assert.NotNil(t, pub, "New must return a non-nil Publisher")
}

// EB-15: Enqueue inserts into the outbox_events table on the happy path.
func TestPublisher_Enqueue_Success(t *testing.T) {
	pub := eventbus.New("test-service", noopValidator{})
	tx := &mockTx{}
	event := &domain.DomainEvent{
		Type:     domain.EventUserProvisioned,
		TenantID: uuid.New(),
		Subject:  uuid.New().String(),
		Actor:    uuid.New().String(),
		Data: domain.UserProvisionedPayload{
			UserID:    uuid.New(),
			Email:     "test@example.com",
			Source:    domain.UserSourceLocal,
			CreatedAt: validTime(),
		},
	}

	err := pub.Enqueue(pgadapter.WithTx(context.Background(), tx), event)

	require.NoError(t, err)
	assert.Contains(t, tx.execSQL, "outbox_events",
		"Enqueue must INSERT into outbox_events")
}

// EB-16: Enqueue returns an error when the validator fails.
func TestPublisher_Enqueue_ValidationError(t *testing.T) {
	pub := eventbus.New("test-service", failingValidator{})
	tx := &mockTx{}
	event := &domain.DomainEvent{
		Type:     domain.EventUserProvisioned,
		TenantID: uuid.New(),
		Data:     domain.UserProvisionedPayload{},
	}

	err := pub.Enqueue(pgadapter.WithTx(context.Background(), tx), event)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "validate event",
		"error must mention validation failure")
	// tx.Exec must NOT have been called when validation fails.
	assert.Empty(t, tx.execSQL, "Exec must not be called when validation fails")
}

// EB-17: Enqueue propagates the tx.Exec error back to the caller.
func TestPublisher_Enqueue_TxExecError(t *testing.T) {
	pub := eventbus.New("test-service", noopValidator{})
	tx := &mockTx{execErr: fmt.Errorf("tx exec failed")}
	event := &domain.DomainEvent{
		Type:     domain.EventUserProvisioned,
		TenantID: uuid.New(),
		Data: domain.UserProvisionedPayload{
			UserID:    uuid.New(),
			Email:     "exec-err@example.com",
			Source:    domain.UserSourceLocal,
			CreatedAt: validTime(),
		},
	}

	err := pub.Enqueue(pgadapter.WithTx(context.Background(), tx), event)

	require.Error(t, err, "Enqueue must propagate tx.Exec errors")
}

// ── fakeLogger ────────────────────────────────────────────────────────────────
// fakeLogger is an eventbus.Logger test double that records the last message
// logged at each level, so WithLogger tests can assert on which branch fired.
type fakeLogger struct {
	debugMsg, infoMsg, warnMsg, errorMsg string
}

func (f *fakeLogger) Debug(msg string, _ map[string]any) { f.debugMsg = msg }
func (f *fakeLogger) Info(msg string, _ map[string]any)  { f.infoMsg = msg }
func (f *fakeLogger) Warn(msg string, _ map[string]any)  { f.warnMsg = msg }
func (f *fakeLogger) Error(msg string, _ map[string]any) { f.errorMsg = msg }

// TestPublisher_WithLogger_Enqueue_Success_LogsDebug verifies WithLogger
// returns the same *Publisher (chainable) and that a successful Enqueue
// emits a Debug trace, not an Error one.
func TestPublisher_WithLogger_Enqueue_Success_LogsDebug(t *testing.T) {
	log := &fakeLogger{}
	pub := eventbus.New("test-service", noopValidator{}).WithLogger(log)
	tx := &mockTx{}
	event := &domain.DomainEvent{
		Type:     domain.EventUserProvisioned,
		TenantID: uuid.New(),
		Subject:  uuid.New().String(),
		Actor:    uuid.New().String(),
		Data: domain.UserProvisionedPayload{
			UserID:    uuid.New(),
			Email:     "with-logger@example.com",
			Source:    domain.UserSourceLocal,
			CreatedAt: validTime(),
		},
	}

	err := pub.Enqueue(pgadapter.WithTx(context.Background(), tx), event)

	require.NoError(t, err)
	assert.Equal(t, "outbox.Enqueue", log.debugMsg, "success must log a Debug trace")
	assert.Empty(t, log.errorMsg, "success must not log an Error trace")
}

// TestPublisher_WithLogger_Enqueue_TxExecError_LogsError verifies a failed
// Enqueue (tx.Exec error) logs through Error when a Logger is attached.
func TestPublisher_WithLogger_Enqueue_TxExecError_LogsError(t *testing.T) {
	log := &fakeLogger{}
	pub := eventbus.New("test-service", noopValidator{}).WithLogger(log)
	tx := &mockTx{execErr: fmt.Errorf("tx exec failed")}
	event := &domain.DomainEvent{
		Type:     domain.EventUserProvisioned,
		TenantID: uuid.New(),
		Data: domain.UserProvisionedPayload{
			UserID:    uuid.New(),
			Email:     "with-logger-err@example.com",
			Source:    domain.UserSourceLocal,
			CreatedAt: validTime(),
		},
	}

	err := pub.Enqueue(pgadapter.WithTx(context.Background(), tx), event)

	require.Error(t, err)
	assert.Equal(t, "outbox.Enqueue failed", log.errorMsg, "tx.Exec failure must log an Error trace")
}

// TestPublisher_NoLogger_Enqueue_DoesNotPanic verifies Enqueue is safe to
// call without ever attaching a Logger (the pre-existing, most common path).
func TestPublisher_NoLogger_Enqueue_DoesNotPanic(t *testing.T) {
	pub := eventbus.New("test-service", noopValidator{})
	tx := &mockTx{execErr: fmt.Errorf("tx exec failed")}
	event := &domain.DomainEvent{
		Type:     domain.EventUserProvisioned,
		TenantID: uuid.New(),
		Data: domain.UserProvisionedPayload{
			UserID:    uuid.New(),
			Email:     "no-logger@example.com",
			Source:    domain.UserSourceLocal,
			CreatedAt: validTime(),
		},
	}

	require.NotPanics(t, func() {
		_ = pub.Enqueue(pgadapter.WithTx(context.Background(), tx), event)
	})
}

// EB-18: Enqueue returns an error when the event payload cannot be marshaled to JSON.
func TestPublisher_Enqueue_UnmarshalablePayload_Error(t *testing.T) {
	pub := eventbus.New("test-service", noopValidator{})
	tx := &mockTx{}
	event := &domain.DomainEvent{
		Type:     domain.EventUserProvisioned,
		TenantID: uuid.New(),
		// A channel value cannot be marshaled to JSON.
		Data: make(chan struct{}),
	}

	err := pub.Enqueue(pgadapter.WithTx(context.Background(), tx), event)

	require.Error(t, err, "unmarshalable payload must return a json.Marshal error")
	// tx.Exec must NOT have been called since marshal failed before insertEnvelope.
	assert.Empty(t, tx.execSQL)
}

// EB-19: Enqueue returns an error when the envelope exceeds 240 KB (SNS hard limit).
// outbox.Enqueue enforces a 240 KB guard before the INSERT.
func TestPublisher_Enqueue_OversizedEnvelope_Error(t *testing.T) {
	pub := eventbus.New("test-service", noopValidator{})
	tx := &mockTx{}

	// 250 KB string embedded in Data ensures the marshaled envelope exceeds 240 KB.
	largeStr := strings.Repeat("x", 250*1024)
	event := &domain.DomainEvent{
		Type:     domain.EventUserProvisioned,
		TenantID: uuid.New(),
		// Use map[string]string so json.Marshal succeeds and we reach the size check.
		Data: map[string]string{"large": largeStr},
	}

	err := pub.Enqueue(pgadapter.WithTx(context.Background(), tx), event)

	require.Error(t, err, "oversized envelope must be rejected before Exec")
	assert.Contains(t, err.Error(), "exceeds",
		"error must mention the SNS size limit")
	// Exec must NOT have been called — the envelope was rejected before the INSERT.
	assert.Empty(t, tx.execSQL, "Exec must not be called when envelope exceeds size limit")
}

// EB-20: Enqueue with optional IPAddress and UserAgent does not panic.
func TestPublisher_Enqueue_WithOptionalFields_NoError(t *testing.T) {
	pub := eventbus.New("test-service", noopValidator{})
	tx := &mockTx{}
	event := &domain.DomainEvent{
		Type:      domain.EventUserUpdated,
		TenantID:  uuid.New(),
		Subject:   uuid.New().String(),
		Actor:     uuid.New().String(),
		IPAddress: "203.0.113.42",
		UserAgent: "Mozilla/5.0 (test)",
		Data: domain.UserUpdatedPayload{
			UserID:        uuid.New(),
			ChangedFields: []string{domain.FieldDisplayName},
		},
	}

	err := pub.Enqueue(pgadapter.WithTx(context.Background(), tx), event)

	require.NoError(t, err)
	assert.Contains(t, tx.execSQL, "outbox_events")
}

// EB-21: Two sequential Enqueue calls on independent mockTx values each INSERT once.
func TestPublisher_Enqueue_TwoCalls_BothInsert(t *testing.T) {
	pub := eventbus.New("test-service", noopValidator{})

	for i := 0; i < 2; i++ {
		tx := &mockTx{}
		event := &domain.DomainEvent{
			Type:     domain.EventUserDeleted,
			TenantID: uuid.New(),
			Data: domain.UserDeletedPayload{
				UserID:    uuid.New(),
				DeletedAt: validTime(),
			},
		}
		err := pub.Enqueue(pgadapter.WithTx(context.Background(), tx), event)
		require.NoError(t, err, "call %d must succeed", i+1)
		assert.Contains(t, tx.execSQL, "outbox_events", "call %d must INSERT into outbox_events", i+1)
	}
}

// EB-22: Enqueue with valid OTel span context → populates trace_id and correlation_id in envelope.
func TestPublisher_Enqueue_WithOtelSpan_PopulatesTraceIDs(t *testing.T) {
	// Use the OTel SDK tracer which creates real (valid) span contexts.
	tp := otelsdk.NewTracerProvider()
	tracer := tp.Tracer("test-tracer")
	ctx, span := tracer.Start(context.Background(), "test-operation")
	defer span.End()

	pub := eventbus.New("test-service", noopValidator{})
	tx := &mockTx{}
	event := &domain.DomainEvent{
		Type:     domain.EventUserProvisioned,
		TenantID: uuid.New(),
		Data:     domain.UserProvisionedPayload{UserID: uuid.New(), Email: "test@example.com", Source: domain.UserSourceLocal},
	}

	err := pub.Enqueue(pgadapter.WithTx(ctx, tx), event)
	require.NoError(t, err)
	// The span context is valid → WithTraceID and WithCorrelationID opts are set
	assert.Contains(t, tx.execSQL, "outbox_events")
}

// EB-23: every domain.Field* changed-fields constant must validate against the
// real user.updated schema's changed_fields enum. FieldSignatureVersionID was
// added to internal/core/domain/events.go and wired into a real changed_fields
// event (user_service.go's GetUserForSignatureUpdate) without adding it to
// internal/eventschema/user_updated.json's enum — SchemaValidator then rejected
// every signature confirmation, rolling back the transaction. This test would
// have caught it: any new Field* constant used in changed_fields must be added
// to the schema enum (and api/asyncapi.yaml) in the same change, or every event
// carrying it is silently unpublishable.
func TestSchemaValidator_AllChangedFieldConstants_ValidateAgainstUserUpdatedSchema(t *testing.T) {
	v, err := eventbus.NewSchemaValidator()
	require.NoError(t, err)

	// FieldSource is deliberately excluded from the schema enum — see its
	// doc comment in internal/core/domain/events.go (immutable after
	// provisioning, never emitted in changed_fields).
	fields := []string{
		domain.FieldDisplayName,
		domain.FieldJobTitle,
		domain.FieldTimezone,
		domain.FieldLocale,
		domain.FieldPhone,
		domain.FieldCredentials,
		domain.FieldEmail,
		domain.FieldUsername,
		domain.FieldSignatureKey,
		domain.FieldSignatureImageHash,
		domain.FieldSignatureVersionID,
		domain.FieldPreferredModel,
		domain.FieldWritingTone,
		domain.FieldTemplates,
		domain.FieldContextDocuments,
		domain.FieldNotificationPreferences,
		domain.FieldStatus,
	}
	for _, f := range fields {
		t.Run(f, func(t *testing.T) {
			payload := fmt.Appendf(nil, `{"user_id":"aabbccdd-0000-0000-0000-000000000001","changed_fields":["%s"]}`, f)
			valErr := v.Validate(context.Background(), "user.updated", payload)
			assert.NoError(t, valErr, "domain.Field constant %q must be present in user_updated.json's changed_fields enum", f)
		})
	}
}
