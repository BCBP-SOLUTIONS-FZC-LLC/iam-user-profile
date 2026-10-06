package port

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// ErrReplicaBucket wraps any DeleteAllVersions failure that occurred on the
// CRR replica bucket. The signature-erasure reconciler uses `errors.Is` to
// classify the failure — replica-side failures produce
// `error_reason=delete_replica` on the counter; primary-side failures
// produce `error_reason=delete_primary`. Kept in the port package so both
// the adapter and the service layer can reference the same sentinel without
// crossing the Clean-Architecture dependency direction.
var ErrReplicaBucket = errors.New("replica bucket erasure failed")

type PresignResult struct {
	URL       string
	ObjectKey string
	// ExpiresIn is how long URL stays valid (the store's configured expiry).
	ExpiresIn time.Duration
}

type SignatureConfirm struct {
	ObjectKey          string
	SignatureImageHash string
}

type ObjectStore interface {
	// PresignPut returns a short-lived PUT URL bound to contentType. byteSize
	// is bound into the presigned URL via content-length-range so S3 rejects
	// oversized uploads at the edge (LLD §10.3). A byteSize of 0 disables the
	// range binding (dev/test only).
	PresignPut(ctx context.Context, tenantID, userID uuid.UUID, contentType string, byteSize int64) (*PresignResult, error)
	// PresignGet returns a short-lived GET URL for objectKey. When versionID
	// is non-empty (GAP-01), the URL is pinned to that exact S3 object
	// version instead of whatever the bucket currently considers "current" —
	// preventing a later re-upload, or an out-of-order CRR replication
	// event, from silently changing what a previously-issued reference
	// resolves to. Pass "" for the pre-GAP-01, unpinned behavior.
	PresignGet(ctx context.Context, objectKey, versionID string) (string, error)
	// DeleteAllVersions removes every version and delete marker for the object
	// key. Used by the signature-erasure reconciler (LLD §8.7 K2) to satisfy
	// GDPR Art. 17 on a versioned bucket. Returns nil if the object never
	// existed.
	DeleteAllVersions(ctx context.Context, objectKey string) error
	// ComputeHash downloads objectKey and returns its SHA-256 hex digest
	// alongside the S3 object versionId the read-back observed (GAP-01) —
	// empty when the bucket is unversioned. Called at ConfirmSignature time,
	// this is the only point the service can learn the version S3 actually
	// assigned to the just-uploaded object.
	ComputeHash(ctx context.Context, objectKey string) (hash string, versionID string, err error)
}
