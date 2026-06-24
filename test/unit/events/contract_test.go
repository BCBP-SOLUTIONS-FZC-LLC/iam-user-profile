// Package events contains contract tests that enforce the iam-user-events JSON Schema
// contract defined in api/asyncapi.yaml. Tests validate both the positive case (a
// valid payload struct serialises to a schema-conformant document) and the negative
// case (a malformed payload is rejected with a descriptive error). Run without Docker
// — no external dependencies required.
package events_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/eventschema"
)

var compiledSchemas eventschema.Compiled

func TestMain(m *testing.M) {
	var err error
	compiledSchemas, err = eventschema.Compile()
	if err != nil {
		panic("eventschema.Compile: " + err.Error())
	}
	m.Run()
}

// ── helpers ──────────────────────────────────────────────────────────────────

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

func assertValid(t *testing.T, eventType string, payload any) {
	t.Helper()
	assert.NoError(t, compiledSchemas.Validate(eventType, marshal(t, payload)))
}

func assertInvalid(t *testing.T, eventType string, payload any) {
	t.Helper()
	assert.Error(t, compiledSchemas.Validate(eventType, marshal(t, payload)))
}

// ── UserProvisioned ───────────────────────────────────────────────────────────

func TestContract_UserProvisioned_Valid(t *testing.T) {
	assertValid(t, domain.EventUserProvisioned, domain.UserProvisionedPayload{
		UserID:    uuid.New(),
		Email:     "alice@example.com",
		Source:    domain.UserSourceLocal,
		CreatedAt: time.Now().UTC(),
	})
}

func TestContract_UserProvisioned_WithUsername(t *testing.T) {
	assertValid(t, domain.EventUserProvisioned, domain.UserProvisionedPayload{
		UserID:    uuid.New(),
		Email:     "bob@example.com",
		Username:  "bob",
		Source:    domain.UserSourceFederated,
		CreatedAt: time.Now().UTC(),
	})
}

func TestContract_UserProvisioned_MissingRequired(t *testing.T) {
	tests := []struct {
		name    string
		payload any
	}{
		{
			name: "missing user_id",
			payload: map[string]any{
				"email":      "alice@example.com",
				"source":     "local",
				"created_at": time.Now().UTC().Format(time.RFC3339),
			},
		},
		{
			name: "missing email",
			payload: map[string]any{
				"user_id":    uuid.New().String(),
				"source":     "local",
				"created_at": time.Now().UTC().Format(time.RFC3339),
			},
		},
		{
			name: "missing source",
			payload: map[string]any{
				"user_id":    uuid.New().String(),
				"email":      "alice@example.com",
				"created_at": time.Now().UTC().Format(time.RFC3339),
			},
		},
		{
			name: "missing created_at",
			payload: map[string]any{
				"user_id": uuid.New().String(),
				"email":   "alice@example.com",
				"source":  "local",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertInvalid(t, domain.EventUserProvisioned, tt.payload)
		})
	}
}

func TestContract_UserProvisioned_InvalidSource(t *testing.T) {
	assertInvalid(t, domain.EventUserProvisioned, map[string]any{
		"user_id":    uuid.New().String(),
		"email":      "alice@example.com",
		"source":     "sso", // not in enum
		"created_at": time.Now().UTC().Format(time.RFC3339),
	})
}

func TestContract_UserProvisioned_AdditionalPropertyAllowed(t *testing.T) {
	// All event schemas declare additionalProperties: true (open-schema contract).
	// CI Pass 5 enforces this: additionalProperties: false is blocked at the schema level.
	// Extra fields must pass so consumers with strict decoders are the only enforcement point.
	assertValid(t, domain.EventUserProvisioned, map[string]any{
		"user_id":    uuid.New().String(),
		"email":      "alice@example.com",
		"source":     "local",
		"created_at": time.Now().UTC().Format(time.RFC3339),
		"extra":      "allowed-by-open-schema",
	})
}

// ── UserUpdated ───────────────────────────────────────────────────────────────

func TestContract_UserUpdated_Valid(t *testing.T) {
	assertValid(t, domain.EventUserUpdated, domain.UserUpdatedPayload{
		UserID:        uuid.New(),
		ChangedFields: []string{domain.FieldDisplayName, domain.FieldTimezone},
	})
}

func TestContract_UserUpdated_EmptyChangedFields(t *testing.T) {
	// May be empty per asyncapi.yaml: "May be empty when only internal flags changed"
	assertValid(t, domain.EventUserUpdated, domain.UserUpdatedPayload{
		UserID:        uuid.New(),
		ChangedFields: []string{},
	})
}

func TestContract_UserUpdated_WithEmail(t *testing.T) {
	email := "newemail@example.com"
	assertValid(t, domain.EventUserUpdated, domain.UserUpdatedPayload{
		UserID:        uuid.New(),
		ChangedFields: []string{domain.FieldEmail},
		Email:         &email,
	})
}

func TestContract_UserUpdated_MissingUserID(t *testing.T) {
	assertInvalid(t, domain.EventUserUpdated, map[string]any{
		"changed_fields": []string{domain.FieldDisplayName},
	})
}

func TestContract_UserUpdated_UnknownChangedField(t *testing.T) {
	assertInvalid(t, domain.EventUserUpdated, map[string]any{
		"user_id":        uuid.New().String(),
		"changed_fields": []string{"unknown_field"}, // not in enum
	})
}

func TestContract_UserUpdated_DuplicateChangedFields(t *testing.T) {
	// uniqueItems: true
	assertInvalid(t, domain.EventUserUpdated, map[string]any{
		"user_id":        uuid.New().String(),
		"changed_fields": []string{domain.FieldEmail, domain.FieldEmail},
	})
}

func TestContract_UserUpdated_AllKnownFields(t *testing.T) {
	assertValid(t, domain.EventUserUpdated, domain.UserUpdatedPayload{
		UserID: uuid.New(),
		ChangedFields: []string{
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
			domain.FieldPreferredModel,
			domain.FieldWritingTone,
			domain.FieldTemplates,
			domain.FieldContextDocuments,
			domain.FieldNotificationPreferences,
		},
	})
}

// ── UserAvailabilityChanged ───────────────────────────────────────────────────

func TestContract_UserAvailabilityChanged_Available(t *testing.T) {
	assertValid(t, domain.EventUserAvailabilityChanged, domain.UserAvailabilityChangedPayload{
		UserID: uuid.New(),
		Status: domain.AvailabilityAvailable,
	})
}

func TestContract_UserAvailabilityChanged_OOO(t *testing.T) {
	from := time.Now().UTC()
	until := from.Add(48 * time.Hour)
	delegate := uuid.New()
	assertValid(t, domain.EventUserAvailabilityChanged, domain.UserAvailabilityChangedPayload{
		UserID:         uuid.New(),
		Status:         domain.AvailabilityOOO,
		OooFrom:        &from,
		OooUntil:       &until,
		DelegateUserID: &delegate,
	})
}

func TestContract_UserAvailabilityChanged_MissingStatus(t *testing.T) {
	assertInvalid(t, domain.EventUserAvailabilityChanged, map[string]any{
		"user_id": uuid.New().String(),
	})
}

func TestContract_UserAvailabilityChanged_InvalidStatus(t *testing.T) {
	assertInvalid(t, domain.EventUserAvailabilityChanged, map[string]any{
		"user_id": uuid.New().String(),
		"status":  "vacation", // not in enum
	})
}

func TestContract_UserAvailabilityChanged_AdditionalPropertyAllowed(t *testing.T) {
	// Open-schema contract: additionalProperties: true on all event schemas.
	assertValid(t, domain.EventUserAvailabilityChanged, map[string]any{
		"user_id": uuid.New().String(),
		"status":  "available",
		"reason":  "allowed-by-open-schema",
	})
}

// ── UserDeleted ───────────────────────────────────────────────────────────────

func TestContract_UserDeleted_Valid(t *testing.T) {
	assertValid(t, domain.EventUserDeleted, domain.UserDeletedPayload{
		UserID:    uuid.New(),
		DeletedAt: time.Now().UTC(),
	})
}

func TestContract_UserDeleted_MissingDeletedAt(t *testing.T) {
	assertInvalid(t, domain.EventUserDeleted, map[string]any{
		"user_id": uuid.New().String(),
	})
}

func TestContract_UserDeleted_MissingUserID(t *testing.T) {
	assertInvalid(t, domain.EventUserDeleted, map[string]any{
		"deleted_at": time.Now().UTC().Format(time.RFC3339),
	})
}

func TestContract_UserDeleted_AdditionalPropertyAllowed(t *testing.T) {
	// Open-schema contract: additionalProperties: true on all event schemas.
	assertValid(t, domain.EventUserDeleted, map[string]any{
		"user_id":    uuid.New().String(),
		"deleted_at": time.Now().UTC().Format(time.RFC3339),
		"tenant_id":  uuid.New().String(),
	})
}

// ── Unknown event type passes through ────────────────────────────────────────

func TestContract_UnknownEventType_PassesThrough(t *testing.T) {
	// Forward-compat: new event types deployed before schemas are added must not be rejected.
	err := compiledSchemas.Validate("user.password.changed", []byte(`{"anything": "goes"}`))
	assert.NoError(t, err)
}
