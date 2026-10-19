package fixtures

import (
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
)

// TestObservabilityConfig is the one gincommon identity every test binary in
// this repo uses. gincommon accepts a single {domain, service, environment,
// version} per process, and validates Tier 3 metric names against the
// service's iam_user_profile_ prefix, so tests that build a router or register
// business metrics must all use this identity.
func TestObservabilityConfig() gincommon.Config {
	return gincommon.Config{
		ServiceName:  "iam-user-profile",
		BuildVersion: "0.0.1",
		Domain:       metrics.ObservabilityDomain,
		Environment:  "test",
	}
}

// InitMetrics fixes the test identity (as cmd/server does with
// ObservabilityMiddlewares) and registers the business metrics, so code
// guarded by "if metrics.X != nil" is reachable. Idempotent.
func InitMetrics() {
	_ = gincommon.ObservabilityMiddlewares(TestObservabilityConfig())
	metrics.Register()
}
