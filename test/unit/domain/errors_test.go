package domain_test

import (
	"errors"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewError_CodeMatchesSentinel(t *testing.T) {
	err := domain.NewError(domain.ErrUserNotFound, "user 123 not found")
	assert.Equal(t, "user_not_found", err.Code)
	assert.Equal(t, "user 123 not found", err.Message)
}

func TestNewError_ErrorsIs_Sentinel(t *testing.T) {
	err := domain.NewError(domain.ErrUserNotFound, "not found")
	assert.True(t, errors.Is(err, domain.ErrUserNotFound))
}

func TestNewError_ErrorsIs_WrongSentinel(t *testing.T) {
	err := domain.NewError(domain.ErrUserNotFound, "not found")
	assert.False(t, errors.Is(err, domain.ErrVersionConflict))
}

func TestNewError_ErrorString_ContainsCodeAndMessage(t *testing.T) {
	err := domain.NewError(domain.ErrVersionConflict, "version mismatch")
	assert.Contains(t, err.Error(), "version_conflict")
	assert.Contains(t, err.Error(), "version mismatch")
}

func TestNewError_DomainError_Unwrap(t *testing.T) {
	de := domain.NewError(domain.ErrInvalidTimezone, "bad tz")
	var domErr *domain.DomainError
	require.True(t, errors.As(de, &domErr))
	assert.Equal(t, "invalid_timezone", domErr.Code)
}

func TestAllSentinels_HaveUniqueErrorStrings(t *testing.T) {
	sentinels := []error{
		domain.ErrUserNotFound,
		domain.ErrVersionConflict,
		domain.ErrInvalidVersion,
		domain.ErrInvalidDelegate,
		domain.ErrInvalidTimezone,
		domain.ErrInvalidLocale,
		domain.ErrUnknownModel,
		domain.ErrInvalidChannel,
		domain.ErrInvalidUrgency,
		domain.ErrInvalidContentType,
		domain.ErrInvalidSize,
		domain.ErrHashMismatch,
		domain.ErrOOOWindowInvalid,
		domain.ErrInsufficientPerms,
		domain.ErrRateLimited,
	}
	seen := make(map[string]bool)
	for _, e := range sentinels {
		s := e.Error()
		assert.False(t, seen[s], "duplicate sentinel error string: %q", s)
		seen[s] = true
	}
}

// Table-driven test verifying each sentinel is distinct.
func TestSentinels_ErrorsIs_SelfOnly(t *testing.T) {
	tests := []struct {
		name     string
		sentinel error
	}{
		{"user_not_found", domain.ErrUserNotFound},
		{"version_conflict", domain.ErrVersionConflict},
		{"invalid_timezone", domain.ErrInvalidTimezone},
		{"invalid_locale", domain.ErrInvalidLocale},
		{"unknown_model", domain.ErrUnknownModel},
		{"invalid_channel", domain.ErrInvalidChannel},
		{"invalid_urgency", domain.ErrInvalidUrgency},
		{"hash_mismatch", domain.ErrHashMismatch},
		{"invalid_ooo_window", domain.ErrOOOWindowInvalid},
		{"insufficient_permissions", domain.ErrInsufficientPerms},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			wrapped := domain.NewError(tc.sentinel, "msg")
			assert.True(t, errors.Is(wrapped, tc.sentinel), "wrapped error must unwrap to sentinel")
			// Must NOT match a different sentinel
			assert.False(t, errors.Is(wrapped, domain.ErrRateLimited), "must not match wrong sentinel")
		})
	}
}
