package service

import (
	"context"
	"log/slog"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"go.opentelemetry.io/otel/trace"
)

// contextLogger enriches every Warn call with correlation attributes pulled
// from ctx (trace_id, user_id, tenant_id) before delegating to log. LLD
// §11.3 requires every structured log line in the request path to carry
// these fields so downstream tools (Loki, Grafana, Kibana) can join by
// trace/tenant. Callers use it exactly like before, so no call site needs
// to remember to attach the correlation fields by hand.
//
// log is the owning service's injected port.Logger (see WithLogger on each
// *Service type) and may be nil — services built without WithLogger (e.g.
// most unit tests, which don't assert on log output) fall back to
// slog.Default(), preserving this package's pre-injection behavior exactly.
// Production wiring (cmd/server/main.go, cmd/reconciler/main.go) always
// calls WithLogger, so real traffic logs through the same Zap-backed sink
// (platform-gincommon's logger.NewLogger) as the HTTP and consumer layers.
type contextLogger struct {
	log  port.Logger
	base []any
}

// logCtx returns a contextLogger bound to ctx's correlation attributes and
// log.
//
// When ctx has no span or request context (e.g. background sweepers), the
// missing attributes are simply omitted — never emitted as empty strings so
// dashboards don't over-fill on background-worker log volume.
func logCtx(ctx context.Context, log port.Logger) contextLogger {
	attrs := make([]any, 0, 4)
	if span := trace.SpanFromContext(ctx); span.SpanContext().IsValid() {
		attrs = append(attrs, "trace_id", span.SpanContext().TraceID().String())
	}
	if rc, ok := requestctx.FromContext(ctx); ok {
		attrs = append(attrs, "user_id", rc.UserID.String(), "tenant_id", rc.TenantID.String())
	}
	return contextLogger{log: log, base: attrs}
}

// Warn logs msg with kv (alternating string keys and values, slog-style)
// merged with the correlation attributes captured at logCtx time.
func (l contextLogger) Warn(msg string, kv ...any) {
	if l.log == nil {
		slog.Warn(msg, append(append([]any{}, l.base...), kv...)...)
		return
	}
	fields := make(map[string]interface{}, (len(l.base)+len(kv))/2)
	addPairs(fields, l.base)
	addPairs(fields, kv)
	l.log.Warn(msg, fields)
}

// addPairs copies alternating string-key/value pairs from kv into fields.
// A trailing unpaired argument, if any, is dropped rather than panicking.
func addPairs(fields map[string]interface{}, kv []any) {
	for i := 0; i+1 < len(kv); i += 2 {
		if key, ok := kv[i].(string); ok {
			fields[key] = kv[i+1]
		}
	}
}
