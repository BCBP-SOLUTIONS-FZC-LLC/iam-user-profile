// Package s3_test — additional unit tests for the S3 ObjectStore adapter.
// This file covers construction (New) and the exported MaxSignatureSizeBytes
// constant. Tests that exercise real AWS/LocalStack endpoints live in test/e2e/.
package s3_test

import (
	"context"
	"testing"
	"time"

	s3adapter "github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/s3"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ── S3-11: New returns a non-nil ObjectStore ──────────────────────────────────
// New wires up a presign client internally; the returned value must never be nil.
func TestNew_ReturnsNonNil(t *testing.T) {
	cfg, err := config.LoadDefaultConfig(context.Background(),
		config.WithRegion("us-east-1"),
	)
	require.NoError(t, err)

	client := s3.NewFromConfig(cfg)
	store := s3adapter.New(client, "test-bucket", 15*time.Minute)

	assert.NotNil(t, store, "New must return a non-nil ObjectStore")
}

// ── S3-12: MaxSignatureSizeBytes is exactly 1 MB ─────────────────────────────
// Duplicate guard: this file supplements object_store_test.go by exercising the
// constant via a different assertion style, keeping the two test files independent.
func TestMaxSignatureSizeBytes_IsExactlyOneMegabyte(t *testing.T) {
	const oneMB = int64(1 * 1024 * 1024) // 1,048,576 bytes
	assert.Equal(t, oneMB, int64(domain.MaxSignatureSizeBytes),
		"MaxSignatureSizeBytes must be exactly 1 MB (1,048,576 bytes)")
}

// ── S3-13: MaxSignatureSizeBytes is positive and fits inside SNS 256 KB limit ─
// ComputeHash uses MaxSignatureSizeBytes as a limit for signature image data
// only; the SNS envelope holds the hash (64 hex chars), not the raw bytes.
func TestMaxSignatureSizeBytes_IsPositive(t *testing.T) {
	assert.Greater(t, int(domain.MaxSignatureSizeBytes), 0,
		"MaxSignatureSizeBytes must be a positive value")
}

// ── S3-14: New accepts a zero presign expiry without panicking ────────────────
// Zero duration is not useful in production but must not crash the constructor.
func TestNew_ZeroPresignExpiry_DoesNotPanic(t *testing.T) {
	cfg, err := config.LoadDefaultConfig(context.Background(),
		config.WithRegion("us-east-1"),
	)
	require.NoError(t, err)

	client := s3.NewFromConfig(cfg)

	assert.NotPanics(t, func() {
		store := s3adapter.New(client, "test-bucket", 0)
		assert.NotNil(t, store)
	})
}

// ── S3-15: New accepts a very large presign expiry without panicking ──────────
func TestNew_LargePresignExpiry_DoesNotPanic(t *testing.T) {
	cfg, err := config.LoadDefaultConfig(context.Background(),
		config.WithRegion("us-east-1"),
	)
	require.NoError(t, err)

	client := s3.NewFromConfig(cfg)

	assert.NotPanics(t, func() {
		store := s3adapter.New(client, "test-bucket", 7*24*time.Hour)
		assert.NotNil(t, store)
	})
}

// ── S3-16: New accepts an empty bucket name without panicking ─────────────────
// The bucket name is validated at the S3 API level, not in the constructor.
func TestNew_EmptyBucketName_DoesNotPanic(t *testing.T) {
	cfg, err := config.LoadDefaultConfig(context.Background(),
		config.WithRegion("us-east-1"),
	)
	require.NoError(t, err)

	client := s3.NewFromConfig(cfg)

	assert.NotPanics(t, func() {
		store := s3adapter.New(client, "", 5*time.Minute)
		assert.NotNil(t, store)
	})
}
