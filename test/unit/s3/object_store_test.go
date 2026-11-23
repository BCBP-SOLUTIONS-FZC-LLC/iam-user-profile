package s3_test

// LLD v10 §10.3 — presign PUT binds ContentLength so oversized uploads fail
// at the S3 edge (not post-facto during ConfirmSignature). Also covers
// §8.7 K2 DeleteAllVersions — the reconciler's list-then-batch-delete path.

import (
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	s3adapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/s3"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newAdapterWithTransport wraps a custom RoundTripper into an ObjectStore for
// tests that need to inspect ListObjectVersions / DeleteObjects requests.
// All callers use the same fake bucket name; hard-coding it here keeps the
// signature minimal and satisfies the unparam linter.
func newAdapterWithTransport(rt http.RoundTripper, _ string) *s3adapter.ObjectStore {
	const bucket = "test-bucket"
	cfg, _ := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider("test", "test", ""),
		),
		awsconfig.WithHTTPClient(&http.Client{Transport: rt}),
	)
	client := awss3.NewFromConfig(cfg, func(o *awss3.Options) {
		o.BaseEndpoint = aws.String("http://localhost:9999")
		o.UsePathStyle = true
	})
	return s3adapter.New(client, bucket, 15*time.Minute)
}

// ── LLD-v10 T-18: PresignPut with byte_size binds content-length ─────────────

func TestPresignPut_WithByteSize_BindsContentLength(t *testing.T) {
	t.Parallel()
	transport := &s3MockTransport{}
	store := newMockS3Store(transport, "test-bucket")

	tenantID, userID := uuid.New(), uuid.New()
	res, err := store.PresignPut(context.Background(), tenantID, userID, "image/png", 48213)
	require.NoError(t, err)
	// A ContentLength-bound presigned URL lists content-length among the
	// SigV4 signed headers, so S3 rejects a PUT whose body length differs
	// (enforcement itself needs real S3 — see workbook SIG-12).
	require.Contains(t, res.URL, "X-Amz-Signature=")
	assert.Contains(t, signedHeaders(t, res.URL), "content-length",
		"byte_size > 0 must bind content-length into the signature")
}

// signedHeaders returns the X-Amz-SignedHeaders list of a presigned URL.
func signedHeaders(t *testing.T, rawURL string) []string {
	t.Helper()
	u, err := url.Parse(rawURL)
	require.NoError(t, err)
	h := u.Query().Get("X-Amz-SignedHeaders")
	require.NotEmpty(t, h, "presigned URL must carry X-Amz-SignedHeaders")
	return strings.Split(h, ";")
}

// ── LLD-v10 T-19: PresignPut with byte_size 0 does not bind (dev fallback) ────

func TestPresignPut_WithZeroByteSize_SkipsBinding(t *testing.T) {
	t.Parallel()
	transport := &s3MockTransport{}
	store := newMockS3Store(transport, "test-bucket")

	tenantID, userID := uuid.New(), uuid.New()
	res, err := store.PresignPut(context.Background(), tenantID, userID, "image/png", 0)
	require.NoError(t, err)
	// byteSize=0 disables the ContentLength binding (dev/test only per port
	// docstring). The URL is still generated and signed, without content-length.
	require.Contains(t, res.URL, "X-Amz-Signature=")
	assert.NotContains(t, signedHeaders(t, res.URL), "content-length",
		"byte_size 0 must not bind content-length")
}

// ── LLD-v10 T-20: DeleteAllVersions walks versions + batch-deletes them ──────

// listVersionsMockTransport returns a ListObjectVersions XML on GET requests
// with `versions` query, and an empty 200 response on the POST DeleteObjects.
// This lets us assert both API calls are made without hitting real S3.
type listVersionsMockTransport struct {
	listBodies   [][]byte // one per pagination page
	deleteCalled int
	deleteBody   []byte // body of the last DeleteObjects request
	listCalled   int
}

func (t *listVersionsMockTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// DeleteObjects is a POST to /?delete
	if req.Method == http.MethodPost && strings.Contains(req.URL.RawQuery, "delete") {
		t.deleteCalled++
		if req.Body != nil {
			body, err := io.ReadAll(req.Body)
			if err != nil {
				return nil, err
			}
			t.deleteBody = body
		}
		return &http.Response{
			StatusCode: 200,
			Body:       http.NoBody,
			Header:     http.Header{"Content-Type": []string{"application/xml"}},
		}, nil
	}
	// ListObjectVersions is a GET with `versions` in the query.
	if req.Method == http.MethodGet && strings.Contains(req.URL.RawQuery, "versions") {
		idx := t.listCalled
		t.listCalled++
		if idx >= len(t.listBodies) {
			// return empty (no more pages)
			return &http.Response{
				StatusCode: 200,
				Body:       http.NoBody,
				Header:     http.Header{"Content-Type": []string{"application/xml"}},
			}, nil
		}
		body := t.listBodies[idx]
		return &http.Response{
			StatusCode: 200,
			Body:       nopReadCloser{r: strings.NewReader(string(body))},
			Header:     http.Header{"Content-Type": []string{"application/xml"}},
		}, nil
	}
	return &http.Response{StatusCode: 400, Body: http.NoBody}, nil
}

type nopReadCloser struct{ r *strings.Reader }

func (n nopReadCloser) Read(p []byte) (int, error) { return n.r.Read(p) }
func (n nopReadCloser) Close() error               { return nil }

func TestDeleteAllVersions_ListsThenDeletes(t *testing.T) {
	t.Parallel()
	key := "t/u/signature"
	// One page containing two versions of the target key + one unrelated key.
	body := listVersionsXML(key, []string{"v1", "v2"}, []string{"delmark1"}, false)
	tr := &listVersionsMockTransport{listBodies: [][]byte{body}}
	store := newAdapterWithTransport(tr, "test-bucket")

	err := store.DeleteAllVersions(context.Background(), key)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, tr.listCalled, 1, "must issue at least one ListObjectVersions")
	assert.Equal(t, 1, tr.deleteCalled, "must issue exactly one DeleteObjects batch")
}

// ── LLD-v10 T-30: DeleteAllVersions walks paginated results (IsTruncated) ────

func TestDeleteAllVersions_PaginatesUntilNotTruncated(t *testing.T) {
	t.Parallel()
	key := "t/u/signature"
	tr := &listVersionsMockTransport{listBodies: [][]byte{
		listVersionsXML(key, []string{"v1"}, nil, true),  // page 1 → truncated
		listVersionsXML(key, []string{"v2"}, nil, false), // page 2 → final
	}}
	store := newAdapterWithTransport(tr, "test-bucket")

	err := store.DeleteAllVersions(context.Background(), key)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, tr.listCalled, 2, "must issue at least two ListObjectVersions calls (pagination)")
	assert.Equal(t, 2, tr.deleteCalled, "one DeleteObjects per page containing target versions")
}

// ── LLD-v10 T-31: DeleteAllVersions ListObjectVersions error propagates ──────

// errListTransport fails every ListObjectVersions request.
type errListTransport struct{ err error }

func (t *errListTransport) RoundTrip(_ *http.Request) (*http.Response, error) {
	return nil, t.err
}

func TestDeleteAllVersions_ListError_Propagates(t *testing.T) {
	t.Parallel()
	// The SDK retries on transport errors; use a real net-level error string
	// so the SDK's retry loop exhausts and returns.
	tr := &errListTransport{err: errRoundTrip}
	store := newAdapterWithTransport(tr, "test-bucket")

	err := store.DeleteAllVersions(context.Background(), "t/u/signature")
	require.Error(t, err, "transport error must surface after SDK retries exhaust")
}

// errRoundTrip is a stable value we can point the mock transport at.
var errRoundTrip = &roundTripErr{"list unreachable"}

type roundTripErr struct{ msg string }

func (e *roundTripErr) Error() string { return e.msg }

// ── LLD-v10 T-21: DeleteAllVersions on missing key is a no-op ────────────────

func TestDeleteAllVersions_MissingKey_NoOp(t *testing.T) {
	t.Parallel()
	tr := &listVersionsMockTransport{
		listBodies: [][]byte{listVersionsXML("other/key", []string{"v1"}, nil, false)},
	}
	store := newAdapterWithTransport(tr, "test-bucket")

	err := store.DeleteAllVersions(context.Background(), "t/u/missing")
	require.NoError(t, err)
	assert.Equal(t, 0, tr.deleteCalled,
		"no versions match the target key → no DeleteObjects call issued")
}

// ── helpers ──────────────────────────────────────────────────────────────────

// listVersionsXML builds a minimal ListObjectVersionsOutput document containing
// the specified versions and delete markers under `key`. IsTruncated toggles
// pagination.
func listVersionsXML(key string, versionIDs, deleteMarkerIDs []string, truncated bool) []byte {
	type version struct {
		XMLName   xml.Name `xml:"Version"`
		Key       string   `xml:"Key"`
		VersionID string   `xml:"VersionId"`
	}
	type deleteMarker struct {
		XMLName   xml.Name `xml:"DeleteMarker"`
		Key       string   `xml:"Key"`
		VersionID string   `xml:"VersionId"`
	}
	type listOutput struct {
		XMLName       xml.Name `xml:"ListVersionsResult"`
		Versions      []version
		DeleteMarkers []deleteMarker
		IsTruncated   bool `xml:"IsTruncated"`
	}
	out := listOutput{IsTruncated: truncated}
	for _, id := range versionIDs {
		out.Versions = append(out.Versions, version{Key: key, VersionID: id})
	}
	for _, id := range deleteMarkerIDs {
		out.DeleteMarkers = append(out.DeleteMarkers, deleteMarker{Key: key, VersionID: id})
	}
	buf, _ := xml.Marshal(out)
	// The AWS SDK expects the XML namespace declaration on the root; the SDK
	// is lenient about missing namespaces for typed elements, so this minimal
	// body is enough for the unit-test path.
	return []byte(xml.Header + string(buf))
}
