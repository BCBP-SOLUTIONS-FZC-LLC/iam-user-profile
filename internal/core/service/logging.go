package service

import (
	"context"
	"log/slog"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"go.opentelemetry.io/otel/trace"
)

// logCtx returns a slog.Logger pre-populated with correlation attributes
// pulled from ctx: trace_id (OTel span), tenant_id, user_id (RequestContext).
// LLD §11.3 requires every structured log line in the request path to carry
// these fields so downstream tools (Loki, Grafana, Kibana) can join by
// trace/tenant. Callers use it exactly like a regular slog.Logger, so no
// call site needs to remember to attach the correlation fields by hand.
//
// When ctx has no span or request context (e.g. background sweepers), the
// missing attributes are simply omitted — never emitted as empty strings so
// dashboards don't over-fill on background-worker log volume.
func logCtx(ctx context.Context) *slog.Logger {
	attrs := make([]any, 0, 6)
	span := trace.SpanFromContext(ctx)
	if span.SpanContext().IsValid() {
		attrs = append(attrs, "trace_id", span.SpanContext().TraceID().String())
	}
	if rc, ok := requestctx.FromContext(ctx); ok {
		attrs = append(attrs, "user_id", rc.UserID.String(), "tenant_id", rc.TenantID.String())
	}
	if len(attrs) == 0 {
		return slog.Default()
	}
	return slog.With(attrs...)
}
