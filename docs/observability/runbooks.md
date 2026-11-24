# Runbooks: iam-user-profile alerts

Runbooks for every alert in [`deploy/monitoring/app-alerts.yml`](../../deploy/monitoring/app-alerts.yml) and the Helm [`PrometheusRule`](../../deploy/helm/templates/prometheusrule.yaml) (the same 18 rules). The heading is the alert name, and the alert's `runbook` annotation (`iam-user-profile/<slug>`) points to the same entry. Every alert carries `domain="iam"`, `service="iam-user-profile"` and `environment`. Schema-registry alerts (`deploy/monitoring/schema-registry-alerts.yml`) have their own runbook: [`../runbook-schema-registry.md`](../runbook-schema-registry.md). Platform-level alerts on the libraries' own metrics are documented in each library's `docs/observability/runbooks.md`.

Common starting points:

- Rollouts: `count by (version) (platform_build_info{service="iam-user-profile",environment="$environment"})`
- Logs (Loki): `{service="iam-user-profile"} | json`, then follow `trace_id` into Tempo.
- Readiness: `GET /readyz` gates on the app pool and the outbox runner; the BYPASSRLS `sysPool` and Valkey are reported as `ok`/`degraded` but do **not** take the pod out of rotation (a cache blip used to remove every replica at once). A `degraded` entry in the body is the signal to look at them.
- Error bodies carry a `code` (`internal/adapter/inbound/http/middleware.go`, `domainErrorStatus`): `dependency_unavailable` (503) is Postgres/PgBouncer — SQLSTATE class 08, 53, 57 (including a `statement_timeout`) or 58, or a closed pool — while a plain 500 is an unhandled error.

## Availability

### IAMUserProfileDown

`runbook: iam-user-profile/service-down`

**Meaning.** No pod has been scraped as healthy (`up`) for 2 minutes. Profile reads, the Approver signature flow, `GET /users/:id/llm-context` (RAG & Generation) and every internal provisioning call from the IAM gateway are failing.

**Triage.**
1. `kubectl get pods -l app.kubernetes.io/name=iam-user-profile` and `kubectl describe pod` for crash loops and probe failures.
2. Startup panics are deliberate for bad configuration, and the panic message names the cause: `validateRequiredEnv` (missing env, `MIGRATION_DATABASE_URL` with `PG_BOUNCER_MODE=true`, a non-`rediss://` `VALKEY_URL` in `prod`/`staging`), an invalid `APP_ENV`, `DLQ preflight` (a consumed queue without a usable RedrivePolicy), `init glue codec` (an embedded event schema not registered/`AVAILABLE` in Glue — `make schema-verify`).
3. Migrations run at startup: check the logs for a migration lock wait or a dirty migration. After a `helm rollback` the older image logs `database schema is newer than this image's migrations — continuing (rollback)` and keeps running — that is expected (migrations are expand/contract). A *foreign* or *dirty* version still fails startup.
4. No pods at all after a release: the chart refuses to render in `prod`/`staging` without `env.GLUE_REGISTRY_NAME` or `env.RAG_SERVICE_URL`, and the release job fails without the `HELM_EXISTING_SECRET` variable — check the release workflow's "Deploy with Helm" step, not the cluster.

**Mitigate.** Roll back the last deploy, or fix the named configuration.

### IAMUserProfileReplicasMissing

`runbook: iam-user-profile/service-down`

**Meaning.** Fewer than 2 replicas are healthy. One more disruption takes the service down, and node drains are blocked by the PDB.

**Triage.** As for `IAMUserProfileDown`, per pod. Check node pressure, pending pods and the HPA.

## HTTP errors and latency

### IAMUserProfileHighErrorRate / IAMUserProfileCriticalErrorRate

`runbook: iam-user-profile/high-error-rate`

**Meaning.** More than 5% (warning, 5 m) or 20% (critical, 2 m) of requests returned 5xx. `metric_status: proposed` (the `platform_http_*` metrics await ratification).

**Triage.**
1. Which routes: `sum by (route, error_class) (rate(platform_http_requests_total{service="iam-user-profile",status_class="5xx"}[5m]))`.
2. The error body's `code`:
   - `dependency_unavailable`: Postgres or PgBouncer. Check `platform_db_pool_*` (acquire waits, empty acquires), slow queries, RDS and PgBouncer health; `/readyz` for the sysPool.
   - request timeout (`{"error":"request timeout"}`, counted in `platform_http_request_timeouts_total`): the 30 s request deadline.
   - plain `500`: an unhandled error, logged with its `trace_id`.
3. Valkey failures are advisory on the request path (cache misses fall through to Postgres), so a Valkey outage shows as latency, not errors; `/readyz` reports `cache: degraded` and stays ready.

**Mitigate.** Roll back a bad version, or restore the failing dependency.

### IAMUserProfileHighLatency / IAMUserProfileCriticalLatency

`runbook: iam-user-profile/high-latency`

**Meaning.** p99 across all routes is above 2 s (warning, 10 m) or 25 s (critical, 5 m). At 25 s requests are close to the 30 s deadline and many are timing out.

**Triage.**
1. Which routes: `histogram_quantile(0.99, sum by (route, le) (rate(platform_http_request_duration_seconds_bucket{service="iam-user-profile"}[5m])))`.
2. Database: slow-query log entries (`PG_SLOW_QUERY_THRESHOLD`, 200 ms), `platform_db_pool_acquire_duration_seconds` for pool waits, `PG_STATEMENT_TIMEOUT` (5 s) hits.
3. Valkey: a cold or slow cache sends `POST /users:batch` and `GET /users/:id/llm-context` to Postgres on every call.
4. S3: the signature presign/confirm routes call S3 synchronously (no metric covers S3 calls — `platform_dependency_request_seconds` is SNS/SQS/codec only); if only those routes are slow, check AWS S3/KMS health.

## Outbox and provisioning

### IAMUserProfileOutboxStuck

`runbook: iam-user-profile/outbox-dead-letter`

**Meaning.** An outbox event exhausted `OUTBOX_MAX_ATTEMPTS` (5) and was moved to `outbox_dead_letters` (`platform_dlq_messages_total{operation="outbox_publish"}`). Downstream consumers (Audit Log, AuthZ Enrichment, Workflow, Delegation) never received it.

**Triage.**
1. Which events: `sum by (event_type) (increase(platform_dlq_messages_total{service="iam-user-profile",operation="outbox_publish"}[1h]))`.
2. Outbox runner logs for the SNS publish error: `SNS_TOPIC_ARN`, IAM `sns:Publish`, Glue codec errors (`platform_dependency_request_seconds_count{dependency="codec",outcome="error"}`).
3. `outbox.Runner.ListDeadLetters` / `SELECT * FROM outbox_dead_letters ORDER BY failed_at DESC` for the stored error.

**Mitigate.** Fix the cause, then replay with `outbox.Runner.ReprocessDeadLettersWith(ctx, DLQFilter{EventType: ...}, limit)`.

### IAMUserProfileProvisioningSpike

`runbook: iam-user-profile/provisioning-spike`

**Meaning.** More than 10 profiles per second are being provisioned for 5 minutes.

**Triage.** A bulk import or tenant onboarding is expected traffic. Otherwise look for a retry storm or loop in the caller (IAM gateway / Event Consumer): `sum by (route) (rate(platform_http_requests_total{service="iam-user-profile",route=~"/internal/users.*"}[5m]))` and the callers' logs.

## Compliance (LLD §11.2)

### IAMUserProfileSignatureErasurePending / IAMUserProfileSignatureErasurePendingStale / IAMUserProfileSignatureErasureFailing

`runbook: iam-user-profile/signature-erasure`

**Meaning.** GDPR Art. 17 erasure of approver signatures is not completing within the 15-minute SLA (LLD §11.1). `…Pending`: `iam_user_profile_signature_erasure_pending` > 0 for 15 m; `…PendingStale`: at least one user pending longer than 15 m (a deterministic failure on that row); `…Failing`: a reconciler run in the last 15 m reported failures. All `severity: critical`, `compliance: gdpr`.

**Triage.**
1. CronJob: `kubectl get cronjob <release>-signature-erasure`, recent jobs and their logs (`kubectl logs -l app.kubernetes.io/component=signature-erasure-reconciler`); its span is `reconciler.signature-erasure`.
2. Split failures by reason: `max by (error_reason) (max_over_time(iam_user_profile_signature_erasure_failed_total[1h]))`. The CronJob pushes a fresh registry every run, so each sample is **that run's** failure count, not a running total — `increase()`/`rate()` give wrong numbers here; read the latest value (`iam_user_profile_signature_erasure_failed_total` instant query) for the last run, `max_over_time` for the window:
   - `delete_replica` → CRR replica bucket IAM (`SignatureReplicaVersion*` statements of the reconciler's own role, `deploy/iam/reconciler-policy.json`; check the CronJob's ServiceAccount carries that role) or `S3_REPLICA_*` config;
   - `delete_primary` → primary bucket / KMS permissions (`s3:DeleteObjectVersion`, `kms:*`);
   - `list_error` → `s3:ListBucketVersions`;
   - `clear_flag` → database reachability or the `SYSTEM_DATABASE_URL` BYPASSRLS role.
3. `…Failing` depends on the CronJob's pushed metrics: if `PROMETHEUS_PUSHGATEWAY_URL` is unset, the counter never reaches Prometheus and only the two gauge alerts (from the server pods) can fire.
4. A version S3 refuses to delete (e.g. AccessDenied on one version, a KMS error) fails the whole erasure: S3 reports it inside a successful `DeleteObjects` response, and the reconciler logs `N of M object versions not deleted (first: key=… code=…)` and keeps the row pending. The flag is cleared only for the exact key the run erased.
5. While a user's erasure is pending, their signature presign/confirm returns `409 signature_erasure_pending` (the object key is per user, so a new upload would be erased too). Users hitting that 409 for longer than one CronJob interval are a symptom of this alert.

**Mitigate.** Fix the permission or configuration; the next run (every 5 minutes) retries every pending row.

### IAMUserProfileStaleIdpSyncSpike

`runbook: iam-user-profile/stale-idp-sync`

**Meaning.** The IdP-sync recency guard is skipping PATCHes whose `event_time` is not newer than `users.last_idp_sync_at` (`iam_user_profile_stale_idp_sync_skipped_total`). Usually webhook reordering; sustained, it can mean a caller is replaying old events or clocks are skewed.

**Triage.** Keycloak event delivery order and retries, the Event Consumer's SQS visibility timeout, and pod clock skew. The skipped updates are not applied, so check the affected user's current identity fields against Keycloak.

### IAMUserProfileProvisionalUsersStale

`runbook: iam-user-profile/provisional-users-stale`

**Meaning.** Lazily self-provisioned (`provisional`) rows have not been enriched by an identity backfill within 15 minutes (`iam_user_profile_provisional_users_stale`). Users see missing display data.

**Triage.** The enrichment path is the IAM Event Consumer's Keycloak → `PATCH /internal/users/:id` call. Check that consumer and its queue, and this service's `/internal/users` 4xx/5xx rate.

### IAMUserProfileRLSCrossTenantAccess

`runbook: iam-user-profile/rls-cross-tenant`

**Meaning.** Row-level security blocked a read or write of a row belonging to a different tenant than the session's `app.tenant_id` (`iam_rls_violations_total{violation_type="cross_tenant_access"}`). Either an attack or a serious application bug. Pages on the first occurrence (no `for`). `metric_status: proposed`.

**Triage.** `SELECT * FROM rls_violation_log WHERE violation_type = 'cross_tenant_access' AND occurred_at > now() - interval '30 minutes' ORDER BY occurred_at DESC` — `user_id`, `app_tenant_id`, `row_tenant_id`, `table_name`, `session_role`, `query_text`. Correlate with request logs by time and user.

**Mitigate.** Treat as a security incident until explained; block the caller if it is not one of ours.

### IAMUserProfileRLSMissingGUC

`runbook: iam-user-profile/rls-missing-guc`

**Meaning.** Queries are running without a valid `app.tenant_id` GUC (`violation_type="missing_or_invalid_guc"`) for 10 minutes. RLS fails closed, so these return no rows — callers see 404s or empty results. `metric_status: proposed`.

**Triage.** Which tables and roles in `rls_violation_log`. A request-path query missing `GUCBridgeMiddleware` or a background job using the app pool instead of `sysPool` are the usual causes.

## Inbound SQS consumers

The two consumers: `tenant-lifecycle-user-profile-q` (`TenantOffboarded` → tenant-wide GDPR scrub) and `delegation-ended-user-profile-q` (`DelegationEnded` → clear the delegator's `delegate_user_id`). Both dedup through platform-events' inbox (`processed_events`) and dead-letter through `WithDLQForwarding`.

### IAMUserProfileConsumerHandlerFailing

`runbook: iam-user-profile/consumer-handler-failing`

**Meaning.** `platform_messages_failed_total` has been non-zero for 5 minutes for a `queue` / `event_type`. Failed messages are redelivered; at `SQS_MAX_RECEIVE_COUNT` (4) platform-events forwards them to the DLQ.

**Triage.**
1. Why: `sum by (queue, event_type, reason) (rate(platform_messages_failed_total{service="iam-user-profile"}[5m]))` — `handler_error` (logs: `TenantOffboarded scrub did not fully succeed`, `DelegationEnded: failed to clear delegate pointer`), `handler_panic`, `malformed` / `decode_error` (a producer is sending something this service cannot parse — a non-UUID envelope id is `handler_error` from the inbox).
2. `handler_error` on `TenantOffboarded` is usually Postgres (`dependency_unavailable`) or S3 (signature deletion during the scrub).

### IAMUserProfileInboundDeadLettered

`runbook: iam-user-profile/inbound-dead-letter`

**Meaning.** An inbound message was forwarded to its queue's DLQ (`platform_dlq_messages_total{operation="consume"}`, by `event_type` and `reason`). A `TenantOffboarded` message there means a tenant's users were **not** scrubbed (GDPR); a `DelegationEnded` one means a stale delegate pointer was not cleared (DEL-6 may still have cleared it synchronously).

**Triage.**
1. `reason` (metric label): `max_receive_count` (the handler kept failing — see `IAMUserProfileConsumerHandlerFailing`), `malformed` / `decode_error` (producer bug — check the producer's schema and Glue registration), `explicit` (this service rejected the message as one that can never succeed — the cause is in the message's `DLQReason` attribute, step 2).
2. Read the DLQ message: its `DLQReason` and `ConsumerName` attributes, the original body and attributes are preserved. `DLQReason` values set by this service:
   - `invalid_tenant_id` — the envelope `tenant_id` is missing or not a UUID;
   - `consumed_schema_violation` — the payload is not a valid `TenantOffboarded` (missing `tenant_id`/`realm`/`export_s3_key`/`offboarded_at`, bad timestamp) or `DelegationEnded` (bad `delegator_id`, or a non-UUID `delegate_user_id` / `delegate_id`);
   - `tenant_id_mismatch` — a `TenantOffboarded` whose payload `tenant_id` differs from the envelope's: the tenant-wide scrub was **not** run. Treat as a producer bug or a misrouted message; confirm with iam-realm-provisioner which tenant was offboarded before redriving.

**Mitigate.** Fix the cause, then redrive the DLQ to the source queue (SQS console "Start DLQ redrive" or `aws sqs start-message-move-task`). Redriven messages are processed normally: the inbox never recorded a dead-lettered message.

### IAMUserProfileConsumerNotProcessing

`runbook: iam-user-profile/consumer-not-processing`

**Meaning.** Messages are received on a queue but none reached `processed` in 10 minutes.

**Triage.** Handler panics or hangs (`platform_message_processing_duration_seconds`, `platform_message_timeouts_total`), Postgres unreachable, or a visibility timeout (`SQS_VISIBILITY_TIMEOUT`, 30 s) shorter than a tenant scrub so messages keep reappearing — a large tenant's `ScrubTenant` can exceed it; raise it or `SQS_CONCURRENCY` accordingly.

### IAMUserProfileQueueDepthHigh

`runbook: iam-user-profile/consumer-not-processing`

**Meaning.** `platform_queue_depth` for one of the two inbound queues exceeds 100 messages for 5 minutes — the consumer is not receiving at all (stopped, crashed, not started) or is processing far slower than the publish rate.

**Triage.**
1. `kubectl get pods -l app.kubernetes.io/name=iam-user-profile` — confirm pods are running and Ready.
2. Check logs for consumer-startup errors: `kubectl logs -l ... | grep -E "consumer|queue"`.
3. Check that `SQS_QUEUE_URL` / `DELEGATION_EVENTS_QUEUE_URL` are set; an empty URL starts the idle consumer which never polls.
4. Verify the SQS queue still exists and IAM allows `sqs:ReceiveMessage` (check for `AccessDenied` in logs).
5. If `IAMUserProfileConsumerNotProcessing` also fires, the consumer IS running but handlers fail — follow that runbook.
6. If queue depth keeps growing, consider raising `SQS_CONCURRENCY` or investigating upstream message rate spikes.
