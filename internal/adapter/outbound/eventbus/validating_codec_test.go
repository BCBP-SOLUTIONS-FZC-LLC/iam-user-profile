package eventbus

import (
	"context"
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
