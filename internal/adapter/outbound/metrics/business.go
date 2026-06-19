// Package metrics registers Prometheus counters for user-lifecycle business events.
// These complement the HTTP request metrics provided by platform-gincommon and make
// key events visible on SLO dashboards without needing to parse log lines.
package metrics

import "github.com/prometheus/client_golang/prometheus"

var (
	// UsersProvisioned counts successful user profile creations (both full Provision
	// and lazy EnsureSelfProvisioned paths).
	UsersProvisioned = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "iam_users_provisioned_total",
		Help: "Total number of user profiles successfully provisioned.",
	})

	// UsersDeleted counts successful GDPR soft-deletions.
	UsersDeleted = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "iam_users_deleted_total",
		Help: "Total number of user profiles soft-deleted (GDPR erasure).",
	})

	// AvailabilityChanges counts successful availability status updates, labelled
	// by the new status so you can track OOO load independently.
	AvailabilityChanges = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "iam_availability_changes_total",
		Help: "Total number of availability status changes, by new status.",
	}, []string{"status"})

	// SignaturesUploaded counts successful signature confirmation calls.
	SignaturesUploaded = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "iam_signatures_uploaded_total",
		Help: "Total number of approver signatures successfully uploaded and confirmed.",
	})

	// SignaturesDeleted counts successful signature deletion calls.
	SignaturesDeleted = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "iam_signatures_deleted_total",
		Help: "Total number of approver signatures deleted.",
	})
)

// Register registers all business metrics with the default Prometheus registry.
// Call once at startup before the /metrics endpoint is served.
func Register() {
	prometheus.MustRegister(
		UsersProvisioned,
		UsersDeleted,
		AvailabilityChanges,
		SignaturesUploaded,
		SignaturesDeleted,
	)
}
