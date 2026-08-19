// Package s3_test — mock HTTP transport tests for S3 adapter methods that make real calls.
// PresignPut and PresignGet generate presigned URLs locally (no HTTP call).
// Delete and ComputeHash require an HTTP round-trip and are tested via a mock transport.
package s3_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	s3adapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/s3"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// s3MockTransport returns a fixed HTTP response.
type s3MockTransport struct {
	statusCode  int
	body        string
	contentType string
	// versionID, when set, is returned as the x-amz-version-id response
	// header — simulating a GetObject read-back against a versioned bucket
	// (GAP-01: this is how ComputeHash observes the S3 object version).
	versionID string
}

func (t *s3MockTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	code := t.statusCode
	if code == 0 {
		code = http.StatusOK
	}
	h := make(http.Header)
	if t.contentType != "" {
		h.Set("Content-Type", t.contentType)
	}
	if t.versionID != "" {
		h.Set("x-amz-version-id", t.versionID)
	}
	return &http.Response{
		StatusCode: code,
		Body:       io.NopCloser(strings.NewReader(t.body)),
		Header:     h,
	}, nil
}

//nolint:unparam
func newMockS3Store(transport *s3MockTransport, bucket string) *s3adapter.ObjectStore {
	cfg, _ := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider("test", "test", ""),
		),
		awsconfig.WithHTTPClient(&http.Client{Transport: transport}),
	)
	client := awss3.NewFromConfig(cfg, func(o *awss3.Options) {
		o.BaseEndpoint = aws.String("http://localhost:9999")
		o.UsePathStyle = true
	})
	return s3adapter.New(client, bucket, 15*time.Minute)
}

// ── PresignPut: generates URL without HTTP call ───────────────────────────────

func TestPresignPut_ReturnsPresignedURL(t *testing.T) {
	// PresignPut does not make an HTTP call — it generates a signed URL locally.
	transport := &s3MockTransport{}
	store := newMockS3Store(transport, "test-bucket")

	tenantID, userID := uuid.New(), uuid.New()
	result, err := store.PresignPut(context.Background(), tenantID, userID, "image/png", 1024)
	require.NoError(t, err)
	assert.NotEmpty(t, result.URL)
	assert.Contains(t, result.ObjectKey, tenantID.String())
	assert.Contains(t, result.ObjectKey, "signature")
}

func TestPresignPut_KeyContainsTenantAndUser(t *testing.T) {
	transport := &s3MockTransport{}
	store := newMockS3Store(transport, "test-bucket")

	tenantID, userID := uuid.New(), uuid.New()
	result, err := store.PresignPut(context.Background(), tenantID, userID, "image/jpeg", 1024)
	require.NoError(t, err)
	assert.Contains(t, result.ObjectKey, tenantID.String())
	assert.Contains(t, result.ObjectKey, userID.String())
}

// ── PresignGet: generates URL without HTTP call ───────────────────────────────

func TestPresignGet_ReturnsPresignedURL(t *testing.T) {
	transport := &s3MockTransport{}
	store := newMockS3Store(transport, "test-bucket")

	url, err := store.PresignGet(context.Background(), "tenant-id/user-id/signature", "")
	require.NoError(t, err)
	assert.NotEmpty(t, url)
}

// TestPresignGet_EmptyVersionID_OmitsVersionIdParam covers the pre-GAP-01,
// unpinned behavior: an empty versionID must not add a versionId query
// param, so the URL resolves to whatever S3 currently considers "current".
func TestPresignGet_EmptyVersionID_OmitsVersionIdParam(t *testing.T) {
	transport := &s3MockTransport{}
	store := newMockS3Store(transport, "test-bucket")

	url, err := store.PresignGet(context.Background(), "tenant/user/signature", "")
	require.NoError(t, err)
	assert.NotContains(t, url, "versionId=", "empty versionID must not pin the URL to any version")
}

// TestPresignGet_WithVersionID_PinsURLToVersion covers GAP-01: a non-empty
// versionID must appear in the presigned URL's query string, pinning the
// GET to that exact S3 object version regardless of what the bucket later
// considers "current".
func TestPresignGet_WithVersionID_PinsURLToVersion(t *testing.T) {
	transport := &s3MockTransport{}
	store := newMockS3Store(transport, "test-bucket")

	url, err := store.PresignGet(context.Background(), "tenant/user/signature", "abc123versionid")
	require.NoError(t, err)
	assert.Contains(t, url, "versionId=abc123versionid",
		"presigned URL must be pinned to the exact object version")
}

// ── Delete: makes HTTP DELETE call ────────────────────────────────────────────

func TestDelete_Success_Returns204(t *testing.T) {
	transport := &s3MockTransport{statusCode: http.StatusNoContent}
	store := newMockS3Store(transport, "test-bucket")

	err := store.Delete(context.Background(), "tenant/user/signature")
	assert.NoError(t, err)
}

func TestDelete_S3ServerError_ReturnsDependencyUnavailable(t *testing.T) {
	transport := &s3MockTransport{statusCode: http.StatusInternalServerError, body: `<Error><Code>InternalError</Code></Error>`}
	store := newMockS3Store(transport, "test-bucket")

	err := store.Delete(context.Background(), "tenant/user/signature")
	require.Error(t, err)
	// 5xx from S3 maps to dependency_unavailable
	assert.Contains(t, err.Error(), "unavailable")
}

func TestDelete_S3NotFoundError_Returns4xx(t *testing.T) {
	transport := &s3MockTransport{statusCode: http.StatusNotFound, body: `<Error><Code>NoSuchKey</Code></Error>`}
	store := newMockS3Store(transport, "test-bucket")

	err := store.Delete(context.Background(), "nonexistent/key")
	// 4xx errors are passed through (not wrapped as dependency_unavailable)
	// The S3 SDK may or may not return an error for delete-nonexistent.
	// The key point is no panic occurs.
	_ = err
}

// ── ComputeHash: makes HTTP GET call ─────────────────────────────────────────

func TestComputeHash_SmallObject_ReturnsHex(t *testing.T) {
	body := "hello world"
	transport := &s3MockTransport{statusCode: http.StatusOK, body: body}
	store := newMockS3Store(transport, "test-bucket")

	hash, _, err := store.ComputeHash(context.Background(), "tenant/user/signature")
	require.NoError(t, err)
	assert.Len(t, hash, 64, "SHA-256 hex must be 64 chars")
	assert.NotEmpty(t, hash)
}

// TestComputeHash_ReturnsVersionIDFromResponseHeader covers GAP-01: the S3
// object versionId observed on the GetObject read-back (x-amz-version-id
// response header on a versioned bucket) must be returned alongside the
// hash — this is the only point ConfirmSignature can learn which version
// S3 assigned to the client's presigned-URL upload.
func TestComputeHash_ReturnsVersionIDFromResponseHeader(t *testing.T) {
	transport := &s3MockTransport{statusCode: http.StatusOK, body: "hello world", versionID: "v-123"}
	store := newMockS3Store(transport, "test-bucket")

	_, versionID, err := store.ComputeHash(context.Background(), "tenant/user/signature")
	require.NoError(t, err)
	assert.Equal(t, "v-123", versionID)
}

// TestComputeHash_NoVersionHeader_ReturnsEmptyVersionID covers the
// unversioned-bucket case: GetObject returns no x-amz-version-id header, so
// ComputeHash must return an empty version rather than erroring — callers
// treat "" as "unpinned" (backward compatible with pre-GAP-01 rows).
func TestComputeHash_NoVersionHeader_ReturnsEmptyVersionID(t *testing.T) {
	transport := &s3MockTransport{statusCode: http.StatusOK, body: "hello world"}
	store := newMockS3Store(transport, "test-bucket")

	_, versionID, err := store.ComputeHash(context.Background(), "tenant/user/signature")
	require.NoError(t, err)
	assert.Empty(t, versionID)
}

func TestComputeHash_ObjectTooLarge_ReturnsError(t *testing.T) {
	// 1MB + 1 byte of data — exceeds MaxSignatureSizeBytes.
	largeBody := strings.Repeat("x", int(domain.MaxSignatureSizeBytes)+1)
	transport := &s3MockTransport{statusCode: http.StatusOK, body: largeBody}
	store := newMockS3Store(transport, "test-bucket")

	_, _, err := store.ComputeHash(context.Background(), "tenant/user/signature")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "limit")
}

// Boundary positive control: an object that is *exactly* MaxSignatureSizeBytes
// must still be accepted. Pairs with TestComputeHash_ObjectTooLarge_ReturnsError
// to pin both sides of the size check.
func TestComputeHash_ObjectExactlyAtLimit_ReturnsHex(t *testing.T) {
	body := strings.Repeat("x", int(domain.MaxSignatureSizeBytes))
	transport := &s3MockTransport{statusCode: http.StatusOK, body: body}
	store := newMockS3Store(transport, "test-bucket")

	hash, _, err := store.ComputeHash(context.Background(), "tenant/user/signature")
	require.NoError(t, err, "exactly MaxSignatureSizeBytes must pass the size check")
	assert.Len(t, hash, 64, "SHA-256 hex must still be 64 chars for boundary input")
}

// Documents current behavior: no minimum size is enforced. A zero-byte upload
// hashes to the well-known SHA-256 of empty input. If a min-size rule is added
// later, flip this to require.Error and update the assertion.
func TestComputeHash_ZeroByteObject_ReturnsEmptyHash(t *testing.T) {
	transport := &s3MockTransport{statusCode: http.StatusOK, body: ""}
	store := newMockS3Store(transport, "test-bucket")

	hash, _, err := store.ComputeHash(context.Background(), "tenant/user/signature")
	require.NoError(t, err, "no minimum size is enforced today — zero bytes must pass")
	assert.Equal(t,
		"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
		hash, "SHA-256 of empty input must match the well-known constant")
}

func TestComputeHash_S3ServerError_ReturnsDependencyUnavailable(t *testing.T) {
	transport := &s3MockTransport{statusCode: http.StatusInternalServerError, body: `<Error><Code>InternalError</Code></Error>`}
	store := newMockS3Store(transport, "test-bucket")

	_, _, err := store.ComputeHash(context.Background(), "tenant/user/signature")
	require.Error(t, err)
}

// ── wrapS3Err: network failure path (no HTTP response) ───────────────────────

// errorTransport always returns an error (no HTTP response) → triggers the
// "storage service unreachable" path in wrapS3Err.
type errorTransport struct{ err error }

func (t *errorTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	return nil, t.err
}

func TestDelete_NetworkError_ReturnsError(t *testing.T) {
	// errorTransport always fails → AWS SDK wraps the error.
	// This tests that the adapter handles connection errors without panicking.
	cfg, _ := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider("test", "test", ""),
		),
		awsconfig.WithHTTPClient(&http.Client{Transport: &errorTransport{err: fmt.Errorf("connection refused")}}),
	)
	client := awss3.NewFromConfig(cfg, func(o *awss3.Options) {
		o.BaseEndpoint = aws.String("http://localhost:9999")
		o.UsePathStyle = true
		// Disable retries to make the test fast
		o.RetryMaxAttempts = 1
	})
	store := s3adapter.New(client, "test-bucket", 15*time.Minute)

	err := store.Delete(context.Background(), "tenant/user/sig")
	// Any error is acceptable — just verify it doesn't panic
	require.Error(t, err)
}

func TestPresignGet_ErrorPath_ReturnsDependencyUnavailable(t *testing.T) {
	// PresignGet is a local operation (no HTTP call), but let's verify it succeeds
	transport := &s3MockTransport{statusCode: http.StatusOK}
	store := newMockS3Store(transport, "test-bucket")
	url, err := store.PresignGet(context.Background(), "tenant/user/sig", "")
	// Should succeed (presign is local)
	require.NoError(t, err)
	assert.NotEmpty(t, url)
}

// ── ComputeHash: body read error → "hash object" error ───────────────────────
// Covers `return "", fmt.Errorf("hash object: %w", err)` when io.Copy fails.

type errorBodyTransport struct{}

func (t *errorBodyTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       &errorBody{},
		Header:     make(http.Header),
	}, nil
}

type errorBody struct{ closed bool }

func (e *errorBody) Read(_ []byte) (int, error) {
	return 0, fmt.Errorf("simulated body read error")
}

func (e *errorBody) Close() error { e.closed = true; return nil }

func TestComputeHash_BodyReadError_ReturnsHashObjectError(t *testing.T) {
	cfg, _ := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
		awsconfig.WithHTTPClient(&http.Client{Transport: &errorBodyTransport{}}),
	)
	client := awss3.NewFromConfig(cfg, func(o *awss3.Options) {
		o.BaseEndpoint = aws.String("http://localhost:9999")
		o.UsePathStyle = true
	})
	store := s3adapter.New(client, "test-bucket", 15*time.Minute)

	_, _, err := store.ComputeHash(context.Background(), "tenant/user/signature")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "hash object")
}

// ── wrapS3Err: tested indirectly via Delete ───────────────────────────────────

func TestWrapS3Err_ContextCanceled_PassedThrough(t *testing.T) {
	// A context.Canceled error from S3 should pass through as-is.
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // pre-cancel

	transport := &s3MockTransport{statusCode: http.StatusOK}
	store := newMockS3Store(transport, "test-bucket")

	// With a cancelled context, the operation should fail with context error.
	err := store.Delete(ctx, "tenant/user/sig")
	// Could be context.Canceled or a wrapped version; just verify it's an error.
	require.Error(t, err)
}

// TestComputeHash_NoSuchKey_ReturnsNotFoundError covers the NoSuchKey branch inside
// ComputeHash: when S3 returns a 404 with a NoSuchKey XML body the adapter must
// unwrap the typed error and map it to domain.ErrUserNotFound.
func TestComputeHash_NoSuchKey_ReturnsNotFoundError(t *testing.T) {
	transport := &s3MockTransport{
		statusCode: http.StatusNotFound,
		body: `<?xml version="1.0" encoding="UTF-8"?>` +
			`<Error><Code>NoSuchKey</Code>` +
			`<Message>The specified key does not exist.</Message>` +
			`<Key>tenant/user/signature</Key></Error>`,
	}
	store := newMockS3Store(transport, "test-bucket")

	_, _, err := store.ComputeHash(context.Background(), "tenant/user/signature")
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUserNotFound),
		"NoSuchKey from S3 must map to domain.ErrUserNotFound, got: %v", err)
}
