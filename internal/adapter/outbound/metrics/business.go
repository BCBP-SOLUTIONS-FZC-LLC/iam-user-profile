// Package metrics registers Prometheus counters for user-lifecycle business events.
// These complement the HTTP request metrics provided by platform-gincommon and make
// key events visible on SLO dashboards without needing to parse log lines.
package metrics

import (
	"os"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	// UsersProvisioned counts successful user profile creations (both full Provision
	// and lazy EnsureSelfProvisioned paths).
	UsersProvisioned *prometheus.CounterVec

	// UsersDeleted counts successful GDPR soft-deletions.
	UsersDeleted *prometheus.CounterVec

	// AvailabilityChanges counts successful availability status updates, labelled
	// by the new status so you can track OOO load independently.
	AvailabilityChanges *prometheus.CounterVec

	// SignaturesUploaded counts successful signature confirmation calls.
	SignaturesUploaded *prometheus.CounterVec

	// SignaturesDeleted counts successful signature deletion calls.
	SignaturesDeleted *prometheus.CounterVec
)

// Register registers all business metrics with the default Prometheus registry.
// Call once at startup before the /metrics endpoint is served.
// All counters carry a "version" label (BUILD_VERSION env var) so per-deploy
// rates can be isolated during rolling updates.
func Register() {
	version := os.Getenv("BUILD_VERSION")
	if version == "" {
		version = "dev"
	}

	UsersProvisioned = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "iam_users_provisioned_total",
		Help: "Total number of user profiles successfully provisioned.",
	}, []string{"version"})

	UsersDeleted = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "iam_users_deleted_total",
		Help: "Total number of user profiles soft-deleted (GDPR erasure).",
	}, []string{"version"})

	AvailabilityChanges = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "iam_availability_changes_total",
		Help: "Total number of availability status changes, by new status.",
	}, []string{"version", "status"})

	SignaturesUploaded = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "iam_signatures_uploaded_total",
		Help: "Total number of approver signatures successfully uploaded and confirmed.",
	}, []string{"version"})

	SignaturesDeleted = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "iam_signatures_deleted_total",
		Help: "Total number of approver signatures deleted.",
	}, []string{"version"})

	prometheus.MustRegister(
		UsersProvisioned,
		UsersDeleted,
		AvailabilityChanges,
		SignaturesUploaded,
		SignaturesDeleted,
	)

	// Pre-initialise with the current version label so the first scrape shows
	// the counter at 0 rather than missing entirely — avoids "no data" gaps
	// in dashboards immediately after a deploy.
	UsersProvisioned.WithLabelValues(version)
	UsersDeleted.WithLabelValues(version)
	SignaturesUploaded.WithLabelValues(version)
	SignaturesDeleted.WithLabelValues(version)
	for _, s := range []string{"available", "busy", "ooo"} {
		AvailabilityChanges.WithLabelValues(version, s)
	}
}
