package http

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/trace"
)

// NormalizeAuthErrors patches 401 responses that platform-gincommon's own
// RequireAuth/ContextMiddleware emit before GUCBridgeMiddleware ever runs —
// those carry {error, status, trace_id, request_id} with no "code" field,
// unlike every other error path in this service (see newErrorResponse),
// which always includes one. Buffers the response so a missing "code" can
// be injected without gincommon needing to change.
func NormalizeAuthErrors() gin.HandlerFunc {
	return func(c *gin.Context) {
		buf := &bufferedWriter{ResponseWriter: c.Writer, buf: &bytes.Buffer{}}
		c.Writer = buf
		c.Next()
		if buf.status == http.StatusUnauthorized {
			var raw map[string]any
			if err := json.Unmarshal(buf.buf.Bytes(), &raw); err == nil {
				if _, hasCode := raw["code"]; !hasCode {
					raw["code"] = "missing_identity_headers"
					raw["error"] = "missing_identity_headers"
					rewritten, _ := json.Marshal(raw)
					buf.ResponseWriter.Header().Set("Content-Type", "application/json; charset=utf-8")
					buf.ResponseWriter.WriteHeader(http.StatusUnauthorized)
					_, _ = buf.ResponseWriter.Write(rewritten)
					return
				}
			}
		}
		if buf.status != 0 {
			buf.ResponseWriter.WriteHeader(buf.status)
		}
		_, _ = buf.ResponseWriter.Write(buf.buf.Bytes())
	}
}

type bufferedWriter struct {
	gin.ResponseWriter
	buf    *bytes.Buffer
	status int
}

func (w *bufferedWriter) WriteHeader(code int) { w.status = code }
func (w *bufferedWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.buf.Write(b)
}
func (w *bufferedWriter) Status() int {
	if w.status == 0 {
		return w.ResponseWriter.Status()
	}
	return w.status
}
func (w *bufferedWriter) Written() bool { return w.buf.Len() > 0 || w.status != 0 }
func (w *bufferedWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// GUCBridgeMiddleware must run after gincommon.ProtectedMiddlewares.
// It reads the gincommon RequestContext and:
//  1. Stores a typed requestctx.RequestContext (uuid.UUID IDs) for handlers.
//  2. Calls pgcommon.WithGUCSet so the pool injects RLS GUCs on every transaction.
func GUCBridgeMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		platformRc, ok := gincommon.RequestContext(c)
		if !ok {
			c.Next()
			return
		}

		// "iam-system" is the documented system principal used by internal callers
		// (Event Consumer, Org & Membership). It is intentionally not a UUID; the
		// typed RequestContext stores uuid.Nil and handlers check HasRole("iam-system").
		// Any other non-UUID user ID is a misconfigured gateway and gets a 401.
		userID, err := uuid.Parse(platformRc.UserID)
		if err != nil && platformRc.UserID != "iam-system" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, newErrorResponse(c, "invalid_identity", "x-user-id header is not a valid UUID", nil))
			return
		}
		tenantID, err := uuid.Parse(platformRc.TenantID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, newErrorResponse(c, "invalid_identity", "x-tenant-id header is not a valid UUID", nil))
			return
		}

		// Typed request context for handlers
		rc := &requestctx.RequestContext{
			UserID:    userID,
			TenantID:  tenantID,
			Roles:     platformRc.Roles,
			ClientIP:  platformRc.ClientIP,
			UserAgent: c.Request.Header.Get("User-Agent"),
		}
		ctx := requestctx.WithContext(c.Request.Context(), rc)

		// WithGUCSet (not WithValidatedGUCSet) is deliberate: both user ID and
		// tenant ID are already parsed as uuid.UUID above, so the values stored
		// in the GUC set are structurally valid before they reach the DB.
		// WithValidatedGUCSet would re-validate the same strings at the pool
		// layer with no additional safety gain (LLD §3.3.2 — accepted).
		g, _ := pgcommon.GUCSetFromContext(ctx)
		g.UserID = platformRc.UserID
		g.TenantID = platformRc.TenantID
		g.TenantRoles = platformRc.Roles
		ctx = pgcommon.WithGUCSet(ctx, g)

		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// RequireJSONContentType rejects POST/PUT/PATCH requests that do not declare
// application/json as their Content-Type. Applied at the write-route level so
// handlers can rely on the body decoder receiving JSON (LLD §5.1). Requests
// with no body or non-mutating methods pass through untouched.
//
// The status code is 415 Unsupported Media Type — an HTTP-level protocol
// error that is intentionally distinct from the 422 `invalid_content_type`
// domain error emitted by signature-body validation (see LLD §17). Using
// `unsupported_media_type` (415) here keeps a single error code from
// straddling two different HTTP statuses.
func RequireJSONContentType() gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch:
		default:
			c.Next()
			return
		}
		if c.Request.ContentLength == 0 {
			c.Next()
			return
		}
		ct := c.ContentType()
		if ct != "application/json" {
			c.AbortWithStatusJSON(http.StatusUnsupportedMediaType, newErrorResponse(c, "unsupported_media_type", "Content-Type must be application/json", nil))
			return
		}
		c.Next()
	}
}

// RequireSystemRole is a Gin middleware that rejects any caller that does not
// present the "iam-system" role. Apply to internal route groups as defense-in-depth
// alongside the Kubernetes NetworkPolicy that prevents external traffic.
func RequireSystemRole() gin.HandlerFunc {
	return func(c *gin.Context) {
		rc, ok := mustRC(c)
		if !ok {
			return
		}
		if !rc.HasRole("iam-system") {
			c.AbortWithStatusJSON(http.StatusForbidden, newErrorResponse(c, "insufficient_permissions", "internal routes require iam-system role", nil))
			return
		}
		c.Next()
	}
}

// handleError maps domain errors to HTTP status codes and logs unhandled errors
// via the injected Zap-backed logger so they reach the same sink as all other logs.
// Every branch (domain-error 4xx and unhandled 5xx) carries trace_id / tenant_id
// / user_id so log lines correlate with the request in downstream tools
// (LLD §11.3). Domain errors emit at WARN, unhandled errors at ERROR — this
// keeps 409/422 discoverable in structured logs without polluting the error
// stream that pages operators.
func handleError(c *gin.Context, err error, log HandlerLogger) {
	if de, ok := unwrapDomainError(err); ok {
		status := domainErrorStatus(de.Code)
		log.Warn("domain error", errorLogFields(c, err, de.Code, status))
		c.AbortWithStatusJSON(status, newErrorResponse(c, de.Code, de.Message, nil))
		return
	}
	// Raw PgError that wrapConnErr missed (tests / future missed wrap).
	// Classes 08/53/57/58 are availability failures → 503 without importing
	// pgconn (pgcommon helpers + SQLSTATE text), matching org-membership.
	if pgcommon.IsConnectionException(err) || pgcommon.IsInsufficientResources(err) || isOperatorOrSystemErrorSQLState(err) {
		log.Error("database unavailable", errorLogFields(c, err, "dependency_unavailable", http.StatusServiceUnavailable))
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, newErrorResponse(c, "dependency_unavailable", "database unavailable", nil))
		return
	}
	log.Error("unhandled error", errorLogFields(c, err, "internal_error", http.StatusInternalServerError))
	msg := "an unexpected error occurred"
	if appEnv := os.Getenv("APP_ENV"); appEnv == "dev" || appEnv == "local" {
		msg = err.Error()
	}
	c.AbortWithStatusJSON(http.StatusInternalServerError, newErrorResponse(c, "internal_error", msg, nil))
}

// isOperatorOrSystemErrorSQLState reports SQLSTATE class 57/58 without
// importing pgconn — pgcommon v1.3.0 covers 08/53 but not these two.
func isOperatorOrSystemErrorSQLState(err error) bool {
	if !pgcommon.IsPgError(err) {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "SQLSTATE 57") || strings.Contains(msg, "SQLSTATE 58")
}

// errorLogFields builds a structured field set for the error-logging path.
// Shared by both branches of handleError so trace_id / tenant_id / user_id
// are always emitted in the same shape and downstream Grafana/Loki queries
// have consistent field names to key off.
func errorLogFields(c *gin.Context, err error, code string, status int) map[string]any {
	fields := map[string]any{
		"error":    err.Error(),
		"code":     code,
		"status":   status,
		"path":     c.Request.URL.Path,
		"method":   c.Request.Method,
		"endpoint": c.FullPath(),
	}
	// Prefer gincommon's own cached trace ID (set by TracingMiddleware) so this
	// doesn't redo the same span lookup; fall back to reading the span
	// directly for callers that reach this function outside the full
	// middleware chain (e.g. unit tests that attach a span without running
	// TracingMiddleware).
	if traceID := gincommon.TraceIDFromContext(c); traceID != "" {
		fields["trace_id"] = traceID
	} else if span := trace.SpanFromContext(c.Request.Context()); span.SpanContext().IsValid() {
		fields["trace_id"] = span.SpanContext().TraceID().String()
	}
	if rc, ok := requestctx.FromContext(c.Request.Context()); ok {
		fields["user_id"] = rc.UserID.String()
		fields["tenant_id"] = rc.TenantID.String()
	}
	return fields
}

// domainErrorStatus maps LLD §17 error codes to HTTP status codes. Every code
// listed in the LLD taxonomy has an explicit case; unknown codes fall through
// to 500 so a mis-typed domain error surfaces loudly rather than silently
// masquerading as a client error.
func domainErrorStatus(code string) int {
	switch code {
	case "user_not_found", "signature_not_found":
		return http.StatusNotFound
	case "user_already_exists", "version_conflict", "duplicate_request", "signature_erasure_pending",
		"ooo_window_conflict":
		return http.StatusConflict
	case "insufficient_permissions":
		return http.StatusForbidden
	case "missing_context", "invalid_identity":
		return http.StatusUnauthorized
	case "rate_limited":
		return http.StatusTooManyRequests
	case "dependency_unavailable":
		return http.StatusServiceUnavailable
	case "invalid_size":
		return http.StatusRequestEntityTooLarge
	case "invalid_version", "invalid_delegate", "invalid_timezone", "invalid_locale",
		"unknown_model", "invalid_channel", "invalid_urgency_threshold",
		"invalid_content_type", "hash_mismatch", "invalid_ooo_window",
		"validation_failed", "idempotency_key_reuse":
		return http.StatusUnprocessableEntity
	case "invalid_request", "invalid_id", "empty_patch", "empty_batch",
		"too_many_ids", "bad_request", "invalid_idempotency_key",
		"duplicate_event_type", "tenant_mismatch":
		return http.StatusBadRequest
	case "unsupported_media_type":
		return http.StatusUnsupportedMediaType
	default:
		return http.StatusInternalServerError
	}
}
