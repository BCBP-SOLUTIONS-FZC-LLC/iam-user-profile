package glueformat_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/glueformat"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
)

// TestPrependHeader_DecodesWithPlatformGlueDecodeCodec pins wire
// compatibility between this service's publish-side header and
// platform-events' decode-only GlueDecodeCodec, which the inbound SQS
// consumers use (and every other platform consumer of iam.user.events).
func TestPrependHeader_DecodesWithPlatformGlueDecodeCodec(t *testing.T) {
	payload := []byte(`{"tenant_id":"abc"}`)
	encoded, err := glueformat.PrependHeader(uuid.New().String(), payload)
	require.NoError(t, err)

	decoded, err := (events.GlueDecodeCodec{}).Decode(context.Background(), "any-schema-id", encoded)
	require.NoError(t, err)
	assert.Equal(t, payload, []byte(decoded))
}

func TestStripHeader_TooShort_ReturnsError(t *testing.T) {
	_, err := glueformat.StripHeader([]byte{0x03, 0x00, 0x01})
	require.Error(t, err)
}

func TestStripHeader_WrongVersionByte_ReturnsError(t *testing.T) {
	encoded, err := glueformat.PrependHeader(uuid.New().String(), []byte(`{}`))
	require.NoError(t, err)
	encoded[0] = 0x99 // wrong version byte

	_, err = glueformat.StripHeader(encoded)
	require.Error(t, err)
}

func TestPrependHeader_InvalidUUID_ReturnsError(t *testing.T) {
	_, err := glueformat.PrependHeader("not-a-valid-uuid", []byte(`{}`))
	require.Error(t, err)
}

func TestPrependHeader_StripHeader_RoundTrip(t *testing.T) {
	id := uuid.New().String()
	payload := []byte(`{"user_id":"abc"}`)

	encoded, err := glueformat.PrependHeader(id, payload)
	require.NoError(t, err)
	require.Len(t, encoded, glueformat.HeaderSize+len(payload))
	assert.Equal(t, glueformat.HeaderVersion, encoded[0])
	assert.Equal(t, glueformat.NoCompression, encoded[1])

	decoded, err := glueformat.StripHeader(encoded)
	require.NoError(t, err)
	assert.Equal(t, payload, []byte(decoded))
}
