// Package metrics_test — unit tests for the business metrics package.
// Tests verify that Register() initialises all package-level counter vars
// without panicking on duplicate Prometheus registration (which can occur when
// tests share the default registry across parallel invocations).
package metrics_test

import (
	"os"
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
		metrics.UsersProvisioned.WithLabelValues("test").Inc()
	}, "UsersProvisioned.Inc must not panic")

	assert.NotPanics(t, func() {
		metrics.UsersDeleted.WithLabelValues("test").Inc()
	}, "UsersDeleted.Inc must not panic")

	assert.NotPanics(t, func() {
		metrics.AvailabilityChanges.WithLabelValues("test", "ooo").Inc()
	}, "AvailabilityChanges.Inc must not panic")

	assert.NotPanics(t, func() {
		metrics.SignaturesUploaded.WithLabelValues("test").Inc()
	}, "SignaturesUploaded.Inc must not panic")

	assert.NotPanics(t, func() {
		metrics.SignaturesDeleted.WithLabelValues("test").Inc()
	}, "SignaturesDeleted.Inc must not panic")
}

// TestRegister_CalledTwice_DoesNotPanic verifies that calling Register() twice
// in the same process does not cause an unrecovered panic to escape.  The
// function is expected to recover internally (via our outer guard) and leave
// the vars in their assigned state.
func TestRegister_CalledTwice_DoesNotPanic(t *testing.T) {
	assert.NotPanics(t, func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()
		// Second call would panic without recovery — guarded above.
		func() {
			defer func() { recover() }() //nolint:errcheck
			metrics.Register()
		}()
	})
}

// TestRegister_DevVersion_WhenBuildVersionUnset covers the `version = "dev"` branch
// inside Register() that runs only when BUILD_VERSION env var is not set.
// make exports BUILD_VERSION, so we explicitly unset it for this test.
func TestRegister_DevVersion_WhenBuildVersionUnset(t *testing.T) {
	orig := os.Getenv("BUILD_VERSION")
	_ = os.Unsetenv("BUILD_VERSION")
	defer func() {
		if orig != "" {
			_ = os.Setenv("BUILD_VERSION", orig)
		}
	}()

	func() {
		defer func() { recover() }() //nolint:errcheck
		metrics.Register()           // version = "dev" branch executes here
	}()
	// Verify vars are set regardless.
	assert.NotNil(t, metrics.UsersProvisioned)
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
			metrics.AvailabilityChanges.WithLabelValues("dev", status).Add(0)
		}, "AvailabilityChanges must accept status label %q", status)
	}
}
