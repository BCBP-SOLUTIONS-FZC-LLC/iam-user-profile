// Package metrics registers Prometheus metrics for the iam-user-profile service,
// classified by the Enterprise Platform Observability Standard (adopted 2026-09-12):
//
//   - Tier 1 (platform_*): cross-domain, identical semantics across IAM,
//     Billing, Workflow, Tender Management, Notifications, Documents.
//     Example: platform_messages_processed_total{domain="iam", queue="tenant_lifecycle", event_type="TenantOffboarded"}.
//
//   - Tier 2 (iam_*): domain-shared, identical semantics across IAM services.
//     Example: iam_rls_violations_total.
//
//   - Tier 3 (iam_user_profile_*): service-specific, owned by this team.
//     Pattern: <domain>_<service>_<metric>.
//     Example: iam_user_profile_users_provisioned_total.
//
// Every tier carries the standard {domain, service, environment} const labels,
// taken centrally from gincommon.MetricsConstLabels() (the identity
// ObservabilityMiddlewares resolved), so instrumentation code cannot omit or
// misspell them. The per-build version is only on platform_build_info. HTTP
// request metrics (platform_http_request_duration_seconds,
// platform_http_requests_total) are emitted separately by platform-gincommon.
//
// Backward compatibility: during the platform_duplicate_messages_total sunset
// window, the legacy Tier 3 counter iam_user_profile_processed_events_duplicates_total
// continues to be emitted in parallel (ProcessedEventsDuplicates var) so existing
// dashboards, alerts, and recording rules keep working. Remove it once the approved
// sunset period ends and every consumer has been migrated to the Tier 1 name.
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
	// labels: domain, service, environment (const, injected by constLabels()).
	// Additional labels come from the approved Platform Observability Registry.

	// MessagesReceived counts inbound messages pulled off any subscribed queue,
	// before any dedup or handler dispatch. `queue` is a stable short identifier
	// (e.g. "tenant_lifecycle"). The registry approves only `queue` for this
	// metric (a message is counted before it is parsed), so there is no
	// event_type label; break failures down via MessagesProcessed/MessagesFailed.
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

// ObservabilityDomain is the `domain` const label value of every metric this
// service emits (gincommon.Config.Domain). All services in the IAM subsystem
// MUST use "iam" so cross-service aggregation queries such as
// sum by (domain) (rate(platform_messages_processed_total[5m])) remain valid.
const ObservabilityDomain = "iam"

// constLabels returns gincommon's {domain, service, environment} const labels,
// the same set every gincommon, platform-events and platform-pgcommon collector
// carries. Before ObservabilityMiddlewares has run (unit tests that skip
// gincommon bootstrapping) it returns only the domain label, so registration
// still succeeds.
func constLabels() prometheus.Labels {
	labels := gincommon.MetricsConstLabels()
	if len(labels) == 0 {
		return prometheus.Labels{"domain": ObservabilityDomain}
	}
	return labels
}

var registerOnce sync.Once

// Register wires business metrics onto gincommon's Prometheus registerer
// (same registry and {domain, service, environment} const labels as HTTP metrics).
// Call once at startup AFTER ObservabilityMiddlewares has run and BEFORE
// the /metrics endpoint is served. Idempotent.
func Register() {
	registerOnce.Do(registerMetrics)
}

func registerMetrics() {
	labels := constLabels()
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
	// stamped centrally via constLabels() so aggregation across the fleet
	// (IAM, Billing, Workflow, etc.) stays valid.

	// platform-events registers the same four consumer metric names
	// (received/processed/failed/duplicate) in events.InitMetrics. Register runs
	// first, so this service owns them and events.InitMetrics reports those four
	// as RegistrationWarnings (logged at startup) and disables its copies. That
	// is deliberate: the help text differs, so the registry never hands
	// platform-events these collectors and no message is counted twice.
	platform := labels

	MessagesReceived = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name:        "platform_messages_received_total",
		Help:        "Total inbound messages pulled from a queue before dedup/dispatch, by queue.",
		ConstLabels: platform,
	}, []string{"queue"})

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
	// Pre-init both consumer labels so the legacy compat counter shows
	// zero-baseline from the first scrape — including the delegation consumer,
	// which was omitted originally. Raw strings used intentionally: observability
	// must not import internal/core/domain (arch rule: observability anyVendorDeps only).
	for _, c := range []string{"user_event_consumer", "delegation_events_consumer"} {
		ProcessedEventsDuplicates.WithLabelValues(c)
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
		MessagesReceived.WithLabelValues(q.queue)
		for _, et := range []string{q.knownET, "unknown"} {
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
