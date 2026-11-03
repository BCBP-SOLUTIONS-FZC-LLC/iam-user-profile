package glueformat_test

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/glueformat"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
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

// TestGoldenUserAvailabilityChangedGlueFrame_RoundTrip pins the cross-service
// wire contract: the golden Glue-framed fixture produced by
// fixtures.GoldenUserAvailabilityChangedGlueFrame decodes back to the
// canonical OOO payload via both our StripHeader and platform-events'
// GlueDecodeCodec (the codec the Workflow service consumer uses).
func TestGoldenUserAvailabilityChangedGlueFrame_RoundTrip(t *testing.T) {
	frame := fixtures.GoldenUserAvailabilityChangedGlueFrame(fixtures.GoldenSchemaVersionID)

	require.GreaterOrEqual(t, len(frame), glueformat.HeaderSize)
	assert.Equal(t, glueformat.HeaderVersion, frame[0], "Glue magic byte must be 0x03")
	assert.Equal(t, glueformat.NoCompression, frame[1], "compression byte must be 0x00")

	// Strip with our glueformat package
	stripped, err := glueformat.StripHeader(frame)
	require.NoError(t, err)

	// Strip with platform-events' GlueDecodeCodec (what the Workflow consumer uses)
	decoded, err := (events.GlueDecodeCodec{}).Decode(context.Background(), "any", frame)
	require.NoError(t, err)
	assert.Equal(t, []byte(stripped), []byte(decoded), "both decoders must strip the same bytes")

	// Stripped payload must match the canonical golden JSON
	assert.Equal(t, []byte(fixtures.GoldenUserAvailabilityChangedPayloadJSON()), []byte(stripped))
}

// TestGoldenUserAvailabilityChangedGlueFrame_MatchesTestdata ensures the
// testdata/golden_user_availability_changed_ooo_glue_frame.b64 file never
// drifts from what GoldenUserAvailabilityChangedGlueFrame produces. If this
// fails, regenerate with:
//
//	go run test/fixtures/gen_golden_frame/main.go > \
//	  test/fixtures/testdata/golden_user_availability_changed_ooo_glue_frame.b64
func TestGoldenUserAvailabilityChangedGlueFrame_MatchesTestdata(t *testing.T) {
	raw, err := os.ReadFile("../../fixtures/testdata/golden_user_availability_changed_ooo_glue_frame.b64")
	require.NoError(t, err)

	fromFile, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	require.NoError(t, err)

	live := fixtures.GoldenUserAvailabilityChangedGlueFrame(fixtures.GoldenSchemaVersionID)
	assert.Equal(t, fromFile, live,
		"testdata b64 file is stale — regenerate it from GoldenUserAvailabilityChangedGlueFrame(GoldenSchemaVersionID)")
}
