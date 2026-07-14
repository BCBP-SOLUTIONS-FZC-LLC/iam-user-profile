package s3_test

// LLD-v10 §8.7 K2 — DeleteAllVersions with a configured replica bucket
// must sweep both primary and replica. Covers WithReplica set/clear branches
// and the extra deleteAllVersionsInBucket pass.

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	s3adapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/s3"
)

// countingReplicaTransport counts total list/delete calls (across buckets),
// and can be flipped to fail on the SECOND delete (which corresponds to the
// replica pass — primary runs first in DeleteAllVersions).
type countingReplicaTransport struct {
	listCount        atomic.Int32
	deleteCount      atomic.Int32
	failSecondDelete bool
}

func (t *countingReplicaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method == http.MethodPost && strings.Contains(req.URL.RawQuery, "delete") {
		t.deleteCount.Add(1)
		// Fail the replica delete (list count reaches 2 after replica lists first).
		// Return a 403 body so AWS SDK does NOT retry (retries would break the
		// counter assertion).
		if t.failSecondDelete && t.listCount.Load() >= 2 {
			body := `<?xml version="1.0"?><Error><Code>AccessDenied</Code><Message>simulated</Message></Error>`
			return &http.Response{
				StatusCode: 403,
				Body:       nopReadCloser{r: strings.NewReader(body)},
				Header:     http.Header{"Content-Type": []string{"application/xml"}},
			}, nil
		}
		return &http.Response{StatusCode: 200, Body: http.NoBody, Header: http.Header{"Content-Type": []string{"application/xml"}}}, nil
	}
	if req.Method == http.MethodGet && strings.Contains(req.URL.RawQuery, "versions") {
		t.listCount.Add(1)
		body := listVersionsXML("t/u/signature", []string{"v1"}, nil, false)
		return &http.Response{
			StatusCode: 200,
			Body:       nopReadCloser{r: strings.NewReader(string(body))},
			Header:     http.Header{"Content-Type": []string{"application/xml"}},
		}, nil
	}
	return &http.Response{StatusCode: 400, Body: http.NoBody}, nil
}

func newTwoBucketStore(t *testing.T, tr http.RoundTripper) *s3adapter.ObjectStore {
	t.Helper()
	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
		awsconfig.WithHTTPClient(&http.Client{Transport: tr}),
	)
	require.NoError(t, err)
	mk := func() *awss3.Client {
		return awss3.NewFromConfig(cfg, func(o *awss3.Options) {
			o.BaseEndpoint = aws.String("http://localhost:9999")
			o.UsePathStyle = true
		})
	}
	return s3adapter.New(mk(), "primary-bucket", 15*time.Minute).
		WithReplica(mk(), "replica-bucket")
}

// Happy path — both buckets are swept (2 list calls, 2 delete calls).
func TestDeleteAllVersions_WithReplica_SweepsBoth(t *testing.T) {
	t.Parallel()
	tr := &countingReplicaTransport{}
	store := newTwoBucketStore(t, tr)

	require.NoError(t, store.DeleteAllVersions(context.Background(), "t/u/signature"))
	assert.Equal(t, int32(2), tr.listCount.Load(), "list must run against primary + replica")
	assert.Equal(t, int32(2), tr.deleteCount.Load(), "delete must run against primary + replica")
}

// WithReplica(nil, X) clears the replica → only one list + one delete.
func TestWithReplica_NilClient_ClearsReplica(t *testing.T) {
	t.Parallel()
	tr := &countingReplicaTransport{}
	store := newTwoBucketStore(t, tr).WithReplica(nil, "still-set-but-cleared")

	require.NoError(t, store.DeleteAllVersions(context.Background(), "t/u/signature"))
	assert.Equal(t, int32(1), tr.listCount.Load(), "replica cleared → only primary listed")
	assert.Equal(t, int32(1), tr.deleteCount.Load(), "replica cleared → only primary deleted")
}

// WithReplica(client, "") clears the replica for the empty-bucket branch.
func TestWithReplica_EmptyBucket_ClearsReplica(t *testing.T) {
	t.Parallel()
	tr := &countingReplicaTransport{}
	// Need a real client to reach the empty-bucket branch (nil short-circuits earlier).
	cfg, err := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")),
		awsconfig.WithHTTPClient(&http.Client{Transport: tr}),
	)
	require.NoError(t, err)
	client := awss3.NewFromConfig(cfg, func(o *awss3.Options) {
		o.BaseEndpoint = aws.String("http://localhost:9999")
		o.UsePathStyle = true
	})
	store := newTwoBucketStore(t, tr).WithReplica(client, "")

	require.NoError(t, store.DeleteAllVersions(context.Background(), "t/u/signature"))
	assert.Equal(t, int32(1), tr.listCount.Load(), "empty bucket → replica pass skipped")
}

// Replica-side DeleteObjects failure is wrapped with the "replica bucket"
// prefix so the reconciler classifies error_reason=delete_replica.
func TestDeleteAllVersions_ReplicaFails_WrappedError(t *testing.T) {
	t.Parallel()
	tr := &countingReplicaTransport{failSecondDelete: true}
	store := newTwoBucketStore(t, tr)

	err := store.DeleteAllVersions(context.Background(), "t/u/signature")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "replica bucket", "must let reconciler classify as delete_replica")
}
