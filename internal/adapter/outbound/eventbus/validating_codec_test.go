package eventbus

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/eventschema"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
)

func TestNewValidatingCodec_CompilesAllEmbeddedSchemas(t *testing.T) {
	c, err := NewValidatingCodec(events.NoopCodec{})
	require.NoError(t, err)
	assert.Len(t, c.schemas, len(eventschema.ByEventType))
}

func TestValidatingCodec_Encode_ValidPayloadPasses(t *testing.T) {
	c, err := NewValidatingCodec(events.NoopCodec{})
	require.NoError(t, err)

	payload := []byte(`{"user_id":"aabbccdd-0000-0000-0000-000000000001","email":"test@example.com","source":"local","created_at":"2024-01-01T00:00:00Z"}`)
	out, _, err := c.Encode(context.Background(), "UserProvisioned", payload)
	require.NoError(t, err)
	assert.Equal(t, payload, out)
}

func TestValidatingCodec_Encode_MissingRequiredFieldFailsClosed(t *testing.T) {
	c, err := NewValidatingCodec(events.NoopCodec{})
	require.NoError(t, err)

	payload := []byte(`{"user_id":"aabbccdd-0000-0000-0000-000000000001"}`)
	_, _, err = c.Encode(context.Background(), "UserProvisioned", payload)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "UserProvisioned")
}

func TestValidatingCodec_Encode_MalformedJSONFailsClosed(t *testing.T) {
	c, err := NewValidatingCodec(events.NoopCodec{})
	require.NoError(t, err)

	_, _, err = c.Encode(context.Background(), "UserProvisioned", []byte(`not json`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not JSON")
}

func TestValidatingCodec_Encode_UnregisteredEventTypeFailsClosed(t *testing.T) {
	c, err := NewValidatingCodec(events.NoopCodec{})
	require.NoError(t, err)

	_, _, err = c.Encode(context.Background(), "TenantRoleGranted", []byte(`{"anything":"goes"}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no schema registered")
}

// recordingCodec counts Encode calls and keeps the last payload, so a test can
// prove whether validation let a payload through to the inner codec.
type recordingCodec struct {
	events.NoopCodec
	calls int
	last  []byte
}

func (r *recordingCodec) Encode(ctx context.Context, eventType string, payload json.RawMessage) ([]byte, string, error) {
	r.calls++
	r.last = append([]byte(nil), payload...)
	return r.NoopCodec.Encode(ctx, eventType, payload)
}

// VC-02: a UserProvisioned payload that is valid except for a missing email is
// rejected, fail-closed, before it reaches the inner codec.
func TestValidatingCodec_MissingRequiredField_ReturnsError(t *testing.T) {
	inner := &recordingCodec{}
	c, err := NewValidatingCodec(inner)
	require.NoError(t, err)

	// Control: the same payload WITH email passes and reaches the inner codec.
	full := []byte(`{"user_id":"aabbccdd-0000-0000-0000-000000000001","email":"test@example.com","source":"local","created_at":"2024-01-01T00:00:00Z"}`)
	_, _, err = c.Encode(context.Background(), "UserProvisioned", full)
	require.NoError(t, err)
	require.Equal(t, 1, inner.calls)

	noEmail := []byte(`{"user_id":"aabbccdd-0000-0000-0000-000000000001","source":"local","created_at":"2024-01-01T00:00:00Z"}`)
	out, _, err := c.Encode(context.Background(), "UserProvisioned", noEmail)
	require.Error(t, err)
	assert.Nil(t, out)
	assert.Contains(t, err.Error(), "UserProvisioned")
	assert.Contains(t, err.Error(), "email", "the error names the missing field")
	assert.Equal(t, 1, inner.calls, "the invalid payload never reaches the inner codec")
}

// VC-05: schemas are open (additionalProperties: true) — a payload with a new,
// unknown field is accepted and passed through unchanged (schema evolution).
func TestValidatingCodec_AdditionalProperties_AllowedForEvolution(t *testing.T) {
	inner := &recordingCodec{}
	c, err := NewValidatingCodec(inner)
	require.NoError(t, err)

	payload := []byte(`{"user_id":"aabbccdd-0000-0000-0000-000000000001","email":"test@example.com","source":"local","created_at":"2024-01-01T00:00:00Z","future_field":{"added_in":"v2"}}`)
	out, _, err := c.Encode(context.Background(), "UserProvisioned", payload)
	require.NoError(t, err, "an extra property must not cause rejection")
	assert.Equal(t, payload, out)
	assert.Equal(t, 1, inner.calls)
	assert.JSONEq(t, string(payload), string(inner.last), "the extra field is passed through unchanged")
}
