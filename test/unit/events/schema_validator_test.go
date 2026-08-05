package events_test

import (
	"context"
	"testing"

	eventbus "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
)

func newValidator(t *testing.T) *eventbus.SchemaValidator {
	t.Helper()
	v, err := eventbus.NewSchemaValidator()
	if err != nil {
		t.Fatalf("NewSchemaValidator: %v", err)
	}
	return v
}

func TestSchemaValidator_ValidPayload_PassesThrough(t *testing.T) {
	t.Parallel()
	v := newValidator(t)
	payload := []byte(`{"user_id":"550e8400-e29b-41d4-a716-446655440000","email":"alice@example.com","source":"local","created_at":"2024-01-01T00:00:00Z"}`)

	err := v.Validate(context.Background(), "user.provisioned", payload)
	if err != nil {
		t.Fatalf("expected no error for valid payload, got: %v", err)
	}
}

func TestSchemaValidator_MissingRequiredField_ReturnsError(t *testing.T) {
	t.Parallel()
	v := newValidator(t)
	// user.provisioned requires user_id, email, source, created_at
	payload := []byte(`{"user_id":"550e8400-e29b-41d4-a716-446655440000"}`)

	err := v.Validate(context.Background(), "user.provisioned", payload)
	if err == nil {
		t.Fatal("expected error for payload missing required fields, got nil")
	}
}

func TestSchemaValidator_UnknownSchema_ReturnsError(t *testing.T) {
	t.Parallel()
	// SchemaValidator is fail-closed: an unregistered event type is rejected
	// rather than passed through. This prevents a new event type added to
	// domain/events.go from being silently published without a schema.
	v := newValidator(t)
	payload := []byte(`{"anything":"goes"}`)

	err := v.Validate(context.Background(), "user.unknown.future", payload)
	if err == nil {
		t.Fatal("expected error for unregistered schema, got nil")
	}
}

func TestSchemaValidator_InvalidJSON_ReturnsError(t *testing.T) {
	t.Parallel()
	v := newValidator(t)
	payload := []byte(`not-json`)

	err := v.Validate(context.Background(), "user.provisioned", payload)
	if err == nil {
		t.Fatal("expected unmarshal error for non-JSON payload, got nil")
	}
}

func TestSchemaValidator_AdditionalProperties_AllowedForEvolution(t *testing.T) {
	t.Parallel()
	v := newValidator(t)
	// Schemas use additionalProperties: true so new fields can be added without
	// breaking SchemaValidator during schema evolution (consumers ignore unknown fields).
	payload := []byte(`{"user_id":"550e8400-e29b-41d4-a716-446655440000","email":"alice@example.com","source":"local","created_at":"2024-01-01T00:00:00Z","future_field":"allowed"}`)

	err := v.Validate(context.Background(), "user.provisioned", payload)
	if err != nil {
		t.Fatalf("additional properties must be allowed for schema evolution, got: %v", err)
	}
}
