// Package metrics registers Prometheus counters for user-lifecycle business events.
// These complement the HTTP request metrics provided by platform-gincommon and make
// key events visible on SLO dashboards without needing to parse log lines.
package metrics

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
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

// gincommonLabels returns a copy of gincommon's {service, version} const
// labels so business collectors scrape on the same registry and labels as
// HTTP metrics. Returns nil when ObservabilityMiddlewares has not run yet,
// matching prometheus's "no const labels" zero value so unit tests that
// never bootstrap gincommon still register cleanly.
func gincommonLabels() prometheus.Labels {
	labels := gincommon.MetricsConstLabels()
	if len(labels) == 0 {
		return nil
	}
	return labels
}

var registerOnce sync.Once

// Register wires business metrics onto gincommon's Prometheus registerer
// (same registry and {service, version} const labels as HTTP metrics).
// Call once at startup AFTER ObservabilityMiddlewares has run and BEFORE
// the /metrics endpoint is served. Idempotent.
func Register() {
	registerOnce.Do(registerMetrics)
}

func registerMetrics() {
	labels := gincommonLabels()
	registerer := gincommon.MetricsRegisterer()

	UsersProvisioned = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_users_provisioned_total",
		Help:        "Total number of user profiles successfully provisioned.",
		ConstLabels: labels,
	}, []string{})

	UsersDeleted = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_users_deleted_total",
		Help:        "Total number of user profiles soft-deleted (GDPR erasure).",
		ConstLabels: labels,
	}, []string{})

	AvailabilityChanges = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_availability_changes_total",
		Help:        "Total number of availability status changes, by new status.",
		ConstLabels: labels,
	}, []string{"status"})

	SignaturesUploaded = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_signatures_uploaded_total",
		Help:        "Total number of approver signatures successfully uploaded and confirmed.",
		ConstLabels: labels,
	}, []string{})

	SignaturesDeleted = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_signatures_deleted_total",
		Help:        "Total number of approver signatures deleted.",
		ConstLabels: labels,
	}, []string{})

	StaleIdpSyncSkipped = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_stale_idp_sync_skipped_total",
		Help:        "IdP-sourced PATCH updates skipped because event_time <= last_idp_sync_at.",
		ConstLabels: labels,
	}, []string{})

	ProvisionalUsersStale = prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "iam_provisional_users_stale",
		Help:        "Number of provisional users older than the freshness threshold.",
		ConstLabels: labels,
	})

	SignatureErasurePending = prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "iam_signature_erasure_pending",
		Help:        "Number of users with signature_erasure_pending = true, waiting for reconciler.",
		ConstLabels: labels,
	})

	SignatureErasurePendingStale = prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "iam_signature_erasure_pending_stale",
		Help:        "Number of users whose signature_erasure_pending has been true longer than the LLD §11.1 SLA. Non-zero indicates a stuck reconciler.",
		ConstLabels: labels,
	})

	SignatureErasureFailed = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_signature_erasure_failed_total",
		Help:        "Erasure reconciler attempts that failed. error_reason: list_error, delete_primary, delete_replica, clear_flag.",
		ConstLabels: labels,
	}, []string{"error_reason"})

	RLSViolations = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_rls_violations_total",
		Help:        "Row-level-security violations scraped from rls_violation_log, by violation_type.",
		ConstLabels: labels,
	}, []string{"violation_type"})

	ProcessedEventsDuplicates = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_processed_events_duplicates_total",
		Help:        "Inbound SQS messages skipped because event_id was already in processed_events.",
		ConstLabels: labels,
	}, []string{"consumer"})

	UnknownEventAcknowledged = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_unknown_event_acknowledged_total",
		Help:        "Inbound events with no handler registered — acknowledged without processing.",
		ConstLabels: labels,
	}, []string{"consumer", "event_type"})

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

	// Pre-initialise so the first scrape shows 0 rather than "no data".
	UsersProvisioned.WithLabelValues()
	UsersDeleted.WithLabelValues()
	SignaturesUploaded.WithLabelValues()
	SignaturesDeleted.WithLabelValues()
	StaleIdpSyncSkipped.WithLabelValues()
	for _, r := range []string{"list_error", "delete_primary", "delete_replica", "clear_flag"} {
		SignatureErasureFailed.WithLabelValues(r)
	}
	RLSViolations.WithLabelValues("missing_or_invalid_guc")
	RLSViolations.WithLabelValues("cross_tenant_access")
	ProcessedEventsDuplicates.WithLabelValues("user_event_consumer")
	for _, s := range []string{"available", "busy", "ooo"} {
		AvailabilityChanges.WithLabelValues(s)
	}
}
