package port

// Logger is the structured logging interface the core service layer uses
// for degraded-path warnings (cache failures, missing tx-bound publishers,
// stale-lock fallbacks, etc.). It matches gincommon's own port.Logger shape
// (Warn(msg, fields)) — trimmed to the single method this layer currently
// calls — so the same Zap-backed logger built once in main.go via
// platform-gincommon's logger.NewLogger satisfies this interface directly,
// with no adapter needed.
type Logger interface {
	Warn(msg string, fields map[string]interface{})
}
