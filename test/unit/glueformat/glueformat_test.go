package glueformat_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/glueformat"
)

// buildGlueHeader constructs a valid [0x03][0x00][16-byte UUID] header
// followed by the given JSON payload, mirroring the wire format
// glueformat.PrependHeader produces.
func buildGlueHeader(payload []byte) []byte {
	id := uuid.New()
	out := make([]byte, 0, 18+len(payload))
	out = append(out, 0x03, 0x00)
	out = append(out, id[:]...)
	out = append(out, payload...)
	return out
}

func TestDecodeCodec_Decode_StripsHeader(t *testing.T) {
	payload := []byte(`{"tenant_id":"abc"}`)
	encoded := buildGlueHeader(payload)

	decoded, err := (glueformat.DecodeCodec{}).Decode(context.Background(), "any-schema-id", encoded)
	require.NoError(t, err)
	assert.Equal(t, payload, []byte(decoded))
}

func TestDecodeCodec_Decode_TooShort_ReturnsError(t *testing.T) {
	_, err := (glueformat.DecodeCodec{}).Decode(context.Background(), "any-schema-id", []byte{0x03, 0x00, 0x01})
	require.Error(t, err)
}

func TestDecodeCodec_Decode_WrongVersionByte_ReturnsError(t *testing.T) {
	encoded := buildGlueHeader([]byte(`{}`))
	encoded[0] = 0x99 // wrong version byte

	_, err := (glueformat.DecodeCodec{}).Decode(context.Background(), "any-schema-id", encoded)
	require.Error(t, err)
}

func TestDecodeCodec_Encode_NotSupported_ReturnsError(t *testing.T) {
	_, _, err := (glueformat.DecodeCodec{}).Encode(context.Background(), "TenantOffboarded", json.RawMessage(`{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "TenantOffboarded")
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
