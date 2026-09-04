package service

import (
	"context"
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// recordingLogger captures the last Warn call so tests can assert on the
// merged fields without depending on a real Zap sink.
type recordingLogger struct {
	msg    string
	fields map[string]interface{}
}

func (r *recordingLogger) Debug(string, map[string]interface{}) {}
func (r *recordingLogger) Info(string, map[string]interface{})  {}
func (r *recordingLogger) Warn(msg string, fields map[string]interface{}) {
	r.msg = msg
	r.fields = fields
}
func (r *recordingLogger) Error(string, map[string]interface{}) {}

// Covers the "no log injected" branch — logCtx falls back to slog.Default()
// so services built without WithLogger (most unit tests) behave exactly as
// before this package gained port.Logger support.
func TestLogCtx_NilLogger_FallsBackToSlogDefault(t *testing.T) {
	t.Parallel()
	// Warn must not panic when log is nil; there is no return value to
	// assert on for the slog.Default() path, so this only proves it's safe.
	assert.NotPanics(t, func() {
		logCtx(context.Background(), nil).Warn("msg", "k", "v")
	})
}

// Covers the "with injected logger" branch — every Warn call reaches the
// injected port.Logger, not slog.Default().
func TestLogCtx_WithLogger_DelegatesToInjectedLogger(t *testing.T) {
	t.Parallel()
	rec := &recordingLogger{}

	logCtx(context.Background(), rec).Warn("cache decode failed", "op", "get_user", "key", "abc")

	assert.Equal(t, "cache decode failed", rec.msg)
	assert.Equal(t, map[string]interface{}{"op": "get_user", "key": "abc"}, rec.fields)
}

// Covers the RequestContext branch — user_id/tenant_id are merged into the
// fields passed to the injected logger alongside the call-site kv pairs.
func TestLogCtx_WithRequestContext_MergesUserAndTenantID(t *testing.T) {
	t.Parallel()
	rec := &recordingLogger{}
	tenantID, userID := uuid.New(), uuid.New()
	ctx := requestctx.WithContext(context.Background(), &requestctx.RequestContext{
		UserID:   userID,
		TenantID: tenantID,
	})

	logCtx(ctx, rec).Warn("cache set failed", "error", "boom")

	require.NotNil(t, rec.fields)
	assert.Equal(t, userID.String(), rec.fields["user_id"])
	assert.Equal(t, tenantID.String(), rec.fields["tenant_id"])
	assert.Equal(t, "boom", rec.fields["error"])
}

// Covers the OTel valid-span branch — trace_id is merged into the fields
// passed to the injected logger. Requires a real tracer provider so
// trace.SpanFromContext(ctx).SpanContext().IsValid() returns true.
func TestLogCtx_WithValidSpan_MergesTraceID(t *testing.T) {
	t.Parallel()
	exp := tracetest.NewInMemoryExporter()
	tp := trace.NewTracerProvider(trace.WithSyncer(exp))
	tr := tp.Tracer("logging_test")
	spanCtx, span := tr.Start(context.Background(), "unit")
	defer func() { span.End(); _ = tp.Shutdown(context.Background()) }()

	rec := &recordingLogger{}
	logCtx(spanCtx, rec).Warn("op failed")

	require.NotNil(t, rec.fields)
	assert.NotEmpty(t, rec.fields["trace_id"])
}

// Covers addPairs' defensive drop of a trailing unpaired argument instead of
// panicking or silently corrupting adjacent fields.
func TestLogCtx_OddNumberOfKV_DropsTrailingArg(t *testing.T) {
	t.Parallel()
	rec := &recordingLogger{}

	logCtx(context.Background(), rec).Warn("msg", "k1", "v1", "dangling")

	assert.Equal(t, map[string]interface{}{"k1": "v1"}, rec.fields)
}
