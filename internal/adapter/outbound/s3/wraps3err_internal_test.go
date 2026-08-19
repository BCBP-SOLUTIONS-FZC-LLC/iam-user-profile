// Package s3 — internal white-box tests for wrapS3Err.
// These tests live in package s3 (not s3_test) so they can call the unexported
// wrapS3Err function directly, exercising branches that are unreachable through
// the public API (DomainError pass-through and plain-network-error mapping).
package s3

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	s3pkg "github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestWrapS3Err_Nil_ReturnsNil covers the nil early-return.
func TestWrapS3Err_Nil_ReturnsNil(t *testing.T) {
	assert.Nil(t, wrapS3Err(nil))
}

// TestWrapS3Err_DomainError_PassesThrough covers lines 119-121:
// errors.As(err, &de) == true → return err unchanged.
// This branch is unreachable from the public API because callers only pass
// raw SDK errors; wrapS3Err itself never receives a DomainError from the SDK.
func TestWrapS3Err_DomainError_PassesThrough(t *testing.T) {
	de := domain.NewError(domain.ErrUserNotFound, "not found")
	result := wrapS3Err(de)
	require.Error(t, result)
	// Must be the exact same error — no wrapping.
	assert.Equal(t, de, result)
}

// TestWrapS3Err_ContextCanceled_PassesThrough covers the context.Canceled branch.
func TestWrapS3Err_ContextCanceled_PassesThrough(t *testing.T) {
	result := wrapS3Err(context.Canceled)
	assert.ErrorIs(t, result, context.Canceled)
}

// TestWrapS3Err_ContextDeadlineExceeded_PassesThrough covers context.DeadlineExceeded.
func TestWrapS3Err_ContextDeadlineExceeded_PassesThrough(t *testing.T) {
	result := wrapS3Err(context.DeadlineExceeded)
	assert.ErrorIs(t, result, context.DeadlineExceeded)
}

// TestWrapS3Err_5xxHTTPError_ReturnsDependencyUnavailable covers the 5xx branch
// inside the smithyhttp.ResponseError check.
func TestWrapS3Err_5xxHTTPError_ReturnsDependencyUnavailable(t *testing.T) {
	httpResp := &http.Response{StatusCode: http.StatusInternalServerError}
	httpErr := &smithyhttp.ResponseError{
		Response: &smithyhttp.Response{Response: httpResp},
		Err:      fmt.Errorf("internal server error"),
	}
	result := wrapS3Err(httpErr)
	require.Error(t, result)
	assert.True(t, errors.Is(result, domain.ErrDependencyUnavailable),
		"5xx HTTP errors must map to ErrDependencyUnavailable, got: %v", result)
}

// TestWrapS3Err_4xxHTTPError_PassesThrough covers line 130:
// the `return err` for 4xx — not a transient outage, so pass through as-is.
func TestWrapS3Err_4xxHTTPError_PassesThrough(t *testing.T) {
	httpResp := &http.Response{StatusCode: http.StatusForbidden}
	httpErr := &smithyhttp.ResponseError{
		Response: &smithyhttp.Response{Response: httpResp},
		Err:      fmt.Errorf("forbidden"),
	}
	result := wrapS3Err(httpErr)
	require.Error(t, result)
	// 4xx must NOT be wrapped as DomainError — it is returned unchanged.
	var de *domain.DomainError
	assert.False(t, errors.As(result, &de),
		"4xx errors must NOT be wrapped as DomainError, got: %v", result)
	// The original smithyhttp error must be accessible via errors.As.
	var respErr *smithyhttp.ResponseError
	assert.True(t, errors.As(result, &respErr),
		"original ResponseError must be unwrappable from the 4xx pass-through")
}

// TestWrapS3Err_PlainError_ReturnsStorageServiceUnreachable covers line 133:
// a plain error (no HTTP response, no domain error, no context error) triggers
// the "storage service unreachable" branch — network-level failures.
func TestWrapS3Err_PlainError_ReturnsStorageServiceUnreachable(t *testing.T) {
	plain := fmt.Errorf("connection reset by peer")
	result := wrapS3Err(plain)
	require.Error(t, result)
	assert.True(t, errors.Is(result, domain.ErrDependencyUnavailable),
		"plain network errors must map to ErrDependencyUnavailable, got: %v", result)
	assert.Contains(t, result.Error(), "unreachable",
		"error message must contain 'unreachable' to distinguish from 5xx 'unavailable'")
}

// ── PresignPut/PresignGet: credential error triggers the error return path ────

// TestPresignPut_CredentialError covers `return nil, wrapS3Err(...)` in PresignPut.
func TestPresignPut_CredentialError_ReturnsError(t *testing.T) {
	cfg, _ := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(aws.CredentialsProviderFunc(
			func(ctx context.Context) (aws.Credentials, error) {
				return aws.Credentials{}, fmt.Errorf("credential retrieval failed")
			},
		)),
	)
	client := s3pkg.NewFromConfig(cfg)
	store := New(client, "test-bucket", 15*time.Minute)

	_, err := store.PresignPut(context.Background(), uuid.New(), uuid.New(), "image/png", 1024)
	require.Error(t, err)
	// wrapS3Err wraps the credential error — just verify an error is returned
	assert.Error(t, err)
}

// TestPresignGet_CredentialError covers `return "", wrapS3Err(...)` in PresignGet.
func TestPresignGet_CredentialError_ReturnsError(t *testing.T) {
	cfg, _ := awsconfig.LoadDefaultConfig(context.Background(),
		awsconfig.WithRegion("us-east-1"),
		awsconfig.WithCredentialsProvider(aws.CredentialsProviderFunc(
			func(ctx context.Context) (aws.Credentials, error) {
				return aws.Credentials{}, fmt.Errorf("credential retrieval failed")
			},
		)),
	)
	client := s3pkg.NewFromConfig(cfg)
	store := New(client, "test-bucket", 15*time.Minute)

	_, err := store.PresignGet(context.Background(), "tenant/user/sig", "")
	require.Error(t, err)
	assert.Error(t, err)
}

// TestWrapS3Err_WrappedDomainError_PassesThrough verifies that a DomainError
// nested inside a fmt.Errorf wrap also triggers the domain pass-through (errors.As).
func TestWrapS3Err_WrappedDomainError_PassesThrough(t *testing.T) {
	inner := domain.NewError(domain.ErrVersionConflict, "version mismatch")
	wrapped := fmt.Errorf("outer: %w", inner)
	result := wrapS3Err(wrapped)
	require.Error(t, result)
	// errors.As finds the DomainError → pass through the outer wrapper unchanged.
	assert.Equal(t, wrapped, result,
		"wrapped DomainError must be returned unchanged")
}
