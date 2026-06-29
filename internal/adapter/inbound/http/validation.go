package http

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/time/rate"
)

// HandlerLogger is the structured logging interface required by HTTP handlers.
// It matches the platform-gincommon port.Logger signature.
type HandlerLogger interface {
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
	if err := v.RegisterValidation("username", func(fl validator.FieldLevel) bool {
		s := fl.Field().String()
		return s == "" || usernameRe.MatchString(s)
	}); err != nil {
		panic("failed to register 'username' validator: " + err.Error())
	}

	// phone: basic international phone format
	if err := v.RegisterValidation("phone", func(fl validator.FieldLevel) bool {
		s := strings.ReplaceAll(fl.Field().String(), " ", "")
		return s == "" || phoneRe.MatchString(s)
	}); err != nil {
		panic("failed to register 'phone' validator: " + err.Error())
	}

	// event_type: snake_case / dot-separated identifiers
	if err := v.RegisterValidation("event_type", func(fl validator.FieldLevel) bool {
		s := fl.Field().String()
		return s != "" && eventTypeRe.MatchString(s)
	}); err != nil {
		panic("failed to register 'event_type' validator: " + err.Error())
	}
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

// respondValidationErrors logs each field error at WARN level (without PII) and
// writes a 422 Unprocessable Entity response. Returns true when errors were present
// so the caller can do: if respondValidationErrors(...) { return }.
func respondValidationErrors(c *gin.Context, log HandlerLogger, errs []service.FieldError, rc *requestctx.RequestContext) bool {
	if len(errs) == 0 {
		return false
	}

	span := trace.SpanFromContext(c.Request.Context())
	traceID := ""
	if span.SpanContext().IsValid() {
		traceID = span.SpanContext().TraceID().String()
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
	c.JSON(http.StatusUnprocessableEntity, ErrorResponse{
		Code:    "validation_failed",
		Message: "input validation failed",
		Details: details,
	})
	c.Abort()
	return true
}

// checkPresignRateLimit enforces the shared per-user presign rate limit via a
// Valkey fixed-window counter. Returns false (and writes a 429) when the caller
// has exceeded limit requests within window. Fails open when the cache is
// unavailable so a Valkey outage does not block signature uploads.
func checkPresignRateLimit(c *gin.Context, cache port.Cache, key string, limit int, window time.Duration, log HandlerLogger, msg string) bool {
	count, resetAt, err := cache.RateLimitIncr(c.Request.Context(), key, window)
	if err != nil {
		log.Warn("presign_rate_limit_unavailable", map[string]any{"error": err.Error(), "key": key})
		c.Header("X-RateLimit-Limit", strconv.Itoa(limit))
		c.Header("X-RateLimit-Remaining", strconv.Itoa(limit))
		c.Header("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(window).Unix(), 10))
		return true
	}
	remaining := max(limit-int(count), 0)
	c.Header("X-RateLimit-Limit", strconv.Itoa(limit))
	c.Header("X-RateLimit-Remaining", strconv.Itoa(remaining))
	c.Header("X-RateLimit-Reset", strconv.FormatInt(resetAt.Unix(), 10))
	if count > int64(limit) {
		c.AbortWithStatusJSON(http.StatusTooManyRequests, ErrorResponse{Code: "rate_limited", Message: msg})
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
		c.AbortWithStatusJSON(http.StatusTooManyRequests, ErrorResponse{Code: "rate_limited", Message: msg})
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
