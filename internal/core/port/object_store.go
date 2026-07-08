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
	PresignPut(ctx context.Context, tenantID, userID uuid.UUID, contentType string) (*PresignResult, error)
	PresignGet(ctx context.Context, objectKey string) (string, error)
	Delete(ctx context.Context, objectKey string) error
	ComputeHash(ctx context.Context, objectKey string) (string, error)
}
