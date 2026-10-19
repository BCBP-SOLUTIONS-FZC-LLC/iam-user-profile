package http

// ProblemDetails is the RFC 9457 application/problem+json response schema used in
// Swaggo @Failure annotations. It mirrors platform-gincommon/pkg/problem.Problem
// exactly so the generated OpenAPI spec matches the wire format; all serialization
// is still owned by platform-gincommon — this struct is Swaggo documentation metadata
// only, never instantiated by service code.
//
// See: github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem
type ProblemDetails struct {
	// Type is the absolute type URI identifying the error class.
	// example: https://errors.company.com/user-profile/user-not-found
	Type string `json:"type"`
	// Title is the short, fixed summary of the problem type.
	// example: User Not Found
	Title string `json:"title"`
	// Status mirrors the HTTP response status code.
	// example: 404
	Status int `json:"status"`
	// Detail is an occurrence-specific sentence. Never contains internal error text.
	// example: user not found
	Detail string `json:"detail,omitempty"`
	// Instance is the request path.
	// example: /api/v1/users/a1b2c3d4-e5f6-7890-abcd-ef1234567890
	Instance string `json:"instance,omitempty"`
	// TraceID correlates the response with server logs and traces.
	// example: 4bf92f3577b34da6a3ce929d0e0e4736
	TraceID string `json:"traceId,omitempty"`
	// ErrorCode is the stable, machine-readable UPPER_SNAKE_CASE code.
	// example: USER_NOT_FOUND
	ErrorCode string `json:"errorCode,omitempty"`
	// TenantID is set only for requests with a verified tenant context.
	// example: 550e8400-e29b-41d4-a716-446655440000
	TenantID string `json:"tenantId,omitempty"`
	// Timestamp is when the problem was created (RFC 3339 UTC, second precision).
	// example: 2026-10-17T14:30:00Z
	Timestamp string `json:"timestamp,omitempty"`
	// ValidationErrors lists the invalid fields for validation-failed problems.
	ValidationErrors []FieldValidationError `json:"validationErrors,omitempty"`
}

// FieldValidationError is one entry in the validationErrors extension of a
// validation-failed ProblemDetails response.
type FieldValidationError struct {
	// Field is the JSON path of the invalid field.
	// example: display_name
	Field string `json:"field"`
	// Message is a fixed phrase describing the failure (never echoes the value).
	// example: must be 200 characters or fewer
	Message string `json:"message"`
}
