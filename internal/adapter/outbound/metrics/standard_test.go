package metrics

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/obsregistry"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgmetrics"
)

// TestStandard_LibrariesShareRegistryCollectors runs the production
// registration order (gincommon → Register → events.InitMetrics →
// pgmetrics.InitWithIdentity, see cmd/server/main.go) with the production
// identity, and asserts that:
//
//   - no platform-events or platform-pgcommon metric is disabled — in
//     particular platform-events adopts the registry-built
//     platform_duplicate_messages_total, and this service no longer shadows
//     the consumer-lifecycle metrics platform-events records itself;
//   - only platform_build_info carries a version label;
//   - the whole scrape passes the Platform Observability Registry validator.
//
// With METRICS_SCRAPE_OUT set it writes the full /metrics scrape for
// `metricslint check` and the metric inventory (.github/scripts/metricslint.sh).
func TestStandard_LibrariesShareRegistryCollectors(t *testing.T) {
	// The production identity (gincommon validates Tier 3 names against
	// iam_user_profile_), fixed before Register as in cmd/server.
	_ = gincommon.ObservabilityMiddlewares(gincommon.Config{
		ServiceName: "iam-user-profile", BuildVersion: "0.0.1", Domain: ObservabilityDomain, Environment: "test",
	})
	Register()
	require.NotNil(t, UsersProvisioned, "Register must build the collectors once gincommon's identity is set")

	identity := gincommon.MetricsConstLabels()
	evWarnings, err := events.InitMetrics(events.MetricsIdentityFromLabels(identity), gincommon.MetricsRegisterer())
	require.NoError(t, err)
	assert.Empty(t, evWarnings, "no platform-events metric may be disabled")

	pgWarnings, err := pgmetrics.InitWithIdentity(pgmetrics.IdentityFromLabels(identity), gincommon.MetricsRegisterer())
	require.NoError(t, err)
	assert.Empty(t, pgWarnings, "no platform-pgcommon metric may be disabled")

	exerciseEveryCollector()

	gathered, err := gincommon.MetricsGatherer().Gather()
	require.NoError(t, err)
	names := map[string]bool{}
	for _, mf := range gathered {
		names[mf.GetName()] = true
		for _, m := range mf.GetMetric() {
			for _, lp := range m.GetLabel() {
				if lp.GetName() == "version" && (strings.HasPrefix(mf.GetName(), "platform_") || strings.HasPrefix(mf.GetName(), "iam_")) {
					assert.Equal(t, "platform_build_info", mf.GetName(), "version label only on platform_build_info")
				}
			}
		}
	}
	for _, want := range []string{"platform_build_info", "platform_library_info", "iam_rls_violations_total", "iam_user_profile_users_provisioned_total"} {
		assert.True(t, names[want], "%s must be exported", want)
	}

	rep, err := obsregistry.Validate(gincommon.MetricsGatherer(), obsregistry.Options{})
	require.NoError(t, err)
	assert.Empty(t, rep.Errors(), "scrape must conform to the Platform Observability Registry")

	if out := os.Getenv("METRICS_SCRAPE_OUT"); out != "" {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil)
		req.Header.Set("Accept", "text/plain")
		gincommon.MetricsHandler().ServeHTTP(rec, req) // the production /metrics handler
		require.NoError(t, os.WriteFile(out, rec.Body.Bytes(), 0o600))
	}
}

// exerciseEveryCollector records one sample with representative production
// label values on every collector this package owns, so the scrape written
// for `metricslint check` exposes every label set (an unsampled vec has no
// series, and its label values would go unchecked).
func exerciseEveryCollector() {
	UsersProvisioned.WithLabelValues().Inc()
	UsersDeleted.WithLabelValues().Inc()
	AvailabilityChanges.WithLabelValues("ooo").Inc()
	SignaturesUploaded.WithLabelValues().Inc()
	SignaturesDeleted.WithLabelValues().Inc()
	StaleIdpSyncSkipped.WithLabelValues().Inc()
	ProvisionalUsersStale.Set(0)
	SignatureErasurePending.Set(0)
	SignatureErasurePendingStale.Set(0)
	SignatureErasureFailed.WithLabelValues("delete_replica").Inc()
	ProcessedEventsDuplicates.WithLabelValues("user_event_consumer").Inc()
	UnknownEventAcknowledged.WithLabelValues("user_event_consumer", "TenantSuspended").Inc()
	AddRLSViolations("cross_tenant_access", 1)
	DuplicateMessages.WithLabelValues("tenant-lifecycle-user-profile-q", "TenantOffboarded").Inc()
}
