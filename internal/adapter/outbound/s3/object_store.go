package s3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	oteltrace "go.opentelemetry.io/otel/trace"
)

// s3TracerName is the instrumentation scope name for S3 operation spans.
// gincommon.InitTracingWithConfig sets the global TracerProvider; spans export
// through the same OTLP pipeline as HTTP and DB spans.
const s3TracerName = "iam-user-profile/s3"

// ObjectStore implements port.ObjectStore backed by AWS S3.
//
// LLD §8.7 K2 (GDPR erasure): when the primary bucket has cross-region
// replication (CRR) enabled, DeleteAllVersions must delete every version in
// both the primary and the replica bucket before the reconciler clears
// signature_erasure_pending. Callers may supply a replica client + bucket via
// WithReplica; if the replica is unset, DeleteAllVersions operates on the
// primary only (safe for deployments that don't use CRR or that let CRR
// mirror delete markers).
type ObjectStore struct {
	client        *s3.Client
	presignClient *s3.PresignClient
	bucket        string
	presignExpiry time.Duration

	// replicaClient and replicaBucket are optional; when both are set,
	// DeleteAllVersions issues an additional list+delete pass against the
	// replica bucket. Presign operations always target the primary.
	replicaClient *s3.Client
	replicaBucket string
}

var _ port.ObjectStore = (*ObjectStore)(nil)

func New(client *s3.Client, bucket string, presignExpiry time.Duration) *ObjectStore {
	return &ObjectStore{
		client:        client,
		presignClient: s3.NewPresignClient(client),
		bucket:        bucket,
		presignExpiry: presignExpiry,
	}
}

// WithReplica registers a cross-region replica bucket for GDPR erasure. The
// replica client must be configured for the replica bucket's region and must
// have s3:ListBucketVersions + s3:DeleteObjectVersion on that bucket
// (deploy/iam/policy.json v1.1 SIDs cover this when the bucket ARN is added
// there). Passing a nil client or empty bucket clears the replica.
func (s *ObjectStore) WithReplica(client *s3.Client, bucket string) *ObjectStore {
	if client == nil || bucket == "" {
		s.replicaClient = nil
		s.replicaBucket = ""
		return s
	}
	s.replicaClient = client
	s.replicaBucket = bucket
	return s
}

func (s *ObjectStore) PresignPut(ctx context.Context, tenantID, userID uuid.UUID, contentType string, byteSize int64) (*port.PresignResult, error) {
	ctx, span := otel.Tracer(s3TracerName).Start(ctx, "s3.presign_put",
		oteltrace.WithAttributes(
			attribute.String("s3.bucket", s.bucket),
			attribute.String("s3.content_type", contentType),
		))
	defer span.End()
	key := domain.SignatureObjectKey(tenantID, userID)

	putInput := &s3.PutObjectInput{
		Bucket:               aws.String(s.bucket),
		Key:                  aws.String(key),
		ContentType:          aws.String(contentType),
		ServerSideEncryption: s3types.ServerSideEncryptionAwsKms,
	}
	// Binding ContentLength into the signature makes S3 reject any PUT whose
	// actual body length differs from the declared byte_size — the LLD
	// §10.3 requirement that oversized uploads fail at the edge, not
	// post-facto during ConfirmSignature hash compute.
	if byteSize > 0 {
		putInput.ContentLength = aws.Int64(byteSize)
	}
	req, err := s.presignClient.PresignPutObject(ctx, putInput, s3.WithPresignExpires(s.presignExpiry))
	if err != nil {
		return nil, wrapS3Err(fmt.Errorf("presign put: %w", err))
	}

	return &port.PresignResult{
		URL:       req.URL,
		ObjectKey: key,
		ExpiresIn: s.presignExpiry,
	}, nil
}

// DeleteAllVersions removes every version and delete marker for the given
// object key. Used by the signature-erasure reconciler (LLD §8.7 K2) so that
// GDPR erasure on a versioned bucket removes the durable trail as well as
// the current pointer. When a replica bucket is configured via WithReplica,
// the same purge is run against the replica so CRR does not resurrect
// versions after the primary is cleared. Both passes must succeed for the
// method to return nil — a replica failure surfaces to the reconciler
// wrapped with port.ErrReplicaBucket so callers can classify by
// error_reason, which then leaves signature_erasure_pending set for a
// later retry.
func (s *ObjectStore) DeleteAllVersions(ctx context.Context, objectKey string) error {
	ctx, span := otel.Tracer(s3TracerName).Start(ctx, "s3.delete_all_versions",
		oteltrace.WithAttributes(attribute.String("s3.bucket", s.bucket)))
	defer span.End()
	if err := s.deleteAllVersionsInBucket(ctx, s.client, s.bucket, objectKey); err != nil {
		return err
	}
	if s.replicaClient != nil && s.replicaBucket != "" {
		if err := s.deleteAllVersionsInBucket(ctx, s.replicaClient, s.replicaBucket, objectKey); err != nil {
			return fmt.Errorf("%w (bucket=%q): %w", port.ErrReplicaBucket, s.replicaBucket, err)
		}
	}
	return nil
}

// deleteAllVersionsInBucket runs the paginated list+delete sweep against a
// single bucket. Extracted so DeleteAllVersions can reuse the loop for the
// optional replica pass without duplicating the pagination logic.
func (s *ObjectStore) deleteAllVersionsInBucket(ctx context.Context, client *s3.Client, bucket, objectKey string) error {
	// ListObjectVersions is paginated (up to 1000 per page). Signature keys
	// under our prefix layout rarely exceed a handful of versions, so a
	// bounded loop with default page size is adequate.
	var (
		keyMarker       *string
		versionIDMarker *string
	)
	for {
		out, err := client.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{
			Bucket:          aws.String(bucket),
			Prefix:          aws.String(objectKey),
			KeyMarker:       keyMarker,
			VersionIdMarker: versionIDMarker,
		})
		if err != nil {
			return wrapS3Err(fmt.Errorf("list versions: %w", err))
		}
		var ids []s3types.ObjectIdentifier
		for _, v := range out.Versions {
			if aws.ToString(v.Key) != objectKey {
				continue
			}
			ids = append(ids, s3types.ObjectIdentifier{Key: v.Key, VersionId: v.VersionId})
		}
		for _, d := range out.DeleteMarkers {
			if aws.ToString(d.Key) != objectKey {
				continue
			}
			ids = append(ids, s3types.ObjectIdentifier{Key: d.Key, VersionId: d.VersionId})
		}
		if len(ids) > 0 {
			delOut, err := client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
				Bucket: aws.String(bucket),
				Delete: &s3types.Delete{Objects: ids, Quiet: aws.Bool(true)},
			})
			if err != nil {
				return wrapS3Err(fmt.Errorf("delete versions: %w", err))
			}
			// DeleteObjects succeeds as a call even when individual versions
			// fail (AccessDenied on one version, a KMS error, ...): those come
			// back in Errors (Quiet mode reports only failures). Treat any as
			// a failed erasure, so the reconciler leaves
			// signature_erasure_pending set and retries next run, instead of
			// clearing the flag over a partially erased object (GDPR Art. 17).
			if delOut != nil && len(delOut.Errors) > 0 {
				first := delOut.Errors[0]
				return fmt.Errorf("delete versions: %d of %d object versions not deleted (first: key=%s version=%s code=%s: %s)",
					len(delOut.Errors), len(ids), aws.ToString(first.Key), aws.ToString(first.VersionId),
					aws.ToString(first.Code), aws.ToString(first.Message))
			}
		}
		if !aws.ToBool(out.IsTruncated) {
			return nil
		}
		keyMarker = out.NextKeyMarker
		versionIDMarker = out.NextVersionIdMarker
	}
}

func (s *ObjectStore) PresignGet(ctx context.Context, objectKey, versionID string) (string, error) {
	ctx, span := otel.Tracer(s3TracerName).Start(ctx, "s3.presign_get",
		oteltrace.WithAttributes(attribute.String("s3.bucket", s.bucket)))
	defer span.End()
	input := &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objectKey),
	}
	// GAP-01: pin to the exact version confirmed at upload time, when known.
	// Empty versionID (pre-GAP-01 rows, or an unversioned bucket) falls back
	// to the object's current version — the original behavior.
	if versionID != "" {
		input.VersionId = aws.String(versionID)
	}
	req, err := s.presignClient.PresignGetObject(ctx, input, s3.WithPresignExpires(s.presignExpiry))
	if err != nil {
		return "", wrapS3Err(fmt.Errorf("presign get: %w", err))
	}
	return req.URL, nil
}

// ComputeHash downloads the object (up to domain.MaxSignatureSizeBytes) and
// returns its SHA-256 hex digest, plus the S3 object versionId observed on
// the read-back (GAP-01) — empty when the bucket is unversioned. This is the
// only point ConfirmSignature can learn the version S3 assigned to the
// object the client just PUT via presigned URL, since that upload happens
// client-side, never through this service.
func (s *ObjectStore) ComputeHash(ctx context.Context, objectKey string) (string, string, error) {
	ctx, span := otel.Tracer(s3TracerName).Start(ctx, "s3.compute_hash",
		oteltrace.WithAttributes(attribute.String("s3.bucket", s.bucket)))
	defer span.End()
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objectKey),
	})
	if err != nil {
		var nsk *s3types.NoSuchKey
		if errors.As(err, &nsk) {
			return "", "", domain.NewError(domain.ErrUserNotFound, "signature object not found in S3")
		}
		return "", "", wrapS3Err(fmt.Errorf("get object for hash: %w", err))
	}
	defer out.Body.Close() //nolint:errcheck

	h := sha256.New()
	limited := io.LimitReader(out.Body, domain.MaxSignatureSizeBytes+1)
	n, err := io.Copy(h, limited)
	if err != nil {
		return "", "", fmt.Errorf("hash object: %w", err)
	}
	if n > domain.MaxSignatureSizeBytes {
		return "", "", domain.NewError(domain.ErrInvalidSize, fmt.Sprintf("signature image exceeds the %d byte limit", domain.MaxSignatureSizeBytes))
	}
	return hex.EncodeToString(h.Sum(nil)), aws.ToString(out.VersionId), nil
}

// wrapS3Err classifies S3 errors into dependency_unavailable (5xx and network
// failures) vs. configuration/permission errors (4xx), which are left as-is.
// Domain errors already set by the caller (e.g. ErrUserNotFound for NoSuchKey)
// and context cancellations are passed through unchanged.
func wrapS3Err(err error) error {
	if err == nil {
		return nil
	}
	var de *domain.DomainError
	if errors.As(err, &de) {
		return err
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var httpErr *smithyhttp.ResponseError
	if errors.As(err, &httpErr) {
		if httpErr.HTTPStatusCode() >= 500 {
			return domain.NewError(domain.ErrDependencyUnavailable, "storage service unavailable")
		}
		return err // 4xx: IAM/config issue, not a transient outage
	}
	// No HTTP response: network-level failure (DNS, TCP, TLS)
	return domain.NewError(domain.ErrDependencyUnavailable, "storage service unreachable")
}
