package http

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/service"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/go-playground/validator/v10"
	"go.opentelemetry.io/otel/trace"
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

	c.JSON(http.StatusUnprocessableEntity, gin.H{"errors": errs})
	c.Abort()
	return true
}
