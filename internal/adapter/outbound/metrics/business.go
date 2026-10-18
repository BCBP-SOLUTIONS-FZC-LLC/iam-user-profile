// Package metrics registers Prometheus metrics for the iam-user-profile service,
// classified by the Enterprise Platform Observability Standard (adopted 2026-09-12):
//
//   - Tier 1 (platform_*): cross-domain, identical semantics across IAM,
//     Billing, Workflow, Tender Management, Notifications, Documents.
//     Example: platform_messages_processed_total{domain="iam", queue="tenant-lifecycle-user-profile-q", event_type="TenantOffboarded"}.
//
//   - Tier 2 (iam_*): domain-shared, identical semantics across IAM services.
//     Example: iam_rls_violations_total.
//
//   - Tier 3 (iam_user_profile_*): service-specific, owned by this team.
//     Pattern: <domain>_<service>_<metric>.
//     Example: iam_user_profile_users_provisioned_total.
//
// Every collector is built by platform-gincommon: Tiers 1 and 2 from the
// central Platform Observability Registry (gincommon.NewShared*Vec, so name,
// help, labels and buckets are exactly the registry's), Tier 3 through
// gincommon.NewCounterVec / NewGauge, which enforce the iam_user_profile_
// prefix, suffixes and prohibited labels. All carry the {domain, service,
// environment} const labels gincommon resolved, so instrumentation code
// cannot omit or misspell them. HTTP request metrics are emitted by
// platform-gincommon; the SQS consumer-lifecycle metrics
// (platform_messages_received/processed/failed_total, in-flight, processing
// duration) by platform-events' consumer itself, and duplicates by its inbox.
//
// iam_user_profile_processed_events_duplicates_total is the Tier 3
// predecessor of the Proposed platform_duplicate_messages_total and remains
// this repo's alerting source until the Tier 1 name is ratified.
package metrics

import (
	"errors"
	"slices"
	"sync"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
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
	// warn-level missing_or_invalid_guc. Tier 2, registry-shared across IAM
	// services; record through AddRLSViolations.
	RLSViolations *prometheus.CounterVec

	// ProcessedEventsDuplicates counts SQS redeliveries filtered by the
	// processed_events ledger (IDEMP-4), by consumer. Authoritative until
	// platform_duplicate_messages_total (Proposed) is ratified.
	ProcessedEventsDuplicates *prometheus.CounterVec

	// UnknownEventAcknowledged counts inbound events with no registered
	// handler — acked forward-compat so new event types do not wedge the queue.
	UnknownEventAcknowledged *prometheus.CounterVec

	// ── Tier 1 (platform_*) ────────────────────────────────────────────────────

	// DuplicateMessages is platform_duplicate_messages_total{queue,event_type}
	// (registry-shared, Proposed). platform-events' inbox increments it on a
	// duplicate delivery; this package only holds the shared collector.
	DuplicateMessages *prometheus.CounterVec

	// CacheHits counts successful Valkey reads (live entry found), labelled by
	// operation (key-prefix: user, llmctx, sig, llmprefs, notif).
	CacheHits *prometheus.CounterVec

	// CacheMisses counts Valkey reads that found nothing (cache miss or
	// tombstone), labelled by operation. rate(hits)/rate(hits+misses) gives the
	// hit ratio per operation.
	CacheMisses *prometheus.CounterVec
)

// ObservabilityDomain is the `domain` const label value of every metric this
// service emits (gincommon.Config.Domain). All services in the IAM subsystem
// MUST use "iam" so cross-service aggregation queries such as
// sum by (domain) (rate(platform_messages_processed_total[5m])) remain valid.
const ObservabilityDomain = "iam"

var (
	registerMu   sync.Mutex
	registerDone bool
)

// Register builds and registers every collector this service owns onto
// gincommon's registerer (the same registry as the HTTP metrics). Call it
// after ObservabilityMiddlewares (which fixes the {domain, service,
// environment} identity), before events.InitMetrics (so platform-events
// adopts the registry-shared collectors instead of registering its own) and
// before /metrics is served.
//
// Every constructor is gincommon's: Tiers 1 and 2 from the Platform
// Observability Registry (NewShared*Vec), Tier 3 through NewCounterVec /
// NewGauge, which validate the iam_user_profile_ prefix, suffixes and
// prohibited labels and inject the identity const labels. They need that
// identity, so until gincommon is initialised Register is a no-op and every
// call site's nil guard records nothing; the first call after initialisation
// builds everything. Idempotent.
func Register() {
	registerMu.Lock()
	defer registerMu.Unlock()
	if registerDone || len(gincommon.MetricsConstLabels()) == 0 {
		return
	}
	registerShared()
	registerServiceMetrics()
	prewarm()
	registerDone = true
}

// registerShared builds the registry-owned Tier 1 and Tier 2 collectors. A
// collector platform-events (or an earlier registration) already holds is
// adopted rather than duplicated, so the call is order-tolerant.
func registerShared() {
	// Tier 1 — written by platform-events' inbox on a duplicate delivery; this
	// service holds the same collector so tests and prewarm can reach it.
	DuplicateMessages = mustShared(gincommon.NewSharedCounterVec(nil, "platform_duplicate_messages_total"))
	// Tier 2 — domain-shared (platform-gincommon v1.5.0): name, help and the
	// fixed violation_type vocabulary come from the registry.
	RLSViolations = mustShared(gincommon.NewSharedCounterVec(nil, "iam_rls_violations_total"))
}

// mustShared returns the collector gincommon built, or — when an identical
// collector is already registered (platform-events registered it first) —
// the existing one. Any other registration error panics, like MustRegister.
func mustShared[C prometheus.Collector](c C, err error) C {
	if err == nil {
		return c
	}
	var are prometheus.AlreadyRegisteredError
	if errors.As(err, &are) {
		if existing, ok := are.ExistingCollector.(C); ok {
			return existing
		}
	}
	panic("metrics: register shared platform collector: " + err.Error())
}

// must panics on a Tier 3 construction error: a name, suffix or label the
// standard rejects is a programming error caught at startup.
func must[C any](c C, err error) C {
	if err != nil {
		panic("metrics: register service collector: " + err.Error())
	}
	return c
}

// registerServiceMetrics builds the Tier 3 iam_user_profile_* collectors.
func registerServiceMetrics() {
	UsersProvisioned = must(gincommon.NewCounterVec(nil,
		"iam_user_profile_users_provisioned_total",
		"Total number of user profiles successfully provisioned."))
	UsersDeleted = must(gincommon.NewCounterVec(nil,
		"iam_user_profile_users_deleted_total",
		"Total number of user profiles soft-deleted (GDPR erasure)."))
	AvailabilityChanges = must(gincommon.NewCounterVec(nil,
		"iam_user_profile_availability_changes_total",
		"Total number of availability status changes, by new status.",
		"status"))
	SignaturesUploaded = must(gincommon.NewCounterVec(nil,
		"iam_user_profile_signatures_uploaded_total",
		"Total number of approver signatures successfully uploaded and confirmed."))
	SignaturesDeleted = must(gincommon.NewCounterVec(nil,
		"iam_user_profile_signatures_deleted_total",
		"Total number of approver signatures deleted."))
	StaleIdpSyncSkipped = must(gincommon.NewCounterVec(nil,
		"iam_user_profile_stale_idp_sync_skipped_total",
		"IdP-sourced PATCH updates skipped because event_time <= last_idp_sync_at."))
	ProvisionalUsersStale = must(gincommon.NewGauge(nil,
		"iam_user_profile_provisional_users_stale",
		"Number of provisional users older than the freshness threshold."))
	SignatureErasurePending = must(gincommon.NewGauge(nil,
		"iam_user_profile_signature_erasure_pending",
		"Number of users with signature_erasure_pending = true, waiting for reconciler."))
	SignatureErasurePendingStale = must(gincommon.NewGauge(nil,
		"iam_user_profile_signature_erasure_pending_stale",
		"Number of users whose signature_erasure_pending has been true longer than the LLD §11.1 SLA. Non-zero indicates a stuck reconciler."))
	SignatureErasureFailed = must(gincommon.NewCounterVec(nil,
		"iam_user_profile_signature_erasure_failed_total",
		"Erasure reconciler attempts that failed. error_reason: list_error, delete_primary, delete_replica, clear_flag.",
		"error_reason"))
	ProcessedEventsDuplicates = must(gincommon.NewCounterVec(nil,
		"iam_user_profile_processed_events_duplicates_total",
		"Inbound SQS messages skipped because event_id was already in processed_events. Authoritative alerting source until platform_duplicate_messages_total (Proposed) is ratified.",
		"consumer"))
	UnknownEventAcknowledged = must(gincommon.NewCounterVec(nil,
		"iam_user_profile_unknown_event_acknowledged_total",
		"Inbound events with no handler registered — acknowledged without processing.",
		"consumer", "event_type"))
	CacheHits = must(gincommon.NewCounterVec(nil,
		"iam_user_profile_cache_hits_total",
		"Valkey reads that found a live entry, by operation (key-prefix: user, llmctx, sig, llmprefs, notif).",
		"operation"))
	CacheMisses = must(gincommon.NewCounterVec(nil,
		"iam_user_profile_cache_misses_total",
		"Valkey reads that found nothing (cache miss or tombstone), by operation.",
		"operation"))
}

// rlsViolationTypes is the registry's fixed violation_type set for
// iam_rls_violations_total.
var rlsViolationTypes = []string{"cross_tenant_access", "missing_or_invalid_guc", "missing_primary_email", "other"}

// AddRLSViolations adds n to iam_rls_violations_total{violation_type}. A
// violation_type outside the registry's set is recorded as "other". Nil-safe.
func AddRLSViolations(violationType string, n float64) {
	if RLSViolations == nil {
		return
	}
	if !slices.Contains(rlsViolationTypes, violationType) {
		violationType = "other"
	}
	RLSViolations.WithLabelValues(violationType).Add(n)
}

// RecordCacheHit increments iam_user_profile_cache_hits_total for op. Called
// by the port.CacheObserver implementation wired in cmd/server/main.go.
func RecordCacheHit(op string) {
	if CacheHits != nil {
		CacheHits.WithLabelValues(op).Inc()
	}
}

// RecordCacheMiss increments iam_user_profile_cache_misses_total for op.
func RecordCacheMiss(op string) {
	if CacheMisses != nil {
		CacheMisses.WithLabelValues(op).Inc()
	}
}

// prewarm initialises every bounded label combination so the first scrape
// shows 0 rather than "no data".
func prewarm() {
	UsersProvisioned.WithLabelValues()
	UsersDeleted.WithLabelValues()
	SignaturesUploaded.WithLabelValues()
	SignaturesDeleted.WithLabelValues()
	StaleIdpSyncSkipped.WithLabelValues()
	for _, r := range []string{"list_error", "delete_primary", "delete_replica", "clear_flag"} {
		SignatureErasureFailed.WithLabelValues(r)
	}
	for _, v := range rlsViolationTypes {
		RLSViolations.WithLabelValues(v)
	}
	// Raw strings used intentionally: observability must not import
	// internal/core/domain (arch rule: observability anyVendorDeps only).
	for _, c := range []string{"user_event_consumer", "delegation_events_consumer"} {
		ProcessedEventsDuplicates.WithLabelValues(c)
	}
	for _, op := range []string{"user", "llmctx", "sig", "llmprefs", "notif"} {
		CacheHits.WithLabelValues(op)
		CacheMisses.WithLabelValues(op)
	}
	for _, s := range []string{"available", "busy", "ooo"} {
		AvailabilityChanges.WithLabelValues(s)
	}
}
