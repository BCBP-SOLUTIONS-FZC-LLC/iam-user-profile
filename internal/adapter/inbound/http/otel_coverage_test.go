package http

// Coverage-closing tests for the OTel-span branches of errorLogFields and
// newErrorResponse. Creates a real (in-memory, tracer-provider-backed) span
// and asserts trace_id makes it into both the ErrorResponse and the log
// fields.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	otrace "go.opentelemetry.io/otel/trace"
)

// startTestSpan builds a self-contained in-memory tracer provider and starts
// a valid span so callers of trace.SpanFromContext(ctx) see IsValid()=true.
// Returned ctx carries the span; caller must end it (returned end fn).
func startTestSpan(t *testing.T) (context.Context, func()) {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	tp := trace.NewTracerProvider(trace.WithSyncer(exp))
	tracer := tp.Tracer("test")
	ctx, span := tracer.Start(context.Background(), "unit")
	return ctx, func() { span.End(); _ = tp.Shutdown(context.Background()) }
}

func TestNewErrorResponse_WithValidOTelSpan_PopulatesTraceID(t *testing.T) {
	t.Parallel()
	spanCtx, cleanup := startTestSpan(t)
	defer cleanup()

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(spanCtx, http.MethodGet, "/x", nil)

	er := newErrorResponse(c, "user_not_found", "gone", nil)
	span := otrace.SpanFromContext(c.Request.Context())
	require.True(t, span.SpanContext().IsValid(), "test setup: span must be valid")
	assert.Equal(t, span.SpanContext().TraceID().String(), er.TraceID,
		"newErrorResponse must copy trace_id from an active span")
}

func TestErrorLogFields_WithValidOTelSpan_PopulatesTraceID(t *testing.T) {
	t.Parallel()
	spanCtx, cleanup := startTestSpan(t)
	defer cleanup()

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequestWithContext(spanCtx, http.MethodGet, "/x", nil)

	fields := errorLogFields(c, errors.New("boom"), "internal_error", http.StatusInternalServerError)
	assert.NotEmpty(t, fields["trace_id"], "errorLogFields must include trace_id when span is active")
}
