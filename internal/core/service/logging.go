package service

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/pkg/requestctx"
	"go.opentelemetry.io/otel/trace"
)

// contextLogger enriches every Info/Warn call with correlation attributes
// pulled from ctx (trace_id, user_id, tenant_id) before delegating to log.
// LLD §11.3 requires every structured log line in the request path to carry
// these fields so downstream tools (Loki, Grafana, Kibana) can join by
// trace/tenant. Callers use it exactly like before, so no call site needs
// to remember to attach the correlation fields by hand.
//
// log is the owning service's injected port.Logger (see WithLogger on each
// *Service type) and may be nil — a nil log is a no-op (never slog.Default()),
// matching iam-org-membership's SlogStyleLogger. Production wiring
// (cmd/server/main.go, cmd/reconciler/main.go) always calls WithLogger with
// platform-gincommon's Zap logger.NewLogger, so real traffic logs through
// the same sink as the HTTP and consumer layers.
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

// Info logs msg at Info level with kv merged with correlation attributes.
// Use for normal successful operations (provisioning, deletions, scrubs).
func (l contextLogger) Info(msg string, kv ...any) {
	if l.log == nil {
		return
	}
	fields := make(map[string]interface{}, (len(l.base)+len(kv))/2)
	addPairs(fields, l.base)
	addPairs(fields, kv)
	l.log.Info(msg, fields)
}

// Warn logs msg at Warn level with kv merged with correlation attributes.
// Use for degraded-path events: cache failures, partial-scrub results, etc.
func (l contextLogger) Warn(msg string, kv ...any) {
	if l.log == nil {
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
