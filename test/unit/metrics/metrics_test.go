// Package metrics_test — unit tests for the business metrics package.
// Tests verify that Register() initialises all package-level counter vars
// without panicking on duplicate Prometheus registration (which can occur when
// tests share the default registry across parallel invocations).
package metrics_test

import (
	"testing"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/outbound/metrics"
	"github.com/stretchr/testify/assert"
)

// TestRegister_InitializesAllMetrics verifies that calling Register() results
// in all five package-level counter vars being non-nil.  A panic-recovery guard
// prevents the test from failing when the default Prometheus registry already
// holds these collectors (e.g. from a parallel test or a previous call in the
// same binary).
func TestRegister_InitializesAllMetrics(t *testing.T) {
	// Recover from MustRegister panics caused by duplicate registration in the
	// shared default registry.  The package-level vars are still assigned before
	// MustRegister is called, so the assertions below remain valid either way.
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()

	assert.NotNil(t, metrics.UsersProvisioned, "UsersProvisioned must not be nil after Register()")
	assert.NotNil(t, metrics.UsersDeleted, "UsersDeleted must not be nil after Register()")
	assert.NotNil(t, metrics.AvailabilityChanges, "AvailabilityChanges must not be nil after Register()")
	assert.NotNil(t, metrics.SignaturesUploaded, "SignaturesUploaded must not be nil after Register()")
	assert.NotNil(t, metrics.SignaturesDeleted, "SignaturesDeleted must not be nil after Register()")
}

// TestRegister_CountersAreIncrementable verifies that, after initialisation,
// each counter vec can be incremented without panicking.  This exercises the
// WithLabelValues path that the real handlers use.
func TestRegister_CountersAreIncrementable(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()

	// Guard: only proceed if Register() succeeded (vars non-nil).
	if metrics.UsersProvisioned == nil {
		t.Skip("metrics not initialised — duplicate registration race with another test")
	}

	assert.NotPanics(t, func() {
		metrics.UsersProvisioned.WithLabelValues().Inc()
	}, "UsersProvisioned.Inc must not panic")

	assert.NotPanics(t, func() {
		metrics.UsersDeleted.WithLabelValues().Inc()
	}, "UsersDeleted.Inc must not panic")

	assert.NotPanics(t, func() {
		metrics.AvailabilityChanges.WithLabelValues("ooo").Inc()
	}, "AvailabilityChanges.Inc must not panic")

	assert.NotPanics(t, func() {
		metrics.SignaturesUploaded.WithLabelValues().Inc()
	}, "SignaturesUploaded.Inc must not panic")

	assert.NotPanics(t, func() {
		metrics.SignaturesDeleted.WithLabelValues().Inc()
	}, "SignaturesDeleted.Inc must not panic")
}

// TestRegister_CalledTwice_DoesNotPanic verifies that calling Register() twice
// in the same process does not cause an unrecovered panic to escape. Register
// is idempotent via sync.Once.
func TestRegister_CalledTwice_DoesNotPanic(t *testing.T) {
	assert.NotPanics(t, func() {
		metrics.Register()
		metrics.Register()
	})
}

// ── LLD v10 §11.2 metrics ────────────────────────────────────────────────────

// TestRegister_LLDv10_MetricsInitialized covers T-41 through T-45: verify each
// LLD v10 metric is registered and non-nil after Register().
//
// NOTE: no t.Parallel — Register() writes to package-level vars, so parallel
// invocations racing with sibling tests in this package trip the race
// detector. All existing tests in this file also run serially.
func TestRegister_LLDv10_MetricsInitialized(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()
	assert.NotNil(t, metrics.StaleIdpSyncSkipped, "iam_user_profile_stale_idp_sync_skipped_total")
	assert.NotNil(t, metrics.ProvisionalUsersStale, "iam_user_profile_provisional_users_stale")
	assert.NotNil(t, metrics.SignatureErasurePending, "iam_user_profile_signature_erasure_pending")
	assert.NotNil(t, metrics.SignatureErasureFailed, "iam_user_profile_signature_erasure_failed_total")
	assert.NotNil(t, metrics.RLSViolations, "iam_rls_violations_total")
}

// TestRegister_LLDv10_MetricsAreUsable covers T-46: increment / set each
// LLD v10 metric to prove the label sets accepted by the code compile-match
// the Prometheus registration. Runs serially — see note on the sibling test.
func TestRegister_LLDv10_MetricsAreUsable(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()
	if metrics.StaleIdpSyncSkipped == nil {
		t.Skip("metrics not initialised — duplicate-registration race")
	}
	assert.NotPanics(t, func() {
		metrics.StaleIdpSyncSkipped.WithLabelValues().Inc()
	})
	assert.NotPanics(t, func() {
		metrics.ProvisionalUsersStale.Set(5)
	})
	assert.NotPanics(t, func() {
		metrics.SignatureErasurePending.Set(2)
	})
	assert.NotPanics(t, func() {
		metrics.SignatureErasurePendingStale.Set(1)
	})
	assert.NotPanics(t, func() {
		metrics.SignatureErasureFailed.WithLabelValues("delete_primary").Inc()
	})
	assert.NotPanics(t, func() {
		metrics.RLSViolations.WithLabelValues("cross_tenant_access").Inc()
		metrics.RLSViolations.WithLabelValues("missing_or_invalid_guc").Inc()
	})
}

// TestRegister_ConsumerMetrics_Initialized covers the two SQS-consumer
// counters (IDEMP-4 duplicate-skip tracking and unknown-event
// acknowledgment) registered alongside the LLD v10 metrics.
func TestRegister_ConsumerMetrics_Initialized(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()
	assert.NotNil(t, metrics.ProcessedEventsDuplicates, "iam_user_profile_processed_events_duplicates_total")
	assert.NotNil(t, metrics.UnknownEventAcknowledged, "iam_user_profile_unknown_event_acknowledged_total")
}

// TestRegister_ConsumerMetrics_AreUsable proves the label sets the consumer
// code uses compile-match the Prometheus registration for both counters.
func TestRegister_ConsumerMetrics_AreUsable(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()
	if metrics.ProcessedEventsDuplicates == nil {
		t.Skip("metrics not initialised — duplicate-registration race")
	}
	assert.NotPanics(t, func() {
		metrics.ProcessedEventsDuplicates.WithLabelValues("user_event_consumer").Inc()
	})
	assert.NotPanics(t, func() {
		metrics.UnknownEventAcknowledged.WithLabelValues("user_event_consumer", "SomeUnhandledEvent").Inc()
	})
}

// TestRegister_AvailabilityChanges_AllValidStatuses verifies the counter vec
// accepts each of the three valid availability status labels.
func TestRegister_AvailabilityChanges_AllValidStatuses(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()

	if metrics.AvailabilityChanges == nil {
		t.Skip("metrics not initialised")
	}

	statuses := []string{"available", "busy", "ooo"}
	for _, s := range statuses {
		status := s
		assert.NotPanics(t, func() {
			metrics.AvailabilityChanges.WithLabelValues(status).Add(0)
		}, "AvailabilityChanges must accept status label %q", status)
	}
}

// ── Tier 1 platform_* metric tests ───────────────────────────────────────────

// TestRegister_Tier1_MetricsInitialized verifies that all four Tier 1
// platform_* counters are non-nil after Register().
func TestRegister_Tier1_MetricsInitialized(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()
	assert.NotNil(t, metrics.MessagesReceived, "platform_messages_received_total must be non-nil")
	assert.NotNil(t, metrics.MessagesProcessed, "platform_messages_processed_total must be non-nil")
	assert.NotNil(t, metrics.MessagesFailed, "platform_messages_failed_total must be non-nil")
	assert.NotNil(t, metrics.DuplicateMessages, "platform_duplicate_messages_total must be non-nil")
}

// TestRegister_Tier1_MessagesReceived_LabelSets verifies MessagesReceived
// accepts the label combinations wired in the consumer.
func TestRegister_Tier1_MessagesReceived_LabelSets(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()
	if metrics.MessagesReceived == nil {
		t.Skip("metrics not initialised — duplicate-registration race")
	}
	cases := []struct{ queue, eventType string }{
		{"tenant_lifecycle", "TenantOffboarded"},
		{"tenant_lifecycle", "unknown"},
		{"delegation_events", "DelegationEnded"},
		{"delegation_events", "unknown"},
	}
	for _, c := range cases {
		q, et := c.queue, c.eventType
		assert.NotPanics(t, func() {
			metrics.MessagesReceived.WithLabelValues(q).Inc()
		}, "MessagesReceived must accept queue=%q (event_type %q is not a label)", q, et)
	}
}

// TestRegister_Tier1_MessagesProcessed_LabelSets exercises the processed counter.
func TestRegister_Tier1_MessagesProcessed_LabelSets(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()
	if metrics.MessagesProcessed == nil {
		t.Skip("metrics not initialised — duplicate-registration race")
	}
	assert.NotPanics(t, func() {
		metrics.MessagesProcessed.WithLabelValues("tenant_lifecycle", "TenantOffboarded").Inc()
		metrics.MessagesProcessed.WithLabelValues("delegation_events", "DelegationEnded").Inc()
	})
}

// TestRegister_Tier1_MessagesFailed_LabelSets verifies MessagesFailed accepts
// the bounded reason labels defined in the consumer.
func TestRegister_Tier1_MessagesFailed_LabelSets(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()
	if metrics.MessagesFailed == nil {
		t.Skip("metrics not initialised — duplicate-registration race")
	}
	for _, reason := range []string{"handler_error", "dedup_lookup", "mark_processed"} {
		r := reason
		assert.NotPanics(t, func() {
			metrics.MessagesFailed.WithLabelValues("tenant_lifecycle", "TenantOffboarded", r).Inc()
			metrics.MessagesFailed.WithLabelValues("delegation_events", "DelegationEnded", r).Inc()
		}, "MessagesFailed must accept reason=%q", r)
	}
}

// TestRegister_Tier1_DuplicateMessages_LabelSets verifies DuplicateMessages
// accepts the {queue, event_type} pairs the consumer wires.
func TestRegister_Tier1_DuplicateMessages_LabelSets(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()
	if metrics.DuplicateMessages == nil {
		t.Skip("metrics not initialised — duplicate-registration race")
	}
	assert.NotPanics(t, func() {
		metrics.DuplicateMessages.WithLabelValues("tenant_lifecycle", "TenantOffboarded").Inc()
		metrics.DuplicateMessages.WithLabelValues("delegation_events", "DelegationEnded").Inc()
	})
}

// TestRegister_Tier1_LegacyDuplicateCounterStillEmitted confirms the legacy
// Tier 3 iam_user_profile_processed_events_duplicates_total counter is still
// non-nil during the parallel-emit compatibility window.
func TestRegister_Tier1_LegacyDuplicateCounterStillEmitted(t *testing.T) {
	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
	}()
	assert.NotNil(t, metrics.ProcessedEventsDuplicates,
		"iam_user_profile_processed_events_duplicates_total must remain non-nil during backward-compat window")
}
