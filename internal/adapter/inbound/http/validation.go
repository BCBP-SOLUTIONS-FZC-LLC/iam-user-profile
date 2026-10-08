package http

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/time/rate"
)

// HandlerLogger is the structured logging interface required by HTTP handlers.
// It matches the platform-gincommon port.Logger signature exactly so the
// Zap-backed logger from logger.NewLogger satisfies it directly.
type HandlerLogger interface {
	Debug(msg string, fields map[string]any)
	Info(msg string, fields map[string]any)
	Warn(msg string, fields map[string]any)
	Error(msg string, fields map[string]any)
}

// usernameRe accepts alphanumeric, hyphens, and underscores (no spaces, no unicode).
// Length enforced by binding tags (min=3, max=64).
// Handlers must normalize to lowercase before the service-layer validator runs.
var usernameRe = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

// phoneRe allows an optional leading + followed by digits, spaces, dashes, and
// parentheses — covers E.164, national, and common display formats.
var phoneRe = regexp.MustCompile(`^\+?[0-9()\-\s]{7,20}$`)

// eventTypeRe allows lowercase letters, digits, and underscores (snake_case
// event names like "document.approved" or "user_created").
var eventTypeRe = regexp.MustCompile(`^[a-zA-Z0-9_.]+$`)

// RegisterValidators registers custom validators with Gin's default validator.
// Call this once at startup before the router handles any traffic.
func RegisterValidators() {
	v, ok := binding.Validator.Engine().(*validator.Validate)
	if !ok {
		return
	}

	// username: alphabets and single spaces only (no digits, no special chars)
	// RegisterValidation only errors with empty tag or nil func — both impossible here.
	_ = v.RegisterValidation("username", func(fl validator.FieldLevel) bool {
		s := fl.Field().String()
		return s == "" || usernameRe.MatchString(s)
	})

	// phone: basic international phone format
	_ = v.RegisterValidation("phone", func(fl validator.FieldLevel) bool {
		s := strings.ReplaceAll(fl.Field().String(), " ", "")
		return s == "" || phoneRe.MatchString(s)
	})

	// event_type: snake_case / dot-separated identifiers
	_ = v.RegisterValidation("event_type", func(fl validator.FieldLevel) bool {
		s := fl.Field().String()
		return s != "" && eventTypeRe.MatchString(s)
	})
}

// bindJSONStrict decodes the JSON body and rejects unknown fields.
// Use instead of ShouldBindJSON to return 400 for unrecognised keys.
func bindJSONStrict(c *gin.Context, v any) error {
	dec := json.NewDecoder(c.Request.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	return binding.Validator.ValidateStruct(v)
}

// safeBindErrMessage returns a client-safe message for a bindJSONStrict
// error. Raw json.Decoder / validator errors can echo request-body values
// (email addresses, phone numbers, credential values) back to the caller
// verbatim — a PII leak in error responses. Handlers should call this before
// putting the error message into an ErrorResponse. The full untruncated
// error text is still available to the caller for structured logging.
func safeBindErrMessage(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	// Common decoder / validator error shapes we can safely surface.
	switch {
	case strings.Contains(msg, "unknown field"):
		// Preserve the field name (which is a schema field, not user data).
		return msg
	case strings.Contains(msg, "cannot unmarshal"):
		return "malformed JSON body: type mismatch"
	case strings.Contains(msg, "invalid character"):
		return "malformed JSON body: invalid syntax"
	case strings.Contains(msg, "unexpected EOF"), strings.Contains(msg, "unexpected end"):
		return "malformed JSON body: truncated"
	case strings.Contains(msg, "Field validation"), strings.Contains(msg, "validation for"):
		// go-playground/validator messages reference struct fields, not values.
		return msg
	default:
		return "malformed JSON body"
	}
}

// respondValidationErrors logs each field error at WARN level (without PII) and
// writes a 422 Unprocessable Entity response. Returns true when errors were present
// so the caller can do: if respondValidationErrors(...) { return }.
func respondValidationErrors(c *gin.Context, log HandlerLogger, errs []service.FieldError, rc *requestctx.RequestContext) bool {
	if len(errs) == 0 {
		return false
	}

	// Prefer gincommon's cached trace ID (set by TracingMiddleware) over a
	// direct span lookup; fall back for callers outside the full middleware
	// chain (e.g. unit tests that attach a span without TracingMiddleware).
	traceID := gincommon.TraceIDFromContext(c)
	if traceID == "" {
		if span := trace.SpanFromContext(c.Request.Context()); span.SpanContext().IsValid() {
			traceID = span.SpanContext().TraceID().String()
		}
	}

	method := c.Request.Method
	endpoint := c.FullPath()
	if endpoint == "" {
		endpoint = c.Request.URL.Path
	}

	for _, e := range errs {
		fields := map[string]any{
			"field":    e.Field,
			"code":     e.Code,
			"trace_id": traceID,
			"method":   method,
			"endpoint": endpoint,
		}
		if rc != nil {
			fields["user_id"] = rc.UserID.String()
			fields["tenant_id"] = rc.TenantID.String()
		}
		log.Warn("input_validation_failed", fields)
	}

	details := make([]ValidationError, len(errs))
	for i, e := range errs {
		details[i] = ValidationError{Field: e.Field, Code: e.Code, Message: e.Message}
	}
	c.JSON(http.StatusUnprocessableEntity, newErrorResponse(c, "validation_failed", "input validation failed", details))
	c.Abort()
	return true
}

// checkPresignRateLimit enforces the shared per-user presign rate limit via a
// Valkey fixed-window counter. Returns false (and writes a 429) when the caller
// has exceeded limit requests within window. When Valkey is unavailable it
// falls back to a per-replica counter (localRateWindows) rather than failing
// open: uploads keep working during an outage, but the limit still holds —
// per replica instead of cluster-wide.
func checkPresignRateLimit(c *gin.Context, cache port.Cache, key string, limit int, window time.Duration, log HandlerLogger, msg string) bool { //nolint:unparam
	count, resetAt, err := cache.RateLimitIncr(c.Request.Context(), key, window)
	if err != nil {
		log.Warn("presign_rate_limit_unavailable", map[string]any{"error": err.Error(), "key": key})
		count, resetAt = localRateWindows.incr(key, window, time.Now())
	}
	remaining := max(limit-int(count), 0)
	c.Header("X-RateLimit-Limit", strconv.Itoa(limit))
	c.Header("X-RateLimit-Remaining", strconv.Itoa(remaining))
	c.Header("X-RateLimit-Reset", strconv.FormatInt(resetAt.Unix(), 10))
	if count > int64(limit) {
		c.AbortWithStatusJSON(http.StatusTooManyRequests, newErrorResponse(c, "rate_limited", msg, nil))
		return false
	}
	return true
}

// checkRateLimit reserves one token from l and writes X-RateLimit-* headers on
// every response. Returns false (and writes a 429) when the caller is rate-limited.
// burstLimit is used to compute the refill deadline. X-RateLimit-Limit reports the
// steady-state rate (tokens per second from l.Limit()), not the burst, so clients
// understand the sustained throughput they can rely on per replica.
func checkRateLimit(c *gin.Context, l *rate.Limiter, burstLimit int, msg string) bool {
	// Advertise steady-state rate, not burst, so clients can reason about
	// sustainable throughput rather than one-shot capacity.
	ratePerSec := int(l.Limit())
	r := l.Reserve()
	if d := r.Delay(); d > 0 {
		r.Cancel()
		c.Header("X-RateLimit-Limit", strconv.Itoa(ratePerSec))
		c.Header("X-RateLimit-Remaining", "0")
		c.Header("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(d).Unix(), 10))
		c.AbortWithStatusJSON(http.StatusTooManyRequests, newErrorResponse(c, "rate_limited", msg, nil))
		return false
	}
	remaining := max(int(l.Tokens()), 0)
	// Compute when the bucket will be fully replenished from its current level.
	refill := time.Duration(float64(burstLimit-remaining) / float64(l.Limit()) * float64(time.Second))
	c.Header("X-RateLimit-Limit", strconv.Itoa(ratePerSec))
	c.Header("X-RateLimit-Remaining", strconv.Itoa(remaining))
	c.Header("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(refill).Unix(), 10))
	return true
}

// localRateWindows is the per-replica fixed-window fallback used while Valkey
// is unreachable.
var localRateWindows = &localWindowCounter{windows: make(map[string]localWindow)}

type localWindow struct {
	count   int64
	resetAt time.Time
}

type localWindowCounter struct {
	mu      sync.Mutex
	windows map[string]localWindow
}

// localWindowCounterMax bounds memory during a long outage: past it, expired
// windows are swept before a new key is added.
const localWindowCounterMax = 10000

func (l *localWindowCounter) incr(key string, window time.Duration, now time.Time) (int64, time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	w, ok := l.windows[key]
	if !ok || !now.Before(w.resetAt) {
		if !ok && len(l.windows) >= localWindowCounterMax {
			for k, old := range l.windows {
				if !now.Before(old.resetAt) {
					delete(l.windows, k)
				}
			}
		}
		w = localWindow{resetAt: now.Add(window)}
	}
	w.count++
	l.windows[key] = w
	return w.count, w.resetAt
}
