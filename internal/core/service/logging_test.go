package service

import (
	"context"
	"log/slog"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// Covers the "no attrs" branch — a background context without an OTel span
// or RequestContext returns slog.Default() so background sweepers do not
// emit empty correlation fields.
func TestLogCtx_NoAttrs_ReturnsDefault(t *testing.T) {
	t.Parallel()
	got := logCtx(context.Background())
	assert.NotNil(t, got)
	assert.Same(t, slog.Default(), got, "with no span+RC, must fall back to slog.Default()")
}

// Covers the "with RC" branch — the returned logger inherits the
// user_id / tenant_id attrs so downstream log lines are correlated.
func TestLogCtx_WithRequestContext_ReturnsEnrichedLogger(t *testing.T) {
	t.Parallel()
	tenantID, userID := uuid.New(), uuid.New()
	ctx := requestctx.WithContext(context.Background(), &requestctx.RequestContext{
		UserID:   userID,
		TenantID: tenantID,
	})
	got := logCtx(ctx)
	assert.NotNil(t, got)
	assert.NotSame(t, slog.Default(), got, "with RC, should not be the bare default")
}

// Covers the OTel valid-span branch. Requires a real tracer provider so
// trace.SpanFromContext(ctx).SpanContext().IsValid() returns true.
func TestLogCtx_WithValidSpan_ReturnsEnrichedLogger(t *testing.T) {
	t.Parallel()
	exp := tracetest.NewInMemoryExporter()
	tp := trace.NewTracerProvider(trace.WithSyncer(exp))
	tr := tp.Tracer("logging_test")
	spanCtx, span := tr.Start(context.Background(), "unit")
	defer func() { span.End(); _ = tp.Shutdown(context.Background()) }()

	got := logCtx(spanCtx)
	assert.NotNil(t, got)
	assert.NotSame(t, slog.Default(), got, "with active span, must attach trace_id and diverge from default")
}
