package http

import "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"

// ProblemDetails is the RFC 9457 application/problem+json body of every error
// response, referenced by the Swaggo @Failure annotations. It is an alias of the
// platform-gincommon type so the generated OpenAPI spec cannot drift from the
// wire format; service code never builds it — platform-gincommon renders every
// problem.
type ProblemDetails = problem.Problem
