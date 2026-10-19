package http

import (
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
)

// Domain-specific RFC 9457 Problem types (LLD §17).
// Each preserves the service's error code semantics while standardising the wire
// format to application/problem+json. Defined with MustType so mis-configuration
// panics at startup rather than silently emitting wrong types at runtime.
var (
	typeUserNotFound            = problem.MustType("user-profile", "user-not-found", "User Not Found", 404, "USER_NOT_FOUND")
	typeSignatureNotFound       = problem.MustType("user-profile", "signature-not-found", "Signature Not Found", 404, "SIGNATURE_NOT_FOUND")
	typeUserAlreadyExists       = problem.MustType("user-profile", "user-already-exists", "User Already Exists", 409, "USER_ALREADY_EXISTS")
	typeVersionConflict         = problem.MustType("user-profile", "version-conflict", "Version Conflict", 409, "VERSION_CONFLICT")
	typeDuplicateRequest        = problem.MustType("user-profile", "duplicate-request", "Duplicate Request", 409, "DUPLICATE_REQUEST")
	typeSignatureErasurePending = problem.MustType("user-profile", "signature-erasure-pending", "Signature Erasure Pending", 409, "SIGNATURE_ERASURE_PENDING")
	typeOOOWindowConflict       = problem.MustType("user-profile", "ooo-window-conflict", "OOO Window Conflict", 409, "OOO_WINDOW_CONFLICT")
	typeDomainRateLimited       = problem.MustType("user-profile", "rate-limited", "Rate Limit Exceeded", 429, "RATE_LIMITED")
	typeDependencyUnavailable   = problem.MustType("user-profile", "dependency-unavailable", "Dependency Unavailable", 503, "DEPENDENCY_UNAVAILABLE")
	typeInvalidSize             = problem.MustType("user-profile", "invalid-size", "Payload Too Large", 413, "INVALID_SIZE")
	typeInvalidVersion          = problem.MustType("user-profile", "invalid-version", "Invalid Version", 422, "INVALID_VERSION")
	typeInvalidDelegate         = problem.MustType("user-profile", "invalid-delegate", "Invalid Delegate", 422, "INVALID_DELEGATE")
	typeInvalidTimezone         = problem.MustType("user-profile", "invalid-timezone", "Invalid Timezone", 422, "INVALID_TIMEZONE")
	typeInvalidLocale           = problem.MustType("user-profile", "invalid-locale", "Invalid Locale", 422, "INVALID_LOCALE")
	typeUnknownModel            = problem.MustType("user-profile", "unknown-model", "Unknown Model", 422, "UNKNOWN_MODEL")
	typeInvalidChannel          = problem.MustType("user-profile", "invalid-channel", "Invalid Channel", 422, "INVALID_CHANNEL")
	typeInvalidUrgencyThreshold = problem.MustType("user-profile", "invalid-urgency-threshold", "Invalid Urgency Threshold", 422, "INVALID_URGENCY_THRESHOLD")
	typeInvalidContentType      = problem.MustType("user-profile", "invalid-content-type", "Invalid Content Type", 422, "INVALID_CONTENT_TYPE")
	typeHashMismatch            = problem.MustType("user-profile", "hash-mismatch", "Hash Mismatch", 422, "HASH_MISMATCH")
	typeInvalidOOOWindow        = problem.MustType("user-profile", "invalid-ooo-window", "Invalid OOO Window", 422, "INVALID_OOO_WINDOW")
	typeValidationFailed        = problem.MustType("user-profile", "validation-failed", "Validation Failed", 422, "VALIDATION_FAILED")
	typeIdempotencyKeyReuse     = problem.MustType("user-profile", "idempotency-key-reuse", "Idempotency Key Reuse", 422, "IDEMPOTENCY_KEY_REUSE")
	typeInvalidRequest          = problem.MustType("user-profile", "invalid-request", "Invalid Request", 400, "INVALID_REQUEST")
	typeInvalidID               = problem.MustType("user-profile", "invalid-id", "Invalid ID", 400, "INVALID_ID")
	typeEmptyPatch              = problem.MustType("user-profile", "empty-patch", "Empty Patch", 400, "EMPTY_PATCH")
	typeEmptyBatch              = problem.MustType("user-profile", "empty-batch", "Empty Batch", 400, "EMPTY_BATCH")
	typeTooManyIDs              = problem.MustType("user-profile", "too-many-ids", "Too Many IDs", 400, "TOO_MANY_IDS")
	typeInvalidIdempotencyKey   = problem.MustType("user-profile", "invalid-idempotency-key", "Invalid Idempotency Key", 400, "INVALID_IDEMPOTENCY_KEY")
	typeDuplicateEventType      = problem.MustType("user-profile", "duplicate-event-type", "Duplicate Event Type", 400, "DUPLICATE_EVENT_TYPE")
	typeTenantMismatch          = problem.MustType("user-profile", "tenant-mismatch", "Tenant Mismatch", 400, "TENANT_MISMATCH")
)

// domainErrorTypes maps LLD §17 error codes to their registered problem types.
var domainErrorTypes = map[string]problem.Type{
	"user_not_found":            typeUserNotFound,
	"signature_not_found":       typeSignatureNotFound,
	"user_already_exists":       typeUserAlreadyExists,
	"version_conflict":          typeVersionConflict,
	"duplicate_request":         typeDuplicateRequest,
	"signature_erasure_pending": typeSignatureErasurePending,
	"ooo_window_conflict":       typeOOOWindowConflict,
	"rate_limited":              typeDomainRateLimited,
	"dependency_unavailable":    typeDependencyUnavailable,
	"invalid_size":              typeInvalidSize,
	"invalid_version":           typeInvalidVersion,
	"invalid_delegate":          typeInvalidDelegate,
	"invalid_timezone":          typeInvalidTimezone,
	"invalid_locale":            typeInvalidLocale,
	"unknown_model":             typeUnknownModel,
	"invalid_channel":           typeInvalidChannel,
	"invalid_urgency_threshold": typeInvalidUrgencyThreshold,
	"invalid_content_type":      typeInvalidContentType,
	"hash_mismatch":             typeHashMismatch,
	"invalid_ooo_window":        typeInvalidOOOWindow,
	"validation_failed":         typeValidationFailed,
	"idempotency_key_reuse":     typeIdempotencyKeyReuse,
	"invalid_request":           typeInvalidRequest,
	"invalid_id":                typeInvalidID,
	"empty_patch":               typeEmptyPatch,
	"empty_batch":               typeEmptyBatch,
	"too_many_ids":              typeTooManyIDs,
	"bad_request":               problem.TypeBadRequest,
	"invalid_idempotency_key":   typeInvalidIdempotencyKey,
	"duplicate_event_type":      typeDuplicateEventType,
	"tenant_mismatch":           typeTenantMismatch,
	"insufficient_permissions":  problem.TypeForbidden,
	"missing_context":           problem.TypeUnauthorized,
	"invalid_identity":          problem.TypeUnauthorized,
	"unsupported_media_type":    problem.TypeUnsupportedMediaType,
}

// domainErrorToProblem converts a *domain.DomainError to a *problem.Error using the
// registered type registry. Unknown domain codes fall through to 500 internal-error.
func domainErrorToProblem(de *domain.DomainError) *problem.Error {
	if t, ok := domainErrorTypes[de.Code]; ok {
		return problem.NewError(t, de.Message)
	}
	return problem.NewInternalError(de)
}
