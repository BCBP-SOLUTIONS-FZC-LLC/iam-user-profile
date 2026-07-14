package port

import (
	"context"

	"github.com/google/uuid"
)

type PresignResult struct {
	URL       string
	ObjectKey string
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
	PresignGet(ctx context.Context, objectKey string) (string, error)
	Delete(ctx context.Context, objectKey string) error
	// DeleteAllVersions removes every version and delete marker for the object
	// key. Used by the signature-erasure reconciler (LLD §8.7 K2) to satisfy
	// GDPR Art. 17 on a versioned bucket. Returns nil if the object never
	// existed.
	DeleteAllVersions(ctx context.Context, objectKey string) error
	ComputeHash(ctx context.Context, objectKey string) (string, error)
}
