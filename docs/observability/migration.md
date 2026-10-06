# Renamed and removed metric names

iam-user-profile moved to the Enterprise Platform Observability Standard in three steps. The service has never been deployed to any environment (`v0.1.0` is the only tag, see `VERSIONING.md`), so no dashboard, alert or stored series depended on the old names. Every old name was **renamed or removed outright, with no compatibility period**, and the alerts, prometheus-adapter rule and docs in this repo were rewritten in the same change. `metricslint refs` (in CI) rejects any removed `platform_*`/library name that comes back.

## 1. Three-tier hierarchy (2026-09-12)

Service metrics moved from a flat `iam_*` namespace to the three tiers: names unique to this service gained the `iam_user_profile_` prefix, and the one IAM-wide concept kept `iam_*`.

| Removed name | Replacement | Notes |
|---|---|---|
| `iam_users_provisioned_total` | `iam_user_profile_users_provisioned_total` | |
| `iam_users_deleted_total` | `iam_user_profile_users_deleted_total` | |
| `iam_availability_changes_total` | `iam_user_profile_availability_changes_total` | |
| `iam_signatures_uploaded_total` | `iam_user_profile_signatures_uploaded_total` | |
| `iam_signatures_deleted_total` | `iam_user_profile_signatures_deleted_total` | |
| `iam_stale_idp_sync_skipped_total` | `iam_user_profile_stale_idp_sync_skipped_total` | |
| `iam_provisional_users_stale` | `iam_user_profile_provisional_users_stale` | gauge |
| `iam_signature_erasure_pending` | `iam_user_profile_signature_erasure_pending` | gauge |
| `iam_signature_erasure_pending_stale` | `iam_user_profile_signature_erasure_pending_stale` | gauge |
| `iam_signature_erasure_failed_total` | `iam_user_profile_signature_erasure_failed_total` | |
| `iam_processed_events_duplicates_total` | `iam_user_profile_processed_events_duplicates_total` | Tier 3 predecessor of `platform_duplicate_messages_total` |
| `iam_unknown_event_acknowledged_total` | `iam_user_profile_unknown_event_acknowledged_total` | |
| `iam_rls_violations_total` | unchanged | Tier 2 (IAM domain-shared) |

## 2. Platform library migration (2026-10-02)

The platform libraries dropped their pre-standard names (gincommon v1.4.0, platform-events/v2, platform-pgcommon/v2). Every query in this repo was rewritten to the `platform_*` successor:

| Removed name | Replacement | Label changes |
|---|---|---|
| `http_requests_total` | `platform_http_requests_total` | + `domain`, `environment`; − `version`; `status` → `status_class` |
| `http_request_duration_seconds` | `platform_http_request_duration_seconds` | same; identical buckets |
| `http_requests_per_second` (prometheus-adapter) | `platform_http_requests_per_second` | derived from `platform_http_requests_total` |
| `outbox_dead_letters_total` | `platform_dlq_messages_total{operation="outbox_publish"}` | `reason="max_attempts"`; keyed by `event_type`, so alerts guard born-at-1 series |

The identity became mandatory at the same time: `domain="iam"` via `gincommon.Config.Domain` / `OBSERVABILITY_DOMAIN`, and `APP_ENV` restricted to `local, dev, test, staging, prod` (Helm changed `production` to `prod`). platform-pgcommon's `pgcommon_*` and platform-events' `events_*` / `outbox_*` / `sqs_*` names were removed the same way; their replacements are in each library's `docs/observability/`.

## 3. Registry and ownership corrections (LLD rev 0.55, 2026-10-05)

| Before | After | Why |
|---|---|---|
| `platform_messages_{received,processed,failed}_total` built by this service (help text of its own; `queue="tenant_lifecycle"` / `"delegation_events"`; `reason="handler_error"` only) | recorded by platform-events' SQS consumer; `queue` is the SQS queue name (`tenant-lifecycle-user-profile-q`, `delegation-ended-user-profile-q`); `reason` ∈ `handler_error`, `handler_panic`, `malformed`, `decode_error`, `dead_letter_error` | Registered first with different help text, the service's copies made `events.InitMetrics` refuse and disable the library's four consumer collectors |
| `platform_duplicate_messages_total{queue="tenant_lifecycle"…}` recorded by this service | recorded by platform-events' inbox (queue from the queue URL) | Dedup moved onto `pkg/inbox`, which counts it itself |
| Tier 2 `iam_rls_violations_total` defined by hand | built from the registry (`gincommon.NewSharedCounterVec`, platform-gincommon v1.5.0) | The registry defines its help and labels; `violation_type` is a fixed set (`other` for anything unexpected) |
| Tier 3 collectors built with `prometheus.New*` | built with `gincommon.NewCounterVec` / `NewGauge` | gincommon validates the `iam_user_profile_` prefix, suffixes and prohibited labels at startup |
| CronJob identity `service="iam-user-profile-reconciler"` | `service="iam-user-profile"`; run identified by the Pushgateway `cronjob="signature-erasure"` group | Tier 3 names must sit under the service's own prefix |
| `iam_user_profile_signature_erasure_failed_total` (CronJob) never exported | pushed to `PROMETHEUS_PUSHGATEWAY_URL` at the end of each run | A CronJob pod is never scraped; `IAMUserProfileSignatureErasureFailing` could not fire |

Alert rules on the changed series kept their names; only the `queue` label values in their notifications changed.

## Querying after the migration

```promql
# Inbound failure ratio per queue (was service-built, queue="tenant_lifecycle")
sum by (environment, queue) (rate(platform_messages_failed_total{service="iam-user-profile"}[5m]))
  / sum by (environment, queue) (rate(platform_messages_received_total{service="iam-user-profile"}[5m]))

# Inbound messages forwarded to a DLQ, by cause (counted once, by the library)
sum by (environment, event_type, reason) (increase(platform_dlq_messages_total{service="iam-user-profile", operation="consume"}[15m]))

# Duplicate deliveries — authoritative Tier 3 counter until the Tier 1 name is ratified
sum by (environment, consumer) (rate(iam_user_profile_processed_events_duplicates_total[15m]))
```
