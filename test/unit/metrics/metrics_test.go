// Package metrics_test — unit tests for the business metrics package.
//
// One gincommon identity per test binary (fixtures.InitMetrics, set in
// TestMain): gincommon rejects a second, different identity, and validates
// Tier 3 names against the service's iam_user_profile_ prefix.
package metrics_test

import (
	"os"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/test/fixtures"
)

func TestMain(m *testing.M) {
	fixtures.InitMetrics()
	os.Exit(m.Run())
}

// TestRegister_InitializesAllMetrics verifies every package-level collector
// is built once the gincommon identity is set.
func TestRegister_InitializesAllMetrics(t *testing.T) {
	assert.NotNil(t, metrics.UsersProvisioned)
	assert.NotNil(t, metrics.UsersDeleted)
	assert.NotNil(t, metrics.AvailabilityChanges)
	assert.NotNil(t, metrics.SignaturesUploaded)
	assert.NotNil(t, metrics.SignaturesDeleted)
	assert.NotNil(t, metrics.StaleIdpSyncSkipped)
	assert.NotNil(t, metrics.ProvisionalUsersStale)
	assert.NotNil(t, metrics.SignatureErasurePending)
	assert.NotNil(t, metrics.SignatureErasurePendingStale)
	assert.NotNil(t, metrics.SignatureErasureFailed)
	assert.NotNil(t, metrics.ProcessedEventsDuplicates)
	assert.NotNil(t, metrics.UnknownEventAcknowledged)
	assert.NotNil(t, metrics.RLSViolations)
	assert.NotNil(t, metrics.DuplicateMessages)
}

// TestRegister_CalledTwice_DoesNotPanic verifies Register is idempotent.
func TestRegister_CalledTwice_DoesNotPanic(t *testing.T) {
	assert.NotPanics(t, func() {
		metrics.Register()
		metrics.Register()
	})
}

// TestRegister_LabelSets proves the label sets the call sites use match the
// registrations.
func TestRegister_LabelSets(t *testing.T) {
	assert.NotPanics(t, func() {
		metrics.UsersProvisioned.WithLabelValues().Inc()
		metrics.UsersDeleted.WithLabelValues().Inc()
		metrics.SignaturesUploaded.WithLabelValues().Inc()
		metrics.SignaturesDeleted.WithLabelValues().Inc()
		metrics.StaleIdpSyncSkipped.WithLabelValues().Inc()
		for _, s := range []string{"available", "busy", "ooo"} {
			metrics.AvailabilityChanges.WithLabelValues(s).Inc()
		}
		metrics.ProvisionalUsersStale.Set(5)
		metrics.SignatureErasurePending.Set(2)
		metrics.SignatureErasurePendingStale.Set(1)
		metrics.SignatureErasureFailed.WithLabelValues("delete_primary").Inc()
		metrics.ProcessedEventsDuplicates.WithLabelValues("user_event_consumer").Inc()
		metrics.UnknownEventAcknowledged.WithLabelValues("user_event_consumer", "SomeUnhandledEvent").Inc()
		metrics.DuplicateMessages.WithLabelValues("tenant-lifecycle-user-profile-q", "TenantOffboarded").Inc()
	})
}

// TestAddRLSViolations_MapsUnknownTypeToOther covers the registry's fixed
// violation_type vocabulary.
func TestAddRLSViolations_MapsUnknownTypeToOther(t *testing.T) {
	before := testutil.ToFloat64(metrics.RLSViolations.WithLabelValues("other"))
	metrics.AddRLSViolations("something_new", 3)
	assert.InDelta(t, before+3, testutil.ToFloat64(metrics.RLSViolations.WithLabelValues("other")), 0.001)

	beforeCross := testutil.ToFloat64(metrics.RLSViolations.WithLabelValues("cross_tenant_access"))
	metrics.AddRLSViolations("cross_tenant_access", 1)
	assert.InDelta(t, beforeCross+1, testutil.ToFloat64(metrics.RLSViolations.WithLabelValues("cross_tenant_access")), 0.001)
}
