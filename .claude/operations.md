# Security

## Tenant isolation (Layer 2, HLD §7.2)

- RLS policy on every tenant-scoped table keyed on `app.tenant_id` GUC.
- GUC injected transaction-locally by `platform-pgcommon` from `gincommon.RequestContext`.
- Service role lacks `BYPASSRLS`.
- Service **never** accepts `tenant_id` from request body for query scoping; always derives from GUC.

## Trust boundary

- **Accepted infrastructure dependency (2026-10-06):** the shared Envoy Gateway removes any client-supplied `x-user-id` / `x-tenant-id` / `x-tenant-roles` and sets them from validated JWT claims before forwarding. Enforced in the gateway configuration, not in this repo — do not add JWT parsing or header stripping here.
- Trusts `x-*` headers because mTLS guarantees they originate from Envoy after JWT validation.
- No token verification performed.
- Defence in depth for internal routes: the chart's HTTPRoute does not route `/api/v1/internal` (`ingress.blockedPathPrefixes`), and every internal route requires the `iam-system` role.
- platform-gincommon's `RequireAuth` (part of `ProtectedMiddlewares` on `/api/v1`) rejects missing/empty/>256-byte/control-char identity headers with `401`; internal routes add `RequireInternalCaller()` (`iam-system` on every internal route; `llm-system` only on `llmSystemAllowedRoutes` = `GET /api/v1/internal/users/:id/llm-context`), `notification-system` only on `notificationSystemAllowedRoutes` = `POST /api/v1/internal/users:notification-context`), and the user-facing `/users` routes add `RejectLLMSystemPrincipal()` / `RejectNotificationSystemPrincipal()` (`403`). `GUCBridgeMiddleware` bridges `x-user-id: llm-system` to `requestctx.LLMSystemUUID` (`…00d1`); any other non-UUID user id except `iam-system` is `401`.
- Internal routes additionally gated by Kubernetes NetworkPolicy — only `networkPolicy.internalCallers` (iam-event-consumer, iam-delegation, iam-org-membership by default) and `llmWorkersCaller` (pods `app.kubernetes.io/name: llm-workers` in namespace `llm-workers`, default on, rev 0.76) reach the API port directly. No Istio AuthorizationPolicy in this chart, so the NetworkPolicy is L4 only (no path/method limit).

## Signature object security (10.3)

- Private S3 bucket, SSE-KMS encrypted, keyed by tenant UUID.
- Only raster types (PNG, JPEG) accepted; SVG rejected (prevents stored-XSS/SSRF).
- All access via short-lived presigned URLs (PUT 300 s, GET 300 s).
- Presigned PUT binds `Content-Type`, `content-length-range` (0–1 MB), `x-amz-server-side-encryption: aws:kms`.
- On confirm, `object_key` must equal the presign-issued `{tenant_id}/{user_id}/signature` (`domain.SignatureObjectKey`) — a tenant-prefix check let user A bind (and later erase) user B's object.
- Presign and confirm return `409 signature_erasure_pending` while the previous signature is still being erased (same per-user key — a new upload would be erased with it).
- `signature_image_hash` (SHA-256, recomputed server-side) enables Tender Service tamper detection.

## PII handling (10.4)

- Display name, email, phone, job title, signature image are PII.
- Scrubbed on GDPR delete.
- Excluded from logs (structured logging redacts these fields).
- Never logged: signature URLs, object keys, private preference values.

# Observability

## SLOs (p99, HLD §3.4)

Targets only — there are no SLO recording rules or burn-rate alerts yet; threshold alerts cover them (see `docs/observability/README.md#slos`).

| Endpoint type | Target | Notes |
|---|---|---|
| `POST /users:batch` | 30 ms | Valkey MGET + DB fill for misses |
| `GET /users/:id` | 20 ms | Single Valkey lookup |
| Write endpoints | 100 ms | RunInTx + outbox + cache tombstone |
| Cache hit ratio | ≥ 90% target | Alert below 90% |
| Availability | 99.9% monthly | HLD §3.4 per-service target |

## Metrics

All metrics carry the `{domain, service, environment}` const labels (`domain="iam"`), injected by platform-gincommon's constructors (`NewShared*Vec` for registry Tier 1/2, `NewCounterVec`/`NewGauge` for Tier 3); the build version is only on `platform_build_info{version}`. **`docs/observability/` is the reference:** `README.md` (how the standard is implemented, who counts what, CI checks), `metric-registry.md` (generated inventory — `make metrics-inventory`), `migration.md` (renamed/removed names), `runbooks.md` (one entry per alert; each alert's `runbook` annotation points there). `make metrics-lint` runs the same checks as CI.

- RED metrics per route (rate, errors, duration) from `gincommon` middleware.
- `platform_http_request_timeouts_total` counter distinguishes timeout-induced 503s.
- `pgmetrics` query histograms; slow-query log at 200 ms threshold.
- `platform_outbox_leased_events` and `platform_dlq_messages_total{operation="outbox_publish"}` from `platform-events` (alert on dead-letter increase > 0).
- `platform_telemetry_label_overflow_total{label="event_type"}` (alert on rate > 0 — means an event type string is malformed or the event_type limit is too low).

**Tier 1 — platform_\* (cross-domain, `{domain="iam", service, environment}`):**

Recorded by **platform-events**, not by this service (the hand-built shadow collectors and `handleWithMetrics` were removed — registered first, they disabled platform-events' own copies):

- `platform_messages_received_total{queue}`, `platform_messages_processed_total{queue, event_type}`, `platform_messages_failed_total{queue, event_type, reason}` — per message by platform-events' SQS consumer. `queue` is the SQS queue name (`tenant-lifecycle-user-profile-q`, `delegation-ended-user-profile-q`); `reason` ∈ `handler_error`, `handler_panic`, `malformed`, `decode_error`, `dead_letter_error`.
- `platform_duplicate_messages_total{queue, event_type}` — redelivery skipped by platform-events' inbox (Proposed). This service only holds the registry-shared collector (`gincommon.NewSharedCounterVec`).

*Note:* until `platform_duplicate_messages_total` is ratified, the Tier 3 `iam_user_profile_processed_events_duplicates_total{consumer}` (bumped by `consumer/dedup.go`'s `countingLedger`) is the authoritative alerting source. All collectors are built by platform-gincommon (registry entries for Tier 1/2, prefix-validated constructors for Tier 3); a unit test asserts platform-events/pgcommon register with zero warnings and the scrape passes `obsregistry.Validate`.

**Tier 2 — iam_\* (domain-shared, `{service, environment}`):**

- `iam_rls_violations_total{violation_type}` (LLD v10) — counter re-exported from `rls_violation_log` by the in-process exporter (see below), built from the registry entry (`gincommon.NewSharedCounterVec`, Proposed). `violation_type` is the registry's fixed set — `cross_tenant_access`, `missing_or_invalid_guc`, `missing_primary_email`, `other`; record through `metrics.AddRLSViolations`, which maps anything else to `other`. All four are pre-warmed.

**Tier 3 — iam_user_profile_\* (service-specific, `{service, environment}`):**

- `iam_user_profile_users_provisioned_total` — successful profile creations (Provision + lazy EnsureSelfProvisioned).
- `iam_user_profile_users_deleted_total` — successful GDPR soft-deletions.
- `iam_user_profile_availability_changes_total{status}` — availability status changes, labelled by new status (`available`/`busy`/`ooo`).
- `iam_user_profile_signatures_uploaded_total` — successful signature confirmations.
- `iam_user_profile_signatures_deleted_total` — successful signature deletions.
- `iam_user_profile_stale_idp_sync_skipped_total` (LLD v10) — `PatchIdentity` calls where the recency guard skipped a stale IdP event (`event_time <= last_idp_sync_at`).
- `iam_user_profile_provisional_users_stale` (LLD v10, gauge) — count of `users` rows with `provisional=true` older than the lazy-provision SLA window; scraped from a periodic query.
- `iam_user_profile_signature_erasure_pending` (LLD v10, gauge) — count of `users` rows with `signature_erasure_pending=true`. Populated by BOTH the reconciler pod AND by `runSignatureErasurePendingExporter` in the long-running server so Prometheus sees a stable series across reconciler pod exits.
- `iam_user_profile_signature_erasure_pending_stale` (LLD v10, gauge) — count of rows whose `signature_erasure_pending` has been true longer than the 15-min SLA. Non-zero on a stable window is a stuck-reconciler signal. Populated by `runSignatureErasurePendingExporter`.
- `iam_user_profile_signature_erasure_failed_total{error_reason}` (LLD v10) — reconciler failures. `error_reason` labels: `list_error`, `delete_primary`, `delete_replica`, `clear_flag`. Alert authors must split PromQL by reason to distinguish AWS-side failures from DB-side ones.
- `iam_user_profile_processed_events_duplicates_total{consumer}` — Tier 3 predecessor of the Proposed `platform_duplicate_messages_total`; the **authoritative** duplicate-delivery alerting source until that is ratified (`.github/scripts/metrics-registry-lint.sh` fails CI if a live alert queries the Proposed name).
- `iam_user_profile_unknown_event_acknowledged_total{consumer, event_type}` — inbound events with no handler registered, acked forward-compat. `event_type` comes from the message, so it is capped (`consumer/dedup.go` `unknownTypeLabel`): the first 20 distinct well-formed types keep their name, later or malformed ones are `other` (the log line keeps the real type).

**Compliance-metric exporters (LLD v10)** — all use the `sysPool` (`SYSTEM_DATABASE_URL`, BYPASSRLS role) so cross-tenant reads succeed:

- `runRLSViolationExporter` — every minute, `ClaimRLSViolations` stamps unexported `rls_violation_log` rows `exported_at` (`FOR UPDATE SKIP LOCKED`, batches of 5000), groups by `violation_type` and adds to `iam_rls_violations_total`. Each row is counted by exactly one replica, so `sum()` over pods is the true count (it used to be ×replicas — a 5-minute `occurred_at` window re-read by every pod).
- `runProvisionalStaleExporter` — every 5 min, counts `users WHERE provisional AND created_at < now()-15min`, sets `iam_user_profile_provisional_users_stale` gauge.
- `runSignatureErasurePendingExporter` — every 5 min, sets both the pending and pending-stale gauges from long-running server pods (the CronJob-only path was unreliable because the reconciler pod exits between scrapes).

**Alerts** — 18 rules, identical in `deploy/helm/templates/prometheusrule.yaml` and the flat copy `deploy/monitoring/app-alerts.yml` (keep them in sync; `promtool check rules` passes both). Every rule has a `runbook: "iam-user-profile/<slug>"` annotation pointing at its entry in `docs/observability/runbooks.md`; rules on Proposed registry metrics (`platform_http_*`, `iam_rls_violations_total`) carry `metric_status: proposed`.

- Availability: `IAMUserProfileDown` (critical), `IAMUserProfileReplicasMissing` (warning) — on `up{job=<release fullname>}`.
- HTTP: `IAMUserProfileHighErrorRate` (>5%) / `IAMUserProfileCriticalErrorRate` (>20%), `IAMUserProfileHighLatency` (p99 >2 s) / `IAMUserProfileCriticalLatency` (p99 >25 s).
- Outbox / provisioning: `IAMUserProfileOutboxStuck` (`platform_dlq_messages_total{operation="outbox_publish"}`, born-at-1 series guard), `IAMUserProfileProvisioningSpike` (>10 provisions/s).
- Compliance (LLD §11.2): `IAMUserProfileSignatureErasurePending`, `…PendingStale`, `…Failing` (critical, `compliance: gdpr`; `…Failing` depends on the CronJob's Pushgateway push), `IAMUserProfileStaleIdpSyncSpike`, `IAMUserProfileProvisionalUsersStale`, `IAMUserProfileRLSCrossTenantAccess` (pages on first occurrence, no `for:`), `IAMUserProfileRLSMissingGUC`.
- Consumers: `IAMUserProfileConsumerHandlerFailing` (`platform_messages_failed_total` > 0 for 5 m), `IAMUserProfileInboundDeadLettered` (`platform_dlq_messages_total{operation="consume"}` — a message forwarded to its queue's DLQ; a `TenantOffboarded` there is an un-run GDPR scrub), `IAMUserProfileConsumerNotProcessing` (received but nothing processed for 10 m).

**Label plumbing:** the ServiceMonitor sets `honorLabels: true` (otherwise prometheus-operator's `service` target label — the Kubernetes Service name — overwrites the app's `service` identity label, renaming it `exported_service`), and the Helm rules filter `service=` through the `iam-user-profile.metricsService` helper (= `APP_NAME`), never the release fullname.

**Important:** HTTP error-rate alerts (`IAMUserProfileHighErrorRate`, `IAMUserProfileCriticalErrorRate`) use `status_class="5xx"` — this is the label platform-gincommon emits. Using `status=~"5.."` matches nothing and makes the alert permanently silent.

## Tracing & logging

- OTel OTLP initialized by `gincommon.InitTracingWithConfig` with the metrics identity (service, version, domain, environment); `OTEL_EXPORTER_OTLP_ENDPOINT=none` disables export. pgx query spans use `gincommon.NewSpanTracer`; `/metrics` is `gincommon.MetricsHandler()`.
- One outbound HTTP call: `GET /api/internal/models` to RAG & Generation Service (startup + 5-min TTL).
- Logs are Zap-structured, carry `trace_id`, `tenant_id`, `user_id`, never log PII/signature keys/URLs.

## Health

- `/healthz` — liveness (always 200 if process up).
- `/readyz` — gates on the app pool `Health()` and the outbox runner's first successful poll (503 with a per-dependency breakdown otherwise). The sysPool (`sys_database`) and Valkey (`cache`) are reported as `ok`/`degraded` but **do not fail readiness**: failing on them took every replica out of rotation at once (a Valkey failover or a system-role credential rotation became a full outage), although reads fall back to Postgres and the sysPool serves only background work.
- `terminationGracePeriodSeconds: 85` — 5 s `preStop` sleep (`preStopSleepSeconds`, Kubernetes `lifecycle.sleep` — lets the gateway drop the pod before SIGTERM) + 30 s HTTP drain + 30 s outbox drain (`OUTBOX_DRAIN_TIMEOUT`) + 10 s SQS drain (`SQS_DRAIN_TIMEOUT`, both consumers stop in parallel) + 5 s pool drain + 5 s buffer (see `deploy/helm/values.yaml`).
- Helm scheduling/gateway: `topologySpreadConstraints` (hostname skew ≤ 1, zone best-effort) instead of hard anti-affinity, `maxSurge: 1`/`maxUnavailable: 0`; HTTPRoute `ingress.blockedPathPrefixes` (`/api/v1/internal` not routed); CORS allow-list without identity headers; gateway rate limit as a `BackendTrafficPolicy`; `release.yml` needs `HELM_EXISTING_SECRET` (and takes `HELM_VALUES_FILE`).
- Helm values worth knowing:
  - `networkPolicy.internalCallers` — the in-cluster pods allowed to call the API port directly (default: `iam-event-consumer`, `iam-delegation`, `iam-org-membership` by `app.kubernetes.io/name`; each entry a `podSelector` and/or `namespaceSelector`, `[]` admits none). Any pod admitted can claim `iam-system` for any tenant, so never use `podSelector: {}`. Also `ingressControllerNamespaceSelector`/`ingressControllerPodSelector` (gateway), `metricsIngress` (Prometheus), `httpEgressPorts` (80, 8080, 9091) + OTLP 4318.
  - `llmWorkersCaller` (rev 0.76) — `enabled` (base default **false**; `true` in `deploy/helm/values-{dev,staging,prod}.yaml`, as in Org & Membership and Tender ACL), `namespaceSelector` (`kubernetes.io/metadata.name: llm-workers`), `podSelector` (`app.kubernetes.io/name: llm-workers`), `serviceAccountName` (`llm-workers`, contract documentation only). Renders a NetworkPolicy peer on the API port; `helm template` fails on an empty `podSelector` or `namespaceSelector`.
  - `autoscaling` — HPA on CPU (70 %) and memory (75 %), 3–10 replicas; `targetRPSPerReplica` default **`0` = off**. Set it only after prometheus-adapter serves `platform_http_requests_per_second` (`deploy/monitoring/README.md`): the HPA does **not** fall back to CPU when a metric is unavailable — it still scales up on the others but never scales down.
  - `signatureErasure` — `enabled`, `schedule` (`*/5 * * * *`), `activeDeadlineSeconds` 360, `batchSize` 100, `replicaBucket`/`replicaRegion`, and `serviceAccount` (`create: true`, name defaults to `<fullname>-reconciler`, `annotations` for the reconciler IRSA role ARN).
  - Prod render guard (`iam-user-profile.validateProdValues`): with `env.APP_ENV` `prod`/`staging` the chart refuses to render without `env.GLUE_REGISTRY_NAME`, `env.RAG_SERVICE_URL`, `env.SQS_QUEUE_URL`, `env.DELEGATION_EVENTS_QUEUE_URL`, and (when `signatureErasure.enabled`) `env.PROMETHEUS_PUSHGATEWAY_URL`.
- Migrations at pod start are **expand/contract**: after `helm rollback` the older image continues on the newer schema (`RunMigrations` warns on a recorded version newer than its embedded ones) instead of crash-looping; a foreign/dirty version still fails.

## Graceful shutdown order (LLD v10 correction)

`cmd/server/main.go` orders shutdown steps deliberately:

1. `srv.Shutdown(shutdownCtx)` — stop accepting HTTP, drain in-flight (30 s).
2. `outboxRunner.Stop()` — publishes events committed before shutdown; honours `OUTBOX_DRAIN_TIMEOUT`.
3. `cancelBackgroundWork()` — cancels the ctx used by OOO sweep, exporters, SQS consumer.
4. `sqsConsumer.Stop()` / `delegationConsumer.Stop()` — **in parallel**, each waiting for in-flight handlers (`SQS_DRAIN_TIMEOUT`); an interrupted handler is redelivered.
5. `cache.Close()` — after every HTTP-driven cache read has completed.
6. `pool.DrainAndClose` / `sysPool.DrainAndClose` — wait for in-flight `WithConn`/`RunInTx`, then close, on their **own 5 s deadline** (`poolDrainCtx`; step 1's `shutdownCtx` has normally expired by then). Budget: 85 s grace = 5 preStop + 30 HTTP + 30 outbox + 10 SQS + 5 pool drain + 5 buffer.
7. Flush tracing and logs (`gincommon.Shutdown`).

Step 2 MUST come before step 3. The outbox Runner respects the ctx passed to `Start()`, so cancelling before `Stop()` would turn its `DrainTimeout` into a no-op and drop events committed during the HTTP-drain window.

## Signature erasure reconciler (LLD v10)

- Deployed as a Kubernetes CronJob (`deploy/helm/templates/signature-erasure-cronjob.yaml`), schedule **every 5 minutes**.
- Binary: `cmd/reconciler/main.go`; consumes `signature_erasure_service.go`. Defaults `APP_NAME` to `iam-user-profile` — the same identity as `cmd/server` (gincommon accepts Tier 3 names only under the service's own `iam_user_profile_` prefix, so a separate `-reconciler` service name would panic at `metrics.Register`); the job is told apart by its span name; calls `gincommon.ObservabilityMiddlewares` + `metrics.Register()` at startup even though this binary has no gin engine/`/metrics` endpoint of its own (the collectors still need to exist because the job increments them), and wraps the reconcile run in its own OTel span (`reconciler.signature-erasure`). A CronJob pod is never scraped, so at the end of each run `pushMetrics` pushes the registry to `PROMETHEUS_PUSHGATEWAY_URL` (job `iam-user-profile-reconciler`, grouping `cronjob="signature-erasure"`). It is **required outside dev** (the binary exits without it); unset in dev skips the push.
- Uses the **sysPool** (`SYSTEM_DATABASE_URL`, BYPASSRLS role) for the cross-tenant `ListSignatureErasurePending` / `ClearSignatureErasurePending` queries. **Required outside dev:** the binary exits at startup when `SYSTEM_DATABASE_URL` is unset and `APP_ENV` is not `local`/`dev`/`test` (the app-DSN fallback would make it a silent no-op under RLS), and when the system role cannot bypass RLS or lacks UPDATE (`PoolRolePosture.CanWrite`). Helm passes it from the Secret to both the Deployment and the CronJob.
- **Cross-region CRR erasure (LLD §8.7 K2):** when `S3_REPLICA_BUCKET` is set, `ObjectStore.DeleteAllVersions` sweeps both primary and replica buckets before clearing the flag. Failures on the replica are wrapped with a `"replica bucket %q:"` prefix so the reconciler classifies by `error_reason=delete_replica`.
- **Own IRSA role (least privilege, v1.3):** the CronJob runs under its own ServiceAccount (`signatureErasure.serviceAccount`, default `<fullname>-reconciler`) with `iam-user-profile-reconciler` / `deploy/iam/reconciler-policy.json` — `s3:ListBucketVersions`/`s3:ListBucket` + `s3:DeleteObjectVersion` on the primary bucket (`SignatureVersionList`, `SignatureVersionDelete`) and the same on the replica bucket scoped by `aws:ResourceTag/GDPRErasureReplica=true` (`SignatureReplicaVersion*`, only needed with CRR), plus logs. No KMS/SNS/SQS/Glue. The API server's role (`deploy/iam/policy.json`) has no delete/list-versions permission and no replica access; the chart refuses to render the CronJob on the server's ServiceAccount.
- Batch size controlled by `SIGNATURE_ERASURE_RECONCILE_BATCH`.
- End-to-end flow described in `flows-and-concurrency.md`.

## Runbooks

- `docs/runbook-schema-registry.md` — operator runbook for Glue registry drift, schema rollback, IAM permission failures, and the `schema-gov` CLI (LLD v10).

# Configuration

**Key env vars:**

| Variable | Default | Notes |
|---|---|---|
| `APP_NAME` | `iam-user-profile` | Observability `service` label + OTel service name (server and reconciler alike); Helm alert rules filter on it via `iam-user-profile.metricsService` |
| `APP_ENV` | `dev` | `local` \| `dev` \| `test` \| `staging` \| `prod` (gincommon rejects anything else, incl. `production`). The `environment` label on every metric/trace; dev-like values relax `validateRequiredEnv`; `prod`/`staging` require a `rediss://` Valkey URL; also the AsyncAPI page's environment badge |
| `OBSERVABILITY_DOMAIN` | `iam` | `domain` label; the code also sets `Config.Domain="iam"` explicitly |
| `METRICS_PORT` | `9090` | Dedicated `/metrics` listener (`gincommon.MetricsHandler()`), separate from the API port |
| `APP_PORT` | `8080` | HTTP listen port |
| `DATABASE_URL` | — | Full DSN; takes precedence over `PG_*` vars |
| `PG_HOST` | `localhost` | |
| `PG_PORT` | `5432` (`.env-example`: `5433`) | `5433` is the local PgBouncer; migrations/system pool use the direct port `5434` locally |
| `PG_BOUNCER_MODE` | `false` (`.env-example` + Helm: `true`) | Set `true` when the pool routes through PgBouncer (simple-query protocol); then `MIGRATION_DATABASE_URL` is required |
| `MIGRATION_DATABASE_URL` | — | Direct Postgres DSN for migrations; bypasses PgBouncer (advisory locks are session-scoped). Falls back to `DATABASE_URL`/`PG_*` if unset — allowed only without PgBouncer: with `PG_BOUNCER_MODE=true` it is required even when `DATABASE_URL` is set (that DSN points at PgBouncer too). No statement timeout is applied to migrations |
| `SYSTEM_DATABASE_URL` | — | **LLD §4.4** BYPASSRLS pool DSN — used by the erasure reconciler, OOO expiry sweep, and compliance-metric exporters (`runProvisionalStaleExporter`, `runSignatureErasurePendingExporter`, `runRLSViolationExporter`). Must target a role with `BYPASSRLS` (e.g. `user_profile_migrator`) — it must be able to write (the reconciler, OOO sweeps and RLS export UPDATE through it). **Not `admin_readonly`**: that role is NOLOGIN and SELECT-only; both binaries now refuse to start on a system role without UPDATE. **Required outside dev** — both binaries refuse to start without it; in dev it falls back to `DATABASE_URL` with a startup warning and cross-tenant queries return 0 rows. Helm passes it from the Secret |
| `PG_USER` | — | Required if `DATABASE_URL` unset |
| `PG_PASSWORD` | — | Required if `DATABASE_URL` unset |
| `PG_DBNAME` | — | Required if `DATABASE_URL` unset |
| `PG_SSLMODE` | `require` | `disable` locally. In `prod`/`staging` `validateRequiredEnv` rejects anything but `require`/`verify-ca`/`verify-full`, and requires the same `sslmode` on `DATABASE_URL`/`MIGRATION_DATABASE_URL`/`SYSTEM_DATABASE_URL` (pgx would otherwise use `prefer`, silently plaintext) |
| `PG_MAX_CONNS` | `10` (Helm `15`) | Pool size per pod instance |
| `PG_MIN_CONNS` | `2`, `0` when `PG_BOUNCER_MODE=true` (`.env-example`/Helm: `0`) | Keep `0` under PgBouncer txn pooling |
| `PG_SLOW_QUERY_THRESHOLD` | `200ms` | Slow-query log threshold |
| `VALKEY_URL` | `localhost:6379` | Valkey address; required. `prod`/`staging`: must be `rediss://` (TLS) |
| `SNS_TOPIC_ARN` | — | `iam.user.events` topic ARN. Required outside dev; empty in dev = `noopPublisher` (outbox rows are drained and dropped, nothing reaches SNS) |
| `SQS_QUEUE_URL` | — | Inbound `TenantOffboarded` consumer queue; empty in dev/local/test = the consumer goroutine is never started, so nothing is consumed and nothing is logged; in prod/staging an empty value panics at startup. **Required outside dev** (`local`/`dev`/`test`) — `validateRequiredEnv` panics, and the chart will not render in prod/staging without it |
| `SQS_CONCURRENCY` | `2` | Concurrent message handler goroutines (`eventcfg.LoadSQS`, `platform-events`) |
| `SQS_MAX_MESSAGES` | `10` | Messages per `ReceiveMessage` poll |
| `SQS_WAIT_SECONDS` | `20` | Long-poll wait time |
| `SQS_VISIBILITY_TIMEOUT` | `30s` | Message visibility timeout while a handler runs |
| `SQS_MAX_RECEIVE_COUNT` | `0` (Helm/`.env-example`: `4`) | Deliveries after which platform-events forwards a still-failing message to the DLQ (`events.WithDLQForwarding`); must be strictly below the queues' RedrivePolicy `maxReceiveCount` (5) |
| `SQS_QUEUE_DEPTH_INTERVAL` | `0` (Helm: `60s`) | `platform_queue_depth` / `platform_dlq_depth` sampling (Proposed) |
| `DELEGATION_EVENTS_QUEUE_URL` | — | Inbound `DelegationEnded` queue (empty = idle, dev only); same `SQS_*` settings. **Required outside dev**, like `SQS_QUEUE_URL`. Both queues must have a RedrivePolicy — `cmd/server` refuses to start otherwise (`consumer.RequireDLQ`) |
| `OTEL_TRACES_SAMPLER_RATIO` | `1.0` locally (Helm `0.1`) | Root-span head sampling (platform-gincommon). There is no `OTEL_SERVICE_NAME`: `service.name` is `APP_NAME`, passed to `InitTracingWithConfig` |
| `LOG_LEVEL` / `LOG_SAMPLING` | `debug` / `false` locally; `info` / `false` (Helm) | platform-gincommon logger |
| `PG_STATEMENT_TIMEOUT` / `PG_LOCK_TIMEOUT` | unset = server setting (`.env-example`, compose, Helm: `5s` / `2s`) | platform-pgcommon, `SET LOCAL` per transaction (holds behind PgBouncer); lock expiry (55P03) → 503 |
| `SQS_RETRY_BACKOFF` / `SQS_MAX_RETRY_BACKOFF` | `0` (off) / `15m` (Helm `60s` / `15m`; local `5s` / `1m`) | platform-events v2.1 `WithRetryBackoff`, wired by `config.SQSConsumerOptions`: an unsettled message is hidden for base·2^(n-1) after its n-th delivery (`ChangeMessageVisibility`, capped, jitter) — ~1m/2m/4m before the 4th-delivery dead-letter instead of three fixed-visibility retries in ~2 min |
| `SQS_DRAIN_TIMEOUT` | `30s` (Helm `10s`) | Consumer shutdown drain (both consumers in parallel); 10 s keeps the shutdown inside the 85 s grace period. `SQS_HANDLER_TIMEOUT` deliberately unset |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | unset → `localhost:4317` (`.env-example` / docker-compose: `none`) | OTLP gRPC endpoint. `none` (platform-gincommon ≥ v1.6.0) disables export but keeps trace/request IDs — the local default, since docker-compose runs no collector. Helm: set your collector |
| `OTEL_EXPORTER_OTLP_INSECURE` | `true` locally, `false` in Helm | Plaintext OTLP |
| `OTEL_PROPAGATOR_BAGGAGE` / `OTEL_TRACES_IGNORE_REMOTE_PARENT_SAMPLED` | `false` / `false` | platform-gincommon: W3C baggage propagation; ignoring an incoming parent's sampled flag |
| `AWS_REGION` | `ap-south-1` | AWS region |
| `AWS_ACCESS_KEY_ID` | — | Local/floci only — deployed pods use IRSA; the Helm chart passes no static keys |
| `AWS_SECRET_ACCESS_KEY` | — | |
| `OUTBOX_POLL_INTERVAL` | `500ms` | Outbox runner poll cycle |
| `OUTBOX_BATCH_SIZE` | `50` | Records per poll cycle |
| `OUTBOX_MAX_ATTEMPTS` | `5` | Before moving to dead-letter |
| `OUTBOX_DRAIN_TIMEOUT` | `30s` | Drain timeout during graceful shutdown |
| `OUTBOX_PUBLISH_CONCURRENCY` | `4` (Helm default; platform default is `1`) | Concurrent SNS publish goroutines |
| `OUTBOX_PUBLISH_TIMEOUT` | (platform default) | Per-message SNS publish timeout |
| `OUTBOX_STARTUP_JITTER` | `0` | Random delay before first outbox poll |
| `OUTBOX_CLAIM_LEASE_DURATION` | (platform default) | LLD v10 explicit env var — lease duration for the outbox claim (how long a claimed batch is invisible to other pollers before it can be re-claimed) |
| `OUTBOX_RETENTION_DAYS` | `8` | Days to retain published `outbox_events` rows before `runner.PrunePublished` deletes them — separate knob from `PROCESSED_EVENTS_TTL_DAYS` below (outbox retention vs. consumer dedup-ledger TTL) |
| `PROCESSED_EVENTS_TTL_DAYS` | `8` | Days to retain processed SQS event IDs (PE-1: strictly > 7-day SQS main-queue lifetime) |
| `CACHE_TTL_SECONDS` | `300` | Base cache TTL in seconds (LLD v10 explicit env var; actual TTL = base ± 30 s jitter) |
| `OOO_SWEEP_INTERVAL_SECONDS` | `60` | In-process `runOOOSweep` ticker (not a CronJob) for OOO activation/expiry |
| `SIGNATURE_ERASURE_RECONCILE_BATCH` | `100` | LLD v10 — max `users` rows the reconciler processes per run (set on the CronJob) |
| `PROMETHEUS_PUSHGATEWAY_URL` | — | Reconciler only: Pushgateway its run's metrics are pushed to (grouping `cronjob="signature-erasure"`). **Required outside dev** (the reconciler exits; the chart will not render in prod/staging while `signatureErasure.enabled`); unset in dev = no push |
| `RAG_SERVICE_URL` | `http://localhost:8081` | RAG & Generation Service base URL (LLM model allow-list fetch). Required outside dev |
| `RAG_MODELS_CACHE_TTL` | `5m` | In-process TTL for the allowed model list |
| `FALLBACK_LLM_MODELS` | compiled-in list | Comma-separated LLM allow-list used when the RAG service is unreachable at startup |
| `DOCS_ENABLED` / `DOCS_AUTH_TOKEN` | `false` (Helm) / — | Serve `/swagger` and `/asyncapi` in prod; when enabled, provide `DOCS_AUTH_TOKEN` (add it to the Helm Secret) |
| `S3_BUCKET` | — | Signature bucket name (required for signature endpoints) |
| `S3_PRESIGN_EXPIRY_SECONDS` | `300` | Presigned PUT/GET URL lifetime; must be an integer 30–900 (startup panic otherwise) |
| `S3_REPLICA_BUCKET` | — | **LLD §8.7 K2** cross-region CRR replica bucket name. When set, `ObjectStore.DeleteAllVersions` sweeps both primary and replica during GDPR erasure (S3 does NOT replicate version-specific deletes). Leave empty for single-region deployments |
| `S3_REPLICA_REGION` | — | Region of the replica bucket; if the replica lives in the same region as the primary, leave empty |
| `AWS_ENDPOINT_URL` | — | floci endpoint override for local dev/CI (`http://localhost:4566`); leave empty in prod |
| `GLUE_REGISTRY_NAME` | `iam-events` (local dev default) | Glue Schema Registry name. Safe to set in any environment, including with `PG_BOUNCER_MODE=true` — Glue encoding happens at SNS-publish time via `events.WithCodec` (platform-events v1.4.0), never touching the JSONB outbox. Non-empty by default in `.env-example` since floci includes Glue in its free tier; leave blank for `NoopCodec` (dev only — required outside dev). The startup by-definition lookup is bounded to 20 s. See `api-and-events.md` for details |
| `SCHEMA_GOV_IMAGE` | (workflow-pinned) | Container image for `schema-gov` CLI invocations in CI |
| `BUILD_VERSION` | `dev` | Injected at build (Helm: the image tag); the `version` label appears **only** on `platform_build_info` |

See `.env-example` for full list. **Not read by anything (removed):** `GLUE_REGISTRY_ARN` (only the IAM policy's `glue_registry_arn` template input), `OTEL_SERVICE_NAME`, `ENV`.

**Helm Secret keys** (`envFromSecret`, every key must exist): `DATABASE_URL`, `MIGRATION_DATABASE_URL`, `SYSTEM_DATABASE_URL`, `VALKEY_URL`, `SNS_TOPIC_ARN`, `S3_BUCKET`. No static AWS keys — pods use IRSA (`serviceAccount.annotations`, policy in `deploy/iam/policy.json`, v1.4: consume-only on the two inbound queues, `SendMessage` only on their DLQs; the CronJob uses `signatureErasure.serviceAccount` with `reconciler-policy.json`). Prefer `existingSecret` in production; `secretValues` refuses to render with an empty key.

# CI/CD

GitHub Actions (`.github/workflows/`):

1. **validate-test.yml** — on push/PR (single `test` job, steps run in sequence):
   - Race detector + coverage: unit + postgres + integration with `-race`, merges coverage profiles
   - Coverage gate: combined statement coverage ≥ 95%; uploads `coverage.out` artifact, emits `pct` output for `pr-summary`
   - E2E: `make test-e2e` (`test/e2e/`, `-tags=e2e`) — full-stack, self-contained via Postgres + floci testcontainers (`test/fixtures/floci*.go`), no coverage profile. `TestE2E_EventPublishing_GlueEncoding` runs against floci's Glue registry
   - Architecture lint: `go-arch-lint` enforces Clean Architecture rules
   - Swagger staleness: `make swag` + diff
   - Schema sync: `schema-gov extract --check`

2. **validate-quality.yml** — on push/PR:
   - `go mod verify`, HTML-escaped-operator check on workflow files
   - `gofmt` check, `go mod tidy` drift check
   - `go vet` / `golangci-lint` (default build + `integration,e2e` tags)
   - Observability standard (`make metrics-lint` locally): `check-metric-naming.sh` (collectors only from gincommon constructors, tier prefixes/suffixes), `metrics-registry-lint.sh` (no Proposed Tier 1 candidate queried by a live alert), `metricslint.sh` (platform-gincommon `metricslint check` on a real scrape, `metricslint refs deploy docs`, `docs/observability/metric-registry.md` drift)
   - `govulncheck`
   - Dockerfile base-image digest check

3. **Additional workflows / jobs:**
   - `build-image` — Hadolint + `.dockerignore` check as its first steps (fail-fast, no separate job), then Docker Buildx build + GHCR cache; `linux/amd64` only
   - `changelog-check` — fails if CHANGELOG.md not updated when source changes
   - `trivy` — CVE scan (CRITICAL/HIGH); SARIF + CycloneDX SBOM
   - `smoke` — smoke tests run via `.github/scripts/smoke-tests.sh` against the built image (not a Go test suite)
   - `pr-summary` — posts Markdown status table on every PR push

4. **Push to `main`** — builds + pushes `linux/amd64` image to GHCR; signs with Cosign keyless signing (Sigstore OIDC); self-verifies signature.

5. **Release (`v*` tags, `release.yml`)** — validate-test + validate-quality → build (verify tag matches checkout, CHANGELOG entry, release binaries) → docker (build/push GHCR, Trivy, SBOM, SLSA provenance, Cosign sign + verify) → **deploy-gate** (Helm upgrade with `HELM_EXISTING_SECRET` / `HELM_VALUES_FILE`, deployed-digest check, rollout wait, 2-min 5xx-rate < 1 % check; `helm rollback` on failure) → GitHub Release (notes from CHANGELOG, SBOM, provenance, binaries). `make schema-verify` (every produced schema definition registered + `AVAILABLE` — the pod's startup lookup) is **not** wired into `release.yml`; run it before deploying. Glue registration is `schema-registry.yml` (`schema-gov validate` → `register` on the PascalCase staged copy, plus prune/usage-check/enforce-lifecycle/diff); `schema-prune.yml` and `schema-health-quarterly.yml` are the scheduled housekeeping workflows.

# Schema Governance (`platform-schemagov`)

**AWS gate.** The Glue jobs in `schema-registry.yml` (staging, production), `schema-prune.yml` and `schema-health-quarterly.yml` are gated on `vars.AWS_REGION != ''` and show as *skipped* until AWS is wired (as in iam-org-membership). `AWS_REGION` must be a repository/organization variable — job-level `if` cannot see environment variables; `GLUE_REGISTRY_NAME` and the `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` secrets are per environment. `pr-check` guards its own AWS steps and always runs validation.

Read this before touching anything in `scripts/`, `.github/workflows/schema-registry.yml`, or any
file related to Glue, CloudWatch, or event schema validation.

**Status: migration complete.** All schema-governance logic lives in
`github.com/BCBP-SOLUTIONS-FZC-LLC/platform-schemagov` and is invoked as the `schema-gov` CLI. CI
installs it from source (`pip install git+…/platform-schemagov.git@v0.4.0`, a "Install schema-gov"
step in each workflow — the GHCR image is no longer pulled); local `make schema-*` targets run it via
`docker run "$(SCHEMA_GOV_IMAGE)"`. The nine scripts that previously implemented governance in
`scripts/` have been removed.

```
platform-schemagov/
  schemagov/core/       — pure validation and classification logic (no I/O, no AWS)
  schemagov/adapters/   — AWS + filesystem I/O (boto3, git, filesystem)
  schemagov/cli/        — CLI commands exposed as `schema-gov`
```

**Rule: keep governance logic out of `scripts/` and out of workflow `run:` blocks. Extend
`platform-schemagov` instead.** When asked to add, extend, or fix schema-governance behavior, the
answer is always: implement it in `platform-schemagov`, expose it as a CLI command, call it from
the workflow as `schema-gov <command>` (installed by the "Install schema-gov" step).

## Local scripts — what remains in `scripts/`

These files are local dev/build tooling, **not** governance logic, and are not subject to
this migration:

| File | Purpose |
|---|---|
| `scripts/init-db.sql` | Local dev DB setup — bootstrap superuser creates `user_profile_migrator` (migrations, BYPASSRLS) and `user_profile_app` (NOSUPERUSER NOBYPASSRLS), extensions, default privileges |
| `scripts/rls-check.sh` | `make rls-check` — proves row-level security is enforced on the local stack |
| `scripts/init-floci.sh` | floci S3 bucket + SNS/SQS topology + Glue registry bootstrap |
| `scripts/patch-swagger-extensions.py` | Swagger post-processing during `make swag` |
| `scripts/merge_coverage.py` | Merges per-suite coverage profiles for the CI gate |
| `scripts/validate-metrics.sh` | Legacy metric-naming check — tracked but not called by `make` or CI (superseded by `.github/scripts/check-metric-naming.sh` / `make metrics-lint`) |

Do not add any new governance-related file to `scripts/`.

## Rules

**Do:**
- Implement new governance behavior in `platform-schemagov` and call it from the workflow.
- Delete scripts from `scripts/` once their CLI replacement is confirmed working in CI.
- When a script has a bug, fix the `platform-schemagov` module — not the script.
- If `schema-gov` is missing a command you need, say so explicitly and implement the command in
  `platform-schemagov` before wiring it into the workflow.

**Do not:**
- Add new files to `scripts/` for governance logic.
- Modify any script already replaced by a `schema-gov` command.
- Add `pip install`, `python3 -c`, or inline Python governance logic to the workflow.
- Add new `aws` CLI commands or `jq` pipelines inside workflow `run:` blocks.
- Increase bash complexity in `scripts/*.sh` — those files are frozen pending deletion.
- Copy validation logic from one place to another — if it exists in `platform-schemagov`, call it
  from there.
- Add new bash functions to the workflow to work around a missing CLI command.

## Adding new governance behavior

When governance logic is needed that `schema-gov` does not yet support, follow this sequence —
do not skip steps:

1. **Core module** (`platform-schemagov/schemagov/core/your_module.py`) — pure logic, no
   `print()`/`sys.exit()`/`open()`/`boto3`; returns a result dataclass with `errors`/`warnings`
   lists.
2. **Adapter** (`platform-schemagov/schemagov/adapters/your_adapter.py`) — I/O and AWS, client
   injected via `__init__` for testability; returns structured data, raises on failure, never
   prints.
3. **CLI command** (`platform-schemagov/schemagov/cli/commands/your_command.py`) — owns all
   output and exit codes; calls the pure core function and returns `1 if result.errors else 0`.
   Register it in `platform-schemagov/schemagov/cli/main.py`.
4. **Workflow step** — call the new command as `schema-gov your-command [flags]` after the
   "Install schema-gov" step (locally: a `make` target using `docker run "$(SCHEMA_GOV_IMAGE)"`,
   see Docker Run Reference below).
5. **Delete the old script** — if this replaces something in `scripts/`, remove it.

### Extraction guidance

When converting an existing `scripts/` file into a `platform-schemagov` module:

| Original pattern | Target pattern |
|---|---|
| `argparse` / `sys.argv` | Remove — CLI layer owns argument parsing |
| `print(...)` | Remove — CLI layer owns output via `cli/output.py` |
| `sys.exit(1)` | Remove — return a result object with `errors: list[str]` |
| `open(path)` / `json.load` | Remove — caller passes parsed dicts |
| `boto3.client(...)` inline | Remove — adapter receives client in `__init__` |
| `subprocess.run(["git", ...])` | Move to `adapters/git.py`, pass result as parameter |
| Inline counters mutated in a loop | Replace with `summarise(results)` post-loop |
| `exit 0` / `exit 1` in bash | Replace with return-value inspection in CLI command |

The core module must be testable without Docker, AWS credentials, or filesystem access.

## Anti-patterns

These indicate the migration is moving in the wrong direction — do not do any of this:

```bash
# ✘  pip install of governance deps in a workflow — only the "Install schema-gov" step installs anything
pip install boto3 check-jsonschema pyyaml

# ✘  inline Python in the workflow
python3 - <<'EOF'
import yaml; spec = yaml.safe_load(open("api/asyncapi.yaml"))
# ... new governance logic ...
EOF

# ✘  new aws CLI command added to a workflow run: block
aws glue list-schemas --registry-id "RegistryName=${REGISTRY_NAME}" ...

# ✘  new file added to scripts/ that implements governance logic
scripts/check-new-lifecycle-rule.py

# ✘  re-introducing a governance script that was already removed
scripts/check-schema-lifecycle.py    # deleted — logic now lives in `schema-gov validate`

# ✘  calling a governance script from a workflow instead of the CLI
python3 scripts/check-schema-lifecycle.py api/asyncapi.yaml
# correct (CI):
schema-gov validate --asyncapi api/asyncapi.yaml --schema-dir internal/eventschema
```

## Docker Run Reference

Local only (`make schema-*`). In GitHub Actions the CLI is pip-installed from source and called
directly — `schema-gov <command> [flags]` with the same commands/flags as below.

```yaml
env:
  SCHEMA_GOV_IMAGE: ghcr.io/bcbp-solutions-fzc-llc/platform-schemagov:0.4
```

```bash
docker run --rm \
  -v "${{ github.workspace }}":/workspace \    # repo root → /workspace
  -v "${{ runner.temp }}":/tmp \               # metric JSON files shared between steps
  -e AWS_ACCESS_KEY_ID \
  -e AWS_SECRET_ACCESS_KEY \
  -e AWS_SESSION_TOKEN \
  -e AWS_REGION="${{ vars.AWS_REGION }}" \
  -e GITHUB_ACTIONS \                          # enables ::error:: / ::warning:: annotations
  "${{ env.SCHEMA_GOV_IMAGE }}" <command> [flags]
```

| Command | Fatal on failure | AWS required |
|---|---|---|
| `validate --asyncapi F --schema-dir D` | Yes | No — omit credential env vars |
| `diff --current F --proposed F --schema-name N` | Yes | No |
| `extract --asyncapi F --schema-dir D [--check]` | Yes (`--check` mode fails on drift) | No |
| `changelog --asyncapi F ...` | Yes | No |
| `usage-check --source prometheus --prometheus-url URL ...` | No (always exits 0) | No |
| `usage-check --source disabled` | No (always exits 0) | No |
| `enforce-lifecycle --usage-file F --asyncapi F` | Yes | No |
| `register --registry R --schema-dir D` | Yes | Yes |
| `prune --registry R --env E --output F` | No (dry-run orphan detection) | Yes |
| `metrics --registry R --env E ...` | No (always exits 0) | Yes |

`usage-check` source selection: set `PROMETHEUS_URL` variable to use Prometheus (no AWS
credentials needed); leave it unset to use `--source disabled` (lifecycle enforcement is
skipped). CloudWatch (`--source cloudwatch --namespace NS ...`) is a supported `schema-gov` flag
but is deliberately not wired into this repo's workflow — CloudWatch usage metrics and the
`USAGE_METRIC_NAMESPACE` variable were dropped in favor of Prometheus-only.

The image is built and published from `platform-schemagov` CI. Pin to a digest for production
stability; use `:latest` for development.
