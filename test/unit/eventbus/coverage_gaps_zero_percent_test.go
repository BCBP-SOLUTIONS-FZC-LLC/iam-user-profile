package eventbus_test

// Tests for functions that had 0% coverage:
//   - GlueCodec.WithLogger — simple setter returning *GlueCodec
//   - ValidatingCodec.Decode — delegates to inner.Decode

import (
	"context"
	"encoding/json"
	"testing"

	eventbus "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/pkg/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── GlueCodec.WithLogger ──────────────────────────────────────────────────────

// glueNopLogger satisfies port.Logger for GlueCodec.WithLogger tests.
type glueNopLogger struct{}

func (glueNopLogger) Debug(_ string, _ map[string]any) {}
func (glueNopLogger) Info(_ string, _ map[string]any)  {}
func (glueNopLogger) Warn(_ string, _ map[string]any)  {}
func (glueNopLogger) Error(_ string, _ map[string]any) {}

var _ port.Logger = glueNopLogger{}

// TestGlueCodec_WithLogger_ReturnsSelf verifies that WithLogger returns the
// same *GlueCodec receiver (enabling method chaining) and does not panic.
func TestGlueCodec_WithLogger_ReturnsSelf(t *testing.T) {
	// Build a GlueCodec with no pre-fetched schemas (empty list avoids
	// real AWS calls in the unit-test environment).
	transport := &mockGlueTransport{
		body: validSchemaVersionBody("550e8400-e29b-41d4-a716-446655440000"),
	}
	client := newMockGlueClient(transport)
	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{})
	require.NoError(t, err)

	returned := codec.WithLogger(glueNopLogger{})
	require.NotNil(t, returned, "WithLogger must return a non-nil *GlueCodec")
	assert.Same(t, codec, returned, "WithLogger must return the same receiver")
}

// TestGlueCodec_WithLogger_NilLogger does not panic when passed a nil logger.
func TestGlueCodec_WithLogger_NilLogger(t *testing.T) {
	transport := &mockGlueTransport{
		body: validSchemaVersionBody("550e8400-e29b-41d4-a716-446655440000"),
	}
	client := newMockGlueClient(transport)
	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{})
	require.NoError(t, err)

	assert.NotPanics(t, func() {
		_ = codec.WithLogger(nil)
	})
}

// ── ValidatingCodec.Decode ────────────────────────────────────────────────────

// TestValidatingCodec_Decode_DelegatesToInner verifies that ValidatingCodec.Decode
// delegates to the inner codec unchanged.  The inner codec is NoopCodec, which
// returns the input bytes as json.RawMessage.
func TestValidatingCodec_Decode_DelegatesToInner(t *testing.T) {
	t.Parallel()
	vc, err := eventbus.NewValidatingCodec(events.NoopCodec{})
	require.NoError(t, err)

	payload := json.RawMessage(`{"user_id":"aabbccdd-0000-0000-0000-000000000001"}`)
	decoded, err := vc.Decode(context.Background(), "any-schema-id", []byte(payload))

	require.NoError(t, err)
	assert.Equal(t, payload, decoded, "ValidatingCodec.Decode must delegate to inner (NoopCodec returns bytes unchanged)")
}

// TestValidatingCodec_Decode_PropagatesInnerError verifies that an error from
// the inner codec is propagated back to the caller.
func TestValidatingCodec_Decode_PropagatesInnerError(t *testing.T) {
	t.Parallel()
	inner := failingCodec{err: assert.AnError}
	vc, err := eventbus.NewValidatingCodec(inner)
	require.NoError(t, err)

	_, decodeErr := vc.Decode(context.Background(), "any-schema-id", []byte(`{}`))
	require.Error(t, decodeErr, "ValidatingCodec.Decode must propagate inner codec errors")
	assert.ErrorIs(t, decodeErr, assert.AnError)
}

// TestNewValidatingCodec_WithNilInner_DefaultsToNoopCodec verifies that
// passing nil as inner results in no panic and the codec behaves as a
// NoopCodec for Decode.
func TestNewValidatingCodec_WithNilInner_DefaultsToNoopCodec(t *testing.T) {
	t.Parallel()
	vc, err := eventbus.NewValidatingCodec(nil) // nil → defaults to NoopCodec
	require.NoError(t, err)
	require.NotNil(t, vc)

	payload := []byte(`{"key":"value"}`)
	decoded, err := vc.Decode(context.Background(), "", payload)
	require.NoError(t, err)
	assert.Equal(t, json.RawMessage(payload), decoded)
}
