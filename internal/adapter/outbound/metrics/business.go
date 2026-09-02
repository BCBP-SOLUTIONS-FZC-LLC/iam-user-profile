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

	// StaleIdpSyncSkipped counts IdP-sourced PATCHes rejected by the recency guard
	// because event_time <= users.last_idp_sync_at. Non-zero rates indicate
	// webhook reordering or clock skew (LLD §11.2, §8.8.16).
	StaleIdpSyncSkipped *prometheus.CounterVec

	// ProvisionalUsersStale gauges the number of provisional user rows whose
	// last_idp_sync_at is older than the freshness threshold. Emitted by the
	// stale-provisional CronJob (LLD §11.2).
	ProvisionalUsersStale prometheus.Gauge

	// SignatureErasurePending gauges the current count of users with
	// signature_erasure_pending = true (LLD §11.2).
	SignatureErasurePending prometheus.Gauge

	// SignatureErasurePendingStale gauges users whose erasure has been pending
	// for longer than the LLD §11.1 SLA (default 15m). Non-zero on a stable
	// alert window is a stronger operator signal than the raw pending count —
	// it means the reconciler cannot make progress. Populated by the
	// long-running server pods so it survives CronJob pod turnover.
	SignatureErasurePendingStale prometheus.Gauge

	// SignatureErasureFailed counts erasure reconciler attempts that raised an
	// unexpected error while deleting the S3 object versions (LLD §11.2).
	// Labelled by error_reason so operators can distinguish AWS-side failures
	// (IAM misconfig, replica unavailable) from DB-side ones (RLS misconfig).
	SignatureErasureFailed *prometheus.CounterVec

	// RLSViolations counts audit rows written by rls_violation_log, exported by
	// a periodic scrape of the audit table (LLD §11.2). Labelled by
	// violation_type so alerts can page on cross_tenant_access separately from
	// warn-level missing_or_invalid_guc.
	RLSViolations *prometheus.CounterVec

	// ProcessedEventsDuplicates counts SQS redeliveries filtered by the
	// processed_events composite PK (IDEMP-4).
	ProcessedEventsDuplicates *prometheus.CounterVec

	// UnknownEventAcknowledged counts inbound events with no registered
	// handler — acked forward-compat so new event types do not wedge the queue.
	UnknownEventAcknowledged *prometheus.CounterVec
)

// Register registers all business metrics with the default Prometheus registry.
// Call once at startup before the /metrics endpoint is served.
// All counters carry a "version" label (BUILD_VERSION env var) so per-deploy
// rates can be isolated during rolling updates.
//
// reg is optional (variadic so every existing zero-arg call site keeps
// compiling unchanged) and defaults to prometheus.DefaultRegisterer — the
// registry these collectors were always implicitly registered against.
// cmd/server/main.go passes gincommon.MetricsRegisterer() so these
// collectors are explicitly confirmed to land in the same registry as
// platform-gincommon's own HTTP metrics, rather than assuming
// prometheus.DefaultRegisterer and hoping gincommon agrees (gincommon
// v1.3.0 added MetricsRegisterer specifically so callers don't have to
// guess). cmd/reconciler/main.go and tests have no gin engine — nothing
// ever calls ObservabilityMiddlewares there, so gincommon.MetricsRegisterer
// would just resolve to prometheus.DefaultRegisterer anyway; they pass
// nothing and get today's behavior unchanged.
func Register(reg ...prometheus.Registerer) {
	registerer := prometheus.DefaultRegisterer
	if len(reg) > 0 && reg[0] != nil {
		registerer = reg[0]
	}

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

	StaleIdpSyncSkipped = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "iam_stale_idp_sync_skipped_total",
		Help: "IdP-sourced PATCH updates skipped because event_time <= last_idp_sync_at.",
	}, []string{"version"})

	ProvisionalUsersStale = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "iam_provisional_users_stale",
		Help: "Number of provisional users older than the freshness threshold.",
	})

	SignatureErasurePending = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "iam_signature_erasure_pending",
		Help: "Number of users with signature_erasure_pending = true, waiting for reconciler.",
	})

	SignatureErasurePendingStale = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "iam_signature_erasure_pending_stale",
		Help: "Number of users whose signature_erasure_pending has been true longer than the LLD §11.1 SLA. Non-zero indicates a stuck reconciler.",
	})

	SignatureErasureFailed = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "iam_signature_erasure_failed_total",
		Help: "Erasure reconciler attempts that failed. error_reason: list_error, delete_primary, delete_replica, clear_flag.",
	}, []string{"version", "error_reason"})

	RLSViolations = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "iam_rls_violations_total",
		Help: "Row-level-security violations scraped from rls_violation_log, by violation_type.",
	}, []string{"violation_type"})

	ProcessedEventsDuplicates = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "iam_processed_events_duplicates_total",
		Help: "Inbound SQS messages skipped because event_id was already in processed_events.",
	}, []string{"consumer"})

	UnknownEventAcknowledged = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "iam_unknown_event_acknowledged_total",
		Help: "Inbound events with no handler registered — acknowledged without processing.",
	}, []string{"event_type"})

	registerer.MustRegister(
		UsersProvisioned,
		UsersDeleted,
		AvailabilityChanges,
		SignaturesUploaded,
		SignaturesDeleted,
		StaleIdpSyncSkipped,
		ProvisionalUsersStale,
		SignatureErasurePending,
		SignatureErasurePendingStale,
		SignatureErasureFailed,
		RLSViolations,
		ProcessedEventsDuplicates,
		UnknownEventAcknowledged,
	)

	// Pre-initialise with the current version label so the first scrape shows
	// the counter at 0 rather than missing entirely — avoids "no data" gaps
	// in dashboards immediately after a deploy.
	UsersProvisioned.WithLabelValues(version)
	UsersDeleted.WithLabelValues(version)
	SignaturesUploaded.WithLabelValues(version)
	SignaturesDeleted.WithLabelValues(version)
	StaleIdpSyncSkipped.WithLabelValues(version)
	// Pre-initialise every error_reason so dashboards show 0 rather than "no data".
	for _, r := range []string{"list_error", "delete_primary", "delete_replica", "clear_flag"} {
		SignatureErasureFailed.WithLabelValues(version, r)
	}
	// Pre-initialise both RLS labels so dashboards show zero rather than
	// "no data" until the first violation is ever recorded.
	RLSViolations.WithLabelValues("missing_or_invalid_guc")
	RLSViolations.WithLabelValues("cross_tenant_access")
	ProcessedEventsDuplicates.WithLabelValues("user_event_consumer")
	for _, s := range []string{"available", "busy", "ooo"} {
		AvailabilityChanges.WithLabelValues(version, s)
	}
}
