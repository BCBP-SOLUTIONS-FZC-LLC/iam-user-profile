package events_test

import (
	"context"
	"testing"

	eventbus "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
)

// noopInner is a codec that records calls and passes bytes through unchanged.
type noopInner struct {
	called string
}

func (n *noopInner) Encode(_ context.Context, schemaName string, payload []byte) ([]byte, string, error) {
	n.called = schemaName
	return payload, "", nil
}

func newCodec(t *testing.T) (*eventbus.ValidatingCodec, *noopInner) {
	t.Helper()
	inner := &noopInner{}
	vc, err := eventbus.NewValidatingCodec(inner)
	if err != nil {
		t.Fatalf("NewValidatingCodec: %v", err)
	}
	return vc, inner
}

func TestValidatingCodec_ValidPayload_PassesThrough(t *testing.T) {
	t.Parallel()
	vc, inner := newCodec(t)
	payload := []byte(`{"user_id":"550e8400-e29b-41d4-a716-446655440000","email":"alice@example.com","source":"local","created_at":"2024-01-01T00:00:00Z"}`)

	out, _, err := vc.Encode(context.Background(), "user.provisioned", payload)
	if err != nil {
		t.Fatalf("expected no error for valid payload, got: %v", err)
	}
	if string(out) != string(payload) {
		t.Errorf("inner received modified payload; want original bytes")
	}
	if inner.called != "user.provisioned" {
		t.Errorf("inner.Encode called with %q; want %q", inner.called, "user.provisioned")
	}
}

func TestValidatingCodec_MissingRequiredField_ReturnsError(t *testing.T) {
	t.Parallel()
	vc, inner := newCodec(t)
	// user.provisioned requires user_id, email, source, created_at
	payload := []byte(`{"user_id":"550e8400-e29b-41d4-a716-446655440000"}`)

	_, _, err := vc.Encode(context.Background(), "user.provisioned", payload)
	if err == nil {
		t.Fatal("expected error for payload missing required fields, got nil")
	}
	if inner.called != "" {
		t.Error("inner.Encode must not be called when validation fails")
	}
}

func TestValidatingCodec_UnknownSchema_ReturnsError(t *testing.T) {
	t.Parallel()
	// ValidatingCodec is fail-closed: an unregistered event type is rejected
	// rather than passed through. This prevents a new event type added to
	// domain/events.go from being silently published without a schema.
	vc, inner := newCodec(t)
	payload := []byte(`{"anything":"goes"}`)

	_, _, err := vc.Encode(context.Background(), "user.unknown.future", payload)
	if err == nil {
		t.Fatal("expected error for unregistered schema, got nil")
	}
	if inner.called != "" {
		t.Error("inner.Encode must not be called when schema lookup fails")
	}
}

func TestValidatingCodec_InvalidJSON_ReturnsError(t *testing.T) {
	t.Parallel()
	vc, _ := newCodec(t)
	payload := []byte(`not-json`)

	_, _, err := vc.Encode(context.Background(), "user.provisioned", payload)
	if err == nil {
		t.Fatal("expected unmarshal error for non-JSON payload, got nil")
	}
}

func TestValidatingCodec_AdditionalProperties_AllowedForEvolution(t *testing.T) {
	t.Parallel()
	vc, inner := newCodec(t)
	// Schemas use additionalProperties: true so new fields can be added without
	// breaking the ValidatingCodec during schema evolution (consumers ignore unknown fields).
	payload := []byte(`{"user_id":"550e8400-e29b-41d4-a716-446655440000","email":"alice@example.com","source":"local","created_at":"2024-01-01T00:00:00Z","future_field":"allowed"}`)

	_, _, err := vc.Encode(context.Background(), "user.provisioned", payload)
	if err != nil {
		t.Fatalf("additional properties must be allowed for schema evolution, got: %v", err)
	}
	if inner.called != "user.provisioned" {
		t.Errorf("inner.Encode called with %q; want %q", inner.called, "user.provisioned")
	}
}
