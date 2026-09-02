package eventbus_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	eventbus "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/eventbus"
)

// ── mock HTTP transport ───────────────────────────────────────────────────────

// mockGlueTransport intercepts all HTTP calls and returns a predefined response.
// callCount is protected by a mutex because StartRefresher calls RoundTrip from a goroutine.
type mockGlueTransport struct {
	mu         sync.Mutex
	statusCode int
	body       string
	callCount  int
}

func (t *mockGlueTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	t.mu.Lock()
	t.callCount++
	statusCode := t.statusCode
	body := t.body
	if statusCode == 0 {
		statusCode = http.StatusOK
	}
	t.mu.Unlock()
	resp := &http.Response{
		StatusCode: statusCode,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
	return resp, nil
}

func (t *mockGlueTransport) getCallCount() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.callCount
}

func (t *mockGlueTransport) setBody(body string) {
	t.mu.Lock()
	t.body = body
	t.mu.Unlock()
}

// validSchemaVersionBody returns a valid GetSchemaVersion response JSON.
func validSchemaVersionBody(versionID string) string {
	return fmt.Sprintf(`{"SchemaVersionId":"%s","Status":"AVAILABLE","SchemaArn":"arn:aws:glue:us-east-1:000000000000:schema/registry/schema"}`, versionID)
}

// newMockGlueClient creates a glue.Client backed by the given transport.
func newMockGlueClient(transport *mockGlueTransport) *glue.Client {
	cfg, _ := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider("test", "test", ""),
		),
		awsconfig.WithHTTPClient(&http.Client{Transport: transport}),
	)
	return glue.NewFromConfig(cfg)
}

// ── NewGlueCodec tests ────────────────────────────────────────────────────────

func TestNewGlueCodec_Success(t *testing.T) {
	transport := &mockGlueTransport{
		body: validSchemaVersionBody("550e8400-e29b-41d4-a716-446655440000"),
	}
	client := newMockGlueClient(transport)

	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{"user.provisioned"})
	require.NoError(t, err)
	assert.NotNil(t, codec)
	assert.Equal(t, 1, transport.getCallCount(), "should call GetSchemaVersion once per schema name")
}

func TestNewGlueCodec_MultipleSchemas(t *testing.T) {
	transport := &mockGlueTransport{
		body: validSchemaVersionBody("550e8400-e29b-41d4-a716-446655440001"),
	}
	client := newMockGlueClient(transport)

	schemas := []string{"user.provisioned", "user.updated", "user.deleted", "user.availability.changed"}
	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", schemas)
	require.NoError(t, err)
	assert.NotNil(t, codec)
	assert.Equal(t, len(schemas), transport.getCallCount())
}

func TestNewGlueCodec_APIError_ReturnsError(t *testing.T) {
	transport := &mockGlueTransport{
		statusCode: http.StatusInternalServerError,
		body:       `{"__type":"InternalFailure","message":"internal error"}`,
	}
	client := newMockGlueClient(transport)

	_, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{"user.provisioned"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "prefetch glue schema")
}

// ── GlueCodec.Encode tests ────────────────────────────────────────────────────

func TestGlueCodec_Encode_PrependGlueHeader(t *testing.T) {
	versionID := "550e8400-e29b-41d4-a716-446655440000"
	transport := &mockGlueTransport{body: validSchemaVersionBody(versionID)}
	client := newMockGlueClient(transport)

	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{"user.provisioned"})
	require.NoError(t, err)

	payload := []byte(`{"user_id":"abc"}`)
	encoded, returnedVersionID, err := codec.Encode(context.Background(), "user.provisioned", payload)
	require.NoError(t, err)

	// Verify 18-byte Glue header
	require.GreaterOrEqual(t, len(encoded), 18)
	assert.Equal(t, byte(0x03), encoded[0], "byte 0 must be Glue magic 0x03")
	assert.Equal(t, byte(0x00), encoded[1], "byte 1 must be 0x00 (uncompressed)")

	// Payload follows header unchanged
	assert.Equal(t, payload, encoded[18:])

	// Returned version ID matches
	assert.Equal(t, versionID, returnedVersionID)
}

func TestGlueCodec_Encode_CacheMiss_FetchesVersion(t *testing.T) {
	versionID := "660f9511-f3ac-52e5-b827-557766551111"
	transport := &mockGlueTransport{body: validSchemaVersionBody(versionID)}
	client := newMockGlueClient(transport)

	// Create codec with no pre-fetched schemas (empty list)
	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{})
	require.NoError(t, err)

	// Encode unknown schema — triggers a live fetch (cache miss path)
	payload := []byte(`{}`)
	encoded, gotVersionID, err := codec.Encode(context.Background(), "user.updated", payload)
	require.NoError(t, err)
	assert.Len(t, encoded, 18+len(payload))
	assert.Equal(t, versionID, gotVersionID)
	// fetchVersionID was called once (the cache miss)
	assert.Equal(t, 1, transport.getCallCount())
}

func TestGlueCodec_Encode_UnknownSchema_FetchError(t *testing.T) {
	transport := &mockGlueTransport{
		statusCode: http.StatusNotFound,
		body:       `{"__type":"EntityNotFoundException","message":"schema not found"}`,
	}
	client := newMockGlueClient(transport)

	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{})
	require.NoError(t, err)

	_, _, err = codec.Encode(context.Background(), "no.such.schema", []byte(`{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "get glue schema version")
}

func TestGlueCodec_Encode_InvalidUUIDFromAPI_ReturnsError(t *testing.T) {
	// Return a response with an invalid UUID to trigger prependGlueHeader error.
	transport := &mockGlueTransport{
		body: `{"SchemaVersionId":"not-a-valid-uuid","Status":"AVAILABLE"}`,
	}
	client := newMockGlueClient(transport)

	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{})
	require.NoError(t, err)

	_, _, err = codec.Encode(context.Background(), "user.provisioned", []byte(`{}`))
	require.Error(t, err)
}

// ── GlueCodec.StartRefresher tests ───────────────────────────────────────────

func TestGlueCodec_StartRefresher_RunsAndRefreshesCache(t *testing.T) {
	versionID1 := "550e8400-e29b-41d4-a716-446655440000"
	versionID2 := "660f9511-f3ac-52e5-b827-557766551111"
	transport := &mockGlueTransport{}
	transport.setBody(validSchemaVersionBody(versionID1))

	client := newMockGlueClient(transport)
	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{"user.provisioned"})
	require.NoError(t, err)
	callsAfterInit := transport.getCallCount()

	// Update body so refresher gets a different version.
	transport.setBody(validSchemaVersionBody(versionID2))

	ctx, cancel := context.WithCancel(context.Background())
	codec.StartRefresher(ctx, 10*time.Millisecond)

	// Let the refresher run at least once.
	time.Sleep(50 * time.Millisecond)
	cancel()
	time.Sleep(20 * time.Millisecond) // let goroutine exit

	assert.Greater(t, transport.getCallCount(), callsAfterInit,
		"refresher must have called GetSchemaVersion at least once")
}

func TestGlueCodec_StartRefresher_ExitsOnContextCancel(t *testing.T) {
	transport := &mockGlueTransport{body: validSchemaVersionBody("550e8400-e29b-41d4-a716-446655440000")}
	client := newMockGlueClient(transport)
	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{"user.provisioned"})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	codec.StartRefresher(ctx, time.Hour) // very long interval
	cancel()                             // should cause goroutine to exit
	time.Sleep(20 * time.Millisecond)    // wait for goroutine cleanup
}

// ── fetchVersionID: nil SchemaVersionId from API ─────────────────────────────

func TestGlueCodec_FetchVersionID_NilSchemaVersionId_ReturnsError(t *testing.T) {
	// API response without SchemaVersionId field → nil *string
	transport := &mockGlueTransport{
		body: `{"Status":"AVAILABLE"}`,
	}
	client := newMockGlueClient(transport)
	// NewGlueCodec with schemaName → triggers fetchVersionID → returns nil ID
	_, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{"user.provisioned"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "prefetch glue schema")
}

// ── GlueCodec.Decode tests ────────────────────────────────────────────────────

// buildGlueHeader constructs a valid [0x03][0x00][16-byte UUID] header followed
// by the given JSON payload, mirroring the wire format prependGlueHeader produces.
func buildGlueHeader(payload []byte) []byte {
	id := uuid.New()
	out := make([]byte, 0, 18+len(payload))
	out = append(out, 0x03, 0x00)
	out = append(out, id[:]...)
	out = append(out, payload...)
	return out
}

func TestGlueCodec_Decode_StripsHeader(t *testing.T) {
	transport := &mockGlueTransport{body: validSchemaVersionBody("550e8400-e29b-41d4-a716-446655440000")}
	client := newMockGlueClient(transport)
	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{"user.provisioned"})
	require.NoError(t, err)

	payload := []byte(`{"user_id":"abc"}`)
	encoded := buildGlueHeader(payload)

	decoded, err := codec.Decode(context.Background(), "any-schema-id", encoded)
	require.NoError(t, err)
	assert.Equal(t, payload, []byte(decoded))
}

func TestGlueCodec_Decode_TooShort_ReturnsError(t *testing.T) {
	transport := &mockGlueTransport{body: validSchemaVersionBody("550e8400-e29b-41d4-a716-446655440000")}
	client := newMockGlueClient(transport)
	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{"user.provisioned"})
	require.NoError(t, err)

	_, err = codec.Decode(context.Background(), "any-schema-id", []byte{0x03, 0x00, 0x01})
	require.Error(t, err)
}

func TestGlueCodec_Decode_WrongVersionByte_ReturnsError(t *testing.T) {
	transport := &mockGlueTransport{body: validSchemaVersionBody("550e8400-e29b-41d4-a716-446655440000")}
	client := newMockGlueClient(transport)
	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{"user.provisioned"})
	require.NoError(t, err)

	encoded := buildGlueHeader([]byte(`{}`))
	encoded[0] = 0x99 // wrong version byte

	_, err = codec.Decode(context.Background(), "any-schema-id", encoded)
	require.Error(t, err)
}

// ── GlueCodec with empty schema list ─────────────────────────────────────────

func TestNewGlueCodec_EmptySchemaList_Succeeds(t *testing.T) {
	transport := &mockGlueTransport{body: validSchemaVersionBody("550e8400-e29b-41d4-a716-446655440000")}
	client := newMockGlueClient(transport)
	codec, err := eventbus.NewGlueCodec(context.Background(), client, "test-registry", []string{})
	require.NoError(t, err)
	assert.NotNil(t, codec)
	assert.Equal(t, 0, transport.getCallCount())
}

// ── GlueDecodeCodec (decode-only, no Glue client) ────────────────────────────

func TestGlueDecodeCodec_Decode_StripsHeader(t *testing.T) {
	payload := []byte(`{"tenant_id":"abc"}`)
	encoded := buildGlueHeader(payload)

	decoded, err := (eventbus.GlueDecodeCodec{}).Decode(context.Background(), "any-schema-id", encoded)
	require.NoError(t, err)
	assert.Equal(t, payload, []byte(decoded))
}

func TestGlueDecodeCodec_Decode_TooShort_ReturnsError(t *testing.T) {
	_, err := (eventbus.GlueDecodeCodec{}).Decode(context.Background(), "any-schema-id", []byte{0x03, 0x00, 0x01})
	require.Error(t, err)
}

func TestGlueDecodeCodec_Decode_WrongVersionByte_ReturnsError(t *testing.T) {
	encoded := buildGlueHeader([]byte(`{}`))
	encoded[0] = 0x99 // wrong version byte

	_, err := (eventbus.GlueDecodeCodec{}).Decode(context.Background(), "any-schema-id", encoded)
	require.Error(t, err)
}

func TestGlueDecodeCodec_Encode_NotSupported_ReturnsError(t *testing.T) {
	_, _, err := (eventbus.GlueDecodeCodec{}).Encode(context.Background(), "TenantOffboarded", json.RawMessage(`{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "TenantOffboarded")
}
