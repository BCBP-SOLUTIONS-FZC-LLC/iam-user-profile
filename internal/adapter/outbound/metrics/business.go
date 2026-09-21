// Package metrics registers Prometheus metrics for the iam-user-profile service,
// classified by the Enterprise Platform Observability Standard (adopted 2026-09-12):
//
//   - Tier 1 (platform_*): cross-domain, identical semantics across IAM,
//     Billing, Workflow, Tender Management, Notifications, Documents.
//     Required labels: domain, service, environment (+ version from platform-gincommon).
//     Example: platform_messages_processed_total{domain="iam", queue="tenant_lifecycle", event_type="TenantOffboarded"}.
//
//   - Tier 2 (iam_*): domain-shared, identical semantics across IAM services.
//     Required labels: service, environment (+ version from platform-gincommon).
//     Example: iam_rls_violations_total.
//
//   - Tier 3 (iam_user_profile_*): service-specific, owned by this team.
//     Pattern: <domain>_<service>_<metric>.
//     Example: iam_user_profile_users_provisioned_total.
//
// All metrics share the {service, version, environment} const labels injected
// centrally via gincommonLabels(); Tier 1 metrics additionally carry domain="iam"
// injected via platformLabels(). Instrumentation code cannot omit or misspell
// those labels. HTTP request metrics (http_request_duration_seconds,
// http_requests_total) are emitted separately by platform-gincommon.
//
// Backward compatibility: during the platform_duplicate_messages_total sunset
// window, the legacy Tier 3 counter iam_user_profile_processed_events_duplicates_total
// continues to be emitted in parallel (ProcessedEventsDuplicates var) so existing
// dashboards, alerts, and recording rules keep working. Remove it once the approved
// sunset period ends and every consumer has been migrated to the Tier 1 name.
package metrics

import (
	"maps"
	"os"
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/core/domain"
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
	// Tier 2 metric — shared across IAM services; metric name has no service segment.
	RLSViolations *prometheus.CounterVec

	// ProcessedEventsDuplicates counts SQS redeliveries filtered by the
	// processed_events composite PK (IDEMP-4).
	//
	// DEPRECATED: superseded by DuplicateMessages (platform_duplicate_messages_total).
	// Kept during the standard's parallel-emit compatibility window; remove after
	// dashboards, alerts, and recording rules have migrated.
	ProcessedEventsDuplicates *prometheus.CounterVec

	// UnknownEventAcknowledged counts inbound events with no registered
	// handler — acked forward-compat so new event types do not wedge the queue.
	UnknownEventAcknowledged *prometheus.CounterVec

	// ── Tier 1 (platform_*) ────────────────────────────────────────────────────
	// Cross-domain metrics with identical semantics platform-wide. Required
	// labels: domain, service, environment (const, injected by platformLabels()).
	// Additional labels come from the approved Platform Observability Registry.

	// MessagesReceived counts inbound messages pulled off any subscribed queue,
	// before any dedup or handler dispatch. `queue` is a stable short identifier
	// (e.g. "tenant_lifecycle"); `event_type` is the envelope Type string.
	MessagesReceived *prometheus.CounterVec

	// MessagesProcessed counts inbound messages that a handler processed to
	// completion (including forward-compat unknown-type acks).
	MessagesProcessed *prometheus.CounterVec

	// MessagesFailed counts inbound messages whose handler returned an error
	// (the message is left on the queue for redelivery). `reason` is always
	// "handler_error" — the handleWithMetrics wrapper in consumer/dedup.go
	// emits this label unconditionally for any non-nil fn() return. The label
	// is retained for forward-compatibility with future reason differentiation
	// (e.g. if skipDuplicate or markProcessedInTx errors are distinguished at
	// the call site rather than absorbed into the generic handler error path).
	MessagesFailed *prometheus.CounterVec

	// DuplicateMessages counts inbound messages skipped because the envelope ID
	// was already recorded in processed_events (IDEMP-4). Registry-proposed
	// canonical name for the shared duplicate-message counter across platform
	// consumers.
	DuplicateMessages *prometheus.CounterVec
)

// domainIAM is the const `domain` label value stamped on every Tier 1
// (platform_*) metric emitted by this service. All services in the IAM
// subsystem MUST use "iam" so cross-service aggregation queries such as
// sum by (domain) (rate(platform_messages_processed_total[5m])) remain valid.
const domainIAM = "iam"

// gincommonLabels returns the platform const labels ({service, version} from
// gincommon) extended with the required Tier 2/3 label `environment` (APP_ENV,
// defaulting to "dev"). All business metrics use this set so label injection is
// central and cannot be omitted by instrumentation code.
// Returns nil (no const labels) when ObservabilityMiddlewares has not run yet —
// unit tests that skip gincommon bootstrapping still register cleanly.
func gincommonLabels() prometheus.Labels {
	base := gincommon.MetricsConstLabels()
	env := os.Getenv("APP_ENV")
	if env == "" {
		env = "dev"
	}
	if len(base) == 0 {
		return prometheus.Labels{"environment": env}
	}
	labels := make(prometheus.Labels, len(base)+1)
	maps.Copy(labels, base)
	labels["environment"] = env
	return labels
}

// platformLabels returns gincommonLabels() extended with the required Tier 1
// `domain` label (fixed to "iam" for this service). Tier 1 platform_* metrics
// MUST use this instead of gincommonLabels() so the {domain, service,
// environment} triple is stamped centrally and cannot be omitted or misspelt
// by instrumentation code.
func platformLabels() prometheus.Labels {
	base := gincommonLabels()
	if base == nil {
		return prometheus.Labels{"domain": domainIAM}
	}
	base["domain"] = domainIAM
	return base
}

var registerOnce sync.Once

// Register wires business metrics onto gincommon's Prometheus registerer
// (same registry and {service, version, environment} const labels as HTTP metrics).
// Call once at startup AFTER ObservabilityMiddlewares has run and BEFORE
// the /metrics endpoint is served. Idempotent.
func Register() {
	registerOnce.Do(registerMetrics)
}

func registerMetrics() {
	labels := gincommonLabels()
	registerer := gincommon.MetricsRegisterer()

	// ── Tier 3: iam_user_profile_* ──────────────────────────────────────────────

	UsersProvisioned = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_user_profile_users_provisioned_total",
		Help:        "Total number of user profiles successfully provisioned.",
		ConstLabels: labels,
	}, []string{})

	UsersDeleted = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_user_profile_users_deleted_total",
		Help:        "Total number of user profiles soft-deleted (GDPR erasure).",
		ConstLabels: labels,
	}, []string{})

	AvailabilityChanges = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_user_profile_availability_changes_total",
		Help:        "Total number of availability status changes, by new status.",
		ConstLabels: labels,
	}, []string{"status"})

	SignaturesUploaded = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_user_profile_signatures_uploaded_total",
		Help:        "Total number of approver signatures successfully uploaded and confirmed.",
		ConstLabels: labels,
	}, []string{})

	SignaturesDeleted = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_user_profile_signatures_deleted_total",
		Help:        "Total number of approver signatures deleted.",
		ConstLabels: labels,
	}, []string{})

	StaleIdpSyncSkipped = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_user_profile_stale_idp_sync_skipped_total",
		Help:        "IdP-sourced PATCH updates skipped because event_time <= last_idp_sync_at.",
		ConstLabels: labels,
	}, []string{})

	ProvisionalUsersStale = prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "iam_user_profile_provisional_users_stale",
		Help:        "Number of provisional users older than the freshness threshold.",
		ConstLabels: labels,
	})

	SignatureErasurePending = prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "iam_user_profile_signature_erasure_pending",
		Help:        "Number of users with signature_erasure_pending = true, waiting for reconciler.",
		ConstLabels: labels,
	})

	SignatureErasurePendingStale = prometheus.NewGauge(prometheus.GaugeOpts{
		Name:        "iam_user_profile_signature_erasure_pending_stale",
		Help:        "Number of users whose signature_erasure_pending has been true longer than the LLD §11.1 SLA. Non-zero indicates a stuck reconciler.",
		ConstLabels: labels,
	})

	SignatureErasureFailed = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_user_profile_signature_erasure_failed_total",
		Help:        "Erasure reconciler attempts that failed. error_reason: list_error, delete_primary, delete_replica, clear_flag.",
		ConstLabels: labels,
	}, []string{"error_reason"})

	ProcessedEventsDuplicates = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_user_profile_processed_events_duplicates_total",
		Help:        "Inbound SQS messages skipped because event_id was already in processed_events.",
		ConstLabels: labels,
	}, []string{"consumer"})

	UnknownEventAcknowledged = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_user_profile_unknown_event_acknowledged_total",
		Help:        "Inbound events with no handler registered — acknowledged without processing.",
		ConstLabels: labels,
	}, []string{"consumer", "event_type"})

	// ── Tier 2: iam_* ───────────────────────────────────────────────────────────
	// Shared across IAM services; service differentiation is via the `service`
	// const label (from gincommon), not the metric name.

	RLSViolations = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "iam_rls_violations_total",
		Help:        "Row-level-security violations scraped from rls_violation_log, by violation_type.",
		ConstLabels: labels,
	}, []string{"violation_type"})

	// ── Tier 1: platform_* ──────────────────────────────────────────────────────
	// Cross-domain metrics with identical semantics platform-wide. `domain` is
	// stamped centrally via platformLabels() so aggregation across the fleet
	// (IAM, Billing, Workflow, etc.) stays valid.

	platform := platformLabels()

	MessagesReceived = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "platform_messages_received_total",
		Help:        "Total inbound messages pulled from a queue before dedup/dispatch, by queue and event type.",
		ConstLabels: platform,
	}, []string{"queue", "event_type"})

	MessagesProcessed = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "platform_messages_processed_total",
		Help:        "Total inbound messages processed to completion (includes forward-compat unknown-type acks), by queue and event type.",
		ConstLabels: platform,
	}, []string{"queue", "event_type"})

	MessagesFailed = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "platform_messages_failed_total",
		Help:        "Total inbound messages whose handler returned an error and were left on the queue for redelivery, by queue, event type, and reason. Current reason value: handler_error (emitted by the handleWithMetrics wrapper for any fn() non-nil return).",
		ConstLabels: platform,
	}, []string{"queue", "event_type", "reason"})

	DuplicateMessages = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "platform_duplicate_messages_total",
		Help:        "Total inbound messages skipped because the envelope id was already recorded in processed_events (IDEMP-4), by queue and event type.",
		ConstLabels: platform,
	}, []string{"queue", "event_type"})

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
		ProcessedEventsDuplicates,
		UnknownEventAcknowledged,
		RLSViolations,
		MessagesReceived,
		MessagesProcessed,
		MessagesFailed,
		DuplicateMessages,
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
	// Use domain constants (not raw strings) so a future rename of the wire
	// value stays in sync automatically. Both consumers must be pre-inited so
	// the legacy compat counter shows zero-baseline from the first scrape —
	// including for the delegation consumer, which was omitted originally.
	for _, c := range []domain.ProcessedEventsConsumer{
		domain.ConsumerTenantLifecycle,
		domain.ConsumerDelegationEvents,
	} {
		ProcessedEventsDuplicates.WithLabelValues(string(c))
	}
	for _, s := range []string{"available", "busy", "ooo"} {
		AvailabilityChanges.WithLabelValues(s)
	}
	// Tier 1 pre-init: both subscribed queues and their bounded event_type sets.
	// Unknown-type envelopes fold into event_type="unknown" so cardinality stays
	// bounded regardless of what iam-realm-provisioner or iam-delegation add later.
	queuePreinits := []struct {
		queue   string
		knownET string
	}{
		{"tenant_lifecycle", "TenantOffboarded"},
		{"delegation_events", "DelegationEnded"},
	}
	for _, q := range queuePreinits {
		for _, et := range []string{q.knownET, "unknown"} {
			MessagesReceived.WithLabelValues(q.queue, et)
			MessagesProcessed.WithLabelValues(q.queue, et)
			DuplicateMessages.WithLabelValues(q.queue, et)
			// "handler_error" is the only reason emitted by handleWithMetrics today.
			// Pre-init both knownET and "unknown" event_type so the series exists
			// at zero from the first scrape, including the path where ackUnknown's
			// markProcessedInTx fails (which surfaces as et="unknown").
			MessagesFailed.WithLabelValues(q.queue, et, "handler_error")
		}
	}
}
