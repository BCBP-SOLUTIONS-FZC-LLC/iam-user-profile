package domain

import "errors"

var (
	ErrUserNotFound       = errors.New("user_not_found")
	ErrUserAlreadyExists  = errors.New("user_already_exists")
	ErrVersionConflict    = errors.New("version_conflict")
	ErrInvalidVersion     = errors.New("invalid_version")
	ErrInvalidDelegate    = errors.New("invalid_delegate")
	ErrInvalidTimezone    = errors.New("invalid_timezone")
	ErrInvalidLocale      = errors.New("invalid_locale")
	ErrUnknownModel       = errors.New("unknown_model")
	ErrInvalidChannel     = errors.New("invalid_channel")
	ErrInvalidUrgency     = errors.New("invalid_urgency_threshold")
	ErrInvalidContentType = errors.New("invalid_content_type")
	ErrInvalidSize        = errors.New("invalid_size")
	ErrHashMismatch       = errors.New("hash_mismatch")
	ErrOOOWindowInvalid   = errors.New("invalid_ooo_window")
	// ErrOOOWindowConflict: a future OOO window cannot be stored while the
	// user's current absence is still in progress and ends before it starts.
	ErrOOOWindowConflict     = errors.New("ooo_window_conflict")
	ErrInsufficientPerms     = errors.New("insufficient_permissions")
	ErrRateLimited           = errors.New("rate_limited")
	ErrDependencyUnavailable = errors.New("dependency_unavailable")
	// ErrSignatureErasurePending: the previous signature is still being
	// erased (signature_erasure_pending=true). A new upload must wait for the
	// reconciler — its object key is the same, so an upload accepted now
	// would be erased with the old one (LLD §8.7 K2).
	ErrSignatureErasurePending = errors.New("signature_erasure_pending")
)

// DomainError wraps a sentinel error with a human-readable message and optional detail.
type DomainError struct {
	Code    string
	Message string
	Cause   error
}

func (e *DomainError) Error() string { return e.Code + ": " + e.Message }
func (e *DomainError) Unwrap() error { return e.Cause }

// NewError creates a DomainError whose Cause is the given sentinel.
func NewError(sentinel error, message string) *DomainError {
	return &DomainError{Code: sentinel.Error(), Message: message, Cause: sentinel}
}
