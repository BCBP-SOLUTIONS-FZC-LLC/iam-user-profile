package eventbus_test

// Tests for functions that had 0% coverage:
//   - ValidatingCodec.Decode — delegates to inner.Decode

import (
	"context"
	"encoding/json"
	"testing"

	eventbus "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
