package http

import (
	"errors"
	"net/http"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel/trace"
)

func unwrapDomainError(err error) (*domain.DomainError, bool) {
	var de *domain.DomainError
	if errors.As(err, &de) {
		return de, true
	}
	return nil, false
}

// mustRC extracts the typed request context from the Gin context.
// It writes a 401 response and returns (nil, false) when the context is absent,
// which happens only if the middleware chain is misconfigured.
// Callers must return immediately on false.
func mustRC(c *gin.Context) (*requestctx.RequestContext, bool) {
	rc, ok := requestctx.FromContext(c.Request.Context())
	if !ok {
		c.AbortWithStatusJSON(http.StatusUnauthorized, newErrorResponse(c, "missing_context", "request context not set — check middleware configuration", nil))
		return nil, false
	}
	return rc, true
}

// newErrorResponse builds a fully-populated ErrorResponse with both the
// LLD §17 fields (error, status, trace_id, request_id) and the legacy fields
// (code, message, details). Handlers should use this helper for every error
// path so the wire shape stays consistent across the service. c may be nil in
// tests; trace_id and request_id are then omitted.
func newErrorResponse(c *gin.Context, code, message string, details []ValidationError) ErrorResponse {
	er := ErrorResponse{
		Error:   code,
		Code:    code,
		Message: message,
		Details: details,
	}
	if c != nil {
		er.Status = domainErrorStatus(code)
		// Prefer gincommon's own cached trace ID (set by TracingMiddleware) so
		// this doesn't redo the same span lookup; fall back to reading the
		// span directly for callers that reach this function outside the full
		// middleware chain (e.g. unit tests that attach a span without
		// running TracingMiddleware).
		if traceID := gincommon.TraceIDFromContext(c); traceID != "" {
			er.TraceID = traceID
		} else if span := trace.SpanFromContext(c.Request.Context()); span.SpanContext().IsValid() {
			er.TraceID = span.SpanContext().TraceID().String()
		}
		// gincommon's RequestIDMiddleware stores the canonical (validated /
		// normalized) request ID in the Gin context under a private key.
		// Prefer that source; fall back to the request/response header so the
		// helper still works when this handler is invoked outside the full
		// middleware chain (e.g. unit tests that only mount the handler).
		if rid := gincommon.RequestIDFromContext(c); rid != "" {
			er.RequestID = rid
		} else if rid := c.GetHeader("X-Request-ID"); rid != "" {
			er.RequestID = rid
		} else if rid := c.Writer.Header().Get("X-Request-ID"); rid != "" {
			er.RequestID = rid
		}
	}
	return er
}
