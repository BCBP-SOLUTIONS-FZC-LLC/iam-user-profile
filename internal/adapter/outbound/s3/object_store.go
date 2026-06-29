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
)

// ObjectStore implements port.ObjectStore backed by AWS S3.
type ObjectStore struct {
	client        *s3.Client
	presignClient *s3.PresignClient
	bucket        string
	presignExpiry time.Duration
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

func (s *ObjectStore) PresignPut(ctx context.Context, tenantID, userID uuid.UUID, contentType string) (*port.PresignResult, error) {
	key := fmt.Sprintf("%s/%s/signature", tenantID, userID)

	req, err := s.presignClient.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket:               aws.String(s.bucket),
		Key:                  aws.String(key),
		ContentType:          aws.String(contentType),
		ServerSideEncryption: s3types.ServerSideEncryptionAwsKms,
	}, s3.WithPresignExpires(s.presignExpiry))
	if err != nil {
		return nil, wrapS3Err(fmt.Errorf("presign put: %w", err))
	}

	return &port.PresignResult{
		URL:       req.URL,
		ObjectKey: key,
	}, nil
}

func (s *ObjectStore) PresignGet(ctx context.Context, objectKey string) (string, error) {
	req, err := s.presignClient.PresignGetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objectKey),
	}, s3.WithPresignExpires(s.presignExpiry))
	if err != nil {
		return "", wrapS3Err(fmt.Errorf("presign get: %w", err))
	}
	return req.URL, nil
}

func (s *ObjectStore) Delete(ctx context.Context, objectKey string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objectKey),
	})
	return wrapS3Err(err)
}

// MaxSignatureSizeBytes is the enforced upper bound for signature images.
// Clients are told this value upfront via PresignResponse.MaxFileSizeBytes.
// ComputeHash rejects objects that exceed it before they exhaust memory.
const MaxSignatureSizeBytes = 1 * 1024 * 1024 // 1 MB

// ComputeHash downloads the object (up to 10 MB) and returns its SHA-256 hex digest.
func (s *ObjectStore) ComputeHash(ctx context.Context, objectKey string) (string, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(objectKey),
	})
	if err != nil {
		var nsk *s3types.NoSuchKey
		if errors.As(err, &nsk) {
			return "", domain.NewError(domain.ErrUserNotFound, "signature object not found in S3")
		}
		return "", wrapS3Err(fmt.Errorf("get object for hash: %w", err))
	}
	defer out.Body.Close() //nolint:errcheck

	h := sha256.New()
	limited := io.LimitReader(out.Body, MaxSignatureSizeBytes+1)
	n, err := io.Copy(h, limited)
	if err != nil {
		return "", fmt.Errorf("hash object: %w", err)
	}
	if n > MaxSignatureSizeBytes {
		return "", domain.NewError(domain.ErrInvalidSize, fmt.Sprintf("signature image exceeds the %d byte limit", MaxSignatureSizeBytes))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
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
