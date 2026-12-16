# User Profile Service — Low-Level Design

## Tender Management SaaS Platform — IAM Subsystem

| Field | Value |
|---|---|
| Document Type | Low-Level Design (LLD) |
| Service | User Profile Service (`iam-user-profile`) |
| Parent design | IAM High-Level Design v1.39 (Approved for LLD) |
| Subsystem | Identity & Access Management |
| Version | 0.78 (2026-12-10 — tender-departure and notification-api admitted to notification-context (#20)) |
| Date | October 2026 |
| Status | Draft for review |
| Audience | Platform engineering, security, SRE |
| Owner database | RDS PostgreSQL `user_profile` |
| Revision | 0.78 (2026-12-10): **`tender-departure` and `notification-api` admitted to `POST /api/v1/internal/users:notification-context` (#20).** (1) **Helm:** NetworkPolicy ingress rule added for pod `app.kubernetes.io/name: tender-departure` in namespace `tender-app` — the departure-export notify flow resolves the Tenant Owner's email via #20 (I-22, §16.4, §19.6). Mirrors the existing `tender-service` pattern on the same namespace and route. (2) **Comment-only:** `notification-api` documented as a third admitted `notification-system` caller in `pkg/requestctx/principals.go` and `internal/adapter/inbound/http/middleware.go`; network admission was already present in `networkPolicy.internalCallers` (NA-OQ-1 resolved). Route #20 caller list updated. No code, schema, event, or metric change. |
| Revision | 0.77 (2026-12-05): **Notification presents `notification-system`, not `iam-system`.** Decision on Notification's request (reply §5): least privilege (a misconfigured mesh or NetworkPolicy cannot let Notification reach any IAM internal route) and attribution (audit separates Notification's reads from IAM's). Same pattern as `llm-system`: `x-user-id` and/or `x-tenant-roles: notification-system`; the GUC bridge maps the id to the sentinel `00000000-0000-0000-0000-0000000000e1`; `RequireInternalCaller` holds the principal (by id or role, so extra roles never widen it) to `notificationSystemAllowedRoutes` = `POST /api/v1/internal/users:notification-context` (#20) only, `403` everywhere else, and `RejectNotificationSystemPrincipal` refuses it on the user-facing routes. #20 admits `notification-system` and `iam-system`; `llm-system` stays refused. `iam-system` keeps access to the whole internal group. Network admission is unchanged (`networkPolicy.internalCallers`). Role is not a metric label, so no cardinality change. |
| Revision | 0.76 (2026-11-29): **LLM Workers admitted to `GET /api/v1/internal/users/:id/llm-context` (#13) and to nothing else.** The `llm-workers` Temporal workers (namespace `llm-workers`, ServiceAccount `llm-workers`, pod label `app.kubernetes.io/name: llm-workers`, six Deployments) have no user request, so before each section they read the principal's llm-context for prompt layer 3 as the **`llm-system`** principal: `x-user-id: llm-system`, `x-tenant-roles: llm-system`, `x-tenant-id: <target tenant>` (cross-repo names, the same principal Org & Membership admits to I-8). (1) **App layer:** `GUCBridgeMiddleware` bridges `x-user-id: llm-system` to the sentinel `00000000-0000-0000-0000-0000000000d1` (`requestctx.LLMSystemUUID`; any other non-UUID id except `iam-system` is still `401`); `RequireInternalCaller` replaces `RequireSystemRole` on the internal group and admits `llm-system` only on `llmSystemAllowedRoutes` (`GET /api/v1/internal/users/:id/llm-context`), `iam-system` on every internal route as before; `RejectLLMSystemPrincipal` refuses `llm-system` on the user-facing `/users` routes and `/users:batch` (`403`). The principal is recognised by user id **or** role, so adding `iam-system` or `tenant_admin` never widens it. The handler re-checks `iam-system` **or** `llm-system`. The subject of #13 is always the path `:id` (it already was — `x-user-id` is never the subject), so `llm-system` is never treated as a user. Response shape unchanged (`credentials` is still returned; keeping it out of a prompt is the caller's job, HLD). (2) **Helm:** new `llmWorkersCaller` block (base `enabled: false`; `true` in the new per-environment files `deploy/helm/values-dev.yaml`, `values-staging.yaml` and `values-prod.yaml`, matching Org & Membership and Tender ACL. The staging/prod files set `APP_ENV`, log level and sampling and leave the render-required `GLUE_REGISTRY_NAME`, `RAG_SERVICE_URL`, `SQS_QUEUE_URL`, `DELEGATION_EVENTS_QUEUE_URL` and `PROMETHEUS_PUSHGATEWAY_URL` to be filled in; release.yml uses one when `HELM_VALUES_FILE` names it) renders a NetworkPolicy peer: `namespaceSelector` `kubernetes.io/metadata.name: llm-workers` AND `podSelector` `app.kubernetes.io/name: llm-workers`, API port only; the render fails on an empty selector. The chart has **no Istio AuthorizationPolicy**, so the NetworkPolicy is the only network gate (L4, no path/method limit) and the app-layer allow-list is what limits the workers to #13. (3) **Chart fix:** the `rag-generation` and `tender-service` `networkPolicy.internalCallers` entries added in #73 sat at the wrong indent, which made `values.yaml` unparseable (`helm lint`/`helm template` failed on `main`); they are now list items under `internalCallers`. Swagger: #13 description, `403` text (`iam-system or llm-system`) and a `503` response. §5.2, §5.3 #13, §10.2, §12 Helm table and §13 NetworkPolicy updated. |
| Revision | 0.75 (2026-11-26): **Delegate wire name is `delegate_user_id` only.** iam-delegation main (`7034688`, PR #37) now sends `delegate_user_id` on #18 (PUT body), #19 (DELETE query) and `DelegationEnded`, so the temporary alias is removed: in the #5/#18 PUT body the old name is an unknown field (`400 VALIDATION_FAILED`, strict binding); on #19 it is no longer read (an unknown query parameter is ignored → unconditional clear); the `DelegationEnded` consumer reads only `delegate_user_id` (no fallback, no conflict warning). Unchanged: without `delegate_user_id` the clear is unconditional; a non-UUID value is `400 INVALID_ID` on #19 and dead-lettered (`consumed_schema_violation`) on the consumer; the `up:user` cache JSON key and migrations 000001/000002. No contract field became required (§5.4 #18/#19, §5.5, §7.1, §8.6, §14). |
| Revision | 0.74 (2026-11-23): **Docs aligned with the code (no behaviour change in this revision).** §5.5/§17: validation runs in two layers — binding `400 VALIDATION_FAILED` (platform type) and service rules `422 VALIDATION_FAILED`; `INVALID_TIMEZONE`/`INVALID_LOCALE`/`INVALID_VERSION` are defined but never returned; `503 DEPENDENCY_UNAVAILABLE` now also covers a refused DB connection, with the known stale-pooled-connection `500` limitation; OOO cap 180 days is hard-coded. §4.2: override flags are set implicitly only for federated users. §5.4 #18/#19, §8.6, §14: `delegate_user_id` primary, `delegate_id` accepted alias; conditional clear semantics. §8.8.16: `status:""` = not provided. §9.1a: lock losers re-read up to 5 times, 100 ms apart. §12 env table: empty `SQS_QUEUE_URL` / `DELEGATION_EVENTS_QUEUE_URL` wording corrected — consumer not started, no idle log. §4.2/§7.1/§8/§14: `user_availability.delegate_id` renamed to `delegate_user_id` (migration `000002`); Go names `DelegateUserID`; the DelegationEnded consumer reads `delegate_user_id` with `delegate_id` fallback; `delegate_id` kept only as a deprecated HTTP alias; `up:user` cache JSON key deliberately still `DelegateID`. |
| Revision | 0.73 (2026-11-04): **Production-readiness hardening round 2; platform wiring completed; `pkg/txcontext` introduced.** (1) **`pkg/txcontext`** — new `pkg/txcontext` package carries the active `pgcommon.Tx` in context via `WithTx`/`TxFromContext`. Removes `pgx/v5` from `internal/core/port/tx_runner.go` (architecture violation: `port` must not import vendor packages per `.go-arch-lint.yml`). Both the postgres adapter and the eventbus adapter import `pkg/txcontext` to coordinate the same transaction without depending on each other (`adapters_outbound` members may not depend on each other). `txcontext` added to both `adapters_outbound` and `adapters_inbound` allowlists in `go-arch-lint`. (2) **Platform library wiring audited end-to-end** — all logs/metrics/traces confirmed through `platform-gincommon/v2` exclusively (removed `otel.Tracer()` global calls; metric types changed from `*prometheus.CounterVec` to `*gincommon.CounterVec`); all DB operations through `platform-pgcommon/v2` exclusively (all repository files now use `pgcommon.Tx`/`pgcommon.TxOptions`/`pgcommon.ErrNoRows` type aliases; no direct `pgx/v5` import in adapters); all events/outbox/dedup through `platform-events/v2` exclusively. (3) **`bindJSONStrict` on signature endpoints** — `PresignSignature` and `ConfirmSignature` now use `bindJSONStrict` (consistent with all other write endpoints); unknown request body fields return `400`. Owner-only design intent documented: presign/confirm restricted to self (presigned URL is a bearer credential), delete allowed for admins. (4) **Startup validation** — `CACHE_TTL_SECONDS` must be 60–3600 (panics otherwise); `AWS_REGION` must start with a known geo prefix; `PROCESSED_EVENTS_TTL_DAYS`, `OUTBOX_RETENTION_DAYS`, `SQS_DRAIN_TIMEOUT`, `RAG_MODELS_CACHE_TTL` log `Warn` on parse failure instead of silently ignoring. (5) **Consumer shutdown outer timeout** — `consumersStopped.Wait()` wrapped with `time.After(SQS_DRAIN_TIMEOUT + 2s)` so a deadlocked handler cannot block pod shutdown indefinitely. (6) **LLM context nil credentials** — `user.Credentials == nil` defaults to `map[string]string{}` before constructing the LLM context, ensuring JSON response has `"Credentials":{}` not `null`. (7) **Dependencies** — `platform-gincommon/v2` v2.1.0 → **v2.3.0**; `jackc/pgx/v5` v5.11.0 → v5.12.0; AWS SDK and all direct deps updated to latest minor/patch. govulncheck: 0 reachable vulnerabilities. (8) **9 new tests** — 3 unit (presign unknown field, CACHE_TTL_SECONDS bounds, nil credentials), 2 env (AWS_REGION validation), 1 postgres (inbox handler error ≠ dedup write), 2 integration (concurrent CAS → exactly one winner; OOO sweep → exactly one outbox row). No API, event-schema, or database schema change. §3.1 (library pins updated), §3.3.1 (pgcommon type aliases noted), §4.4 (`pgcommon.TxOptions`/`pgcommon.Tx` in code examples), §12 (`CACHE_TTL_SECONDS` and `AWS_REGION` rows updated). |
| Revision | 0.72 (2026-10-21): **RFC 9457 leftovers.** (1) **Docs surface behind the library:** `/swagger/*`, `/asyncapi`, `/asyncapi.yaml` were registered before any middleware and answered a bad/missing `DOCS_AUTH_TOKEN` with `{"code":"unauthorized","message":…}` and a token-less prod deployment with `{"code":"not_found",…}`; they now sit behind `ObservabilityMiddlewares` and use `gincommon.AbortWithProblem` (`401 UNAUTHORIZED` / `404 NOT_FOUND` problems with `traceId`). (2) **Request timeout moved inside observability:** the outermost `gincommon.TimeoutMiddleware(30s)` is replaced by `Config.RequestTimeout` (innermost, the platform-gincommon v2 order), so the timeout `503` problem is rendered with the problem middleware's settings and recorded as `503`, not `200`. (3) **Swagger `ProblemDetails`** is now `type ProblemDetails = problem.Problem`; the hand-written `ProblemDetails`/`FieldValidationError` structs are removed and `docs/swagger/` regenerated. (4) **Audit:** no other non-library error write remains (all handlers use `handleError`/`abortWithDomainError`/`abortBindingError`/`abortValidationErrors` → `gincommon.AbortWithProblem`; bind errors go through `gincommon.BindingError`; 404/405 for unregistered routes come from the global error handler; no outbound IAM HTTP client). User Profile emits **no** top-level `"error"` field in any error body — only the platform `problem.Problem` fields; `/readyz` `503` keeps its probe status document, as in the sibling services. No API, event-schema or database change. |
| Revision | 0.71 (2026-10-17): **platform-gincommon v1→v2 migration; RFC 9457 Problem Details adoption; indirect dep updates; LLD §16 B4 and §17 corrected.** (1) **platform-gincommon** v1.6.0 (`platform-gincommon`) → **v2.0.0** (`platform-gincommon/v2` — new module path); import paths updated across all 15 affected Go files. (2) **platform-pgcommon/v2** v2.0.1 → **v2.0.2** (patch; no API change). (3) **RFC 9457 Problem Details adoption:** all HTTP error responses now emit `Content-Type: application/problem+json`; removed `ErrorResponse`/`ValidationError` structs, `newErrorResponse()`, `domainErrorStatus()`, `errorLogFields()`, `NormalizeAuthErrors()`/`bufferedWriter`, `safeBindErrMessage()`, `respondValidationErrors()`; added `internal/adapter/inbound/http/problem_types.go` (34 domain `problem.Type` values via `MustType`, `domainErrorToProblem`), `swagger_problem.go` (Swaggo doc types `ProblemDetails`/`FieldValidationError`), package helpers `abortWithDomainError`, `abortForbidden`, `abortBindingError`, `abortValidationErrors`; `handleError(c, err)` simplified to 3-path function; all `errorCode` values are now UPPER_SNAKE_CASE. Swagger regenerated. (4) **Indirect dep updates** (`golang.org/x/crypto` v0.57→v0.58, `x/net` v0.60→v0.61, `x/sys` v0.48→v0.49, `x/text` v0.42→v0.43, `x/tools` v0.49→v0.52, `x/arch` v0.30→v0.32, `x/sync` v0.23→v0.24, `x/mod` v0.41→v0.42; OTel exporters v1.46→v1.47; `otelhttp` v0.71→v0.72; various linting tools). govulncheck: 0 reachable vulnerabilities. (5) **§16 B4 corrected:** the prior resolution wrongly stated that the RAG & Generation Service resolves `tenants.default_locale` via Org & Membership; there is no tenant-level language input — correspondence language comes from the Tender document. §5.4 (13) code comment and prose updated. (6) **§17 rewritten** to reflect RFC 9457 format and UPPER_SNAKE_CASE `errorCode` values; taxonomy table updated with all domain codes. (7) **§3.3.1 gincommon description updated** for v2.0.0 additions (`PropagateIdentityHeaders`, `AbortWithProblem`, `BindingError`, `pkg/problem`). (8) **Documentation aligned:** README.md §2, §10; ARCHITECTURE.md mermaid diagrams; CLAUDE.md library pins; CHANGELOG.md Unreleased entry. No API, event-schema, or database schema change. |
| Revision | 0.70 (2026-10-07): **Production-readiness hardening — all gaps from four-pass audit resolved.** (1) **Panic recovery:** `goroutineRecover(name, log)` helper deferred in all 11 background goroutines (outbox runner, OOO sweep, maintenance sweep, RLS/provisional/signature-erasure exporters, both SQS consumers, model fetcher, HTTP server, metrics server). OOO sweep tick body additionally wrapped in per-tick closure recovery so one bad DB call does not kill the sweep loop. (2) **Idempotency-Key required on provision:** blank/absent header now returns `400 invalid_idempotency_key` instead of silently disabling the Valkey atomic lock; Swagger annotation updated to `required: true`; 400/415 responses added to all write-endpoint annotations; Swagger regenerated (`make swag`). (3) **Outbox runner health in /readyz:** `outboxRunnerHealthy atomic.Bool` tracks liveness; flips false on unexpected exit (non-context-cancelled); `/readyz` Outbox pinger fails if false. (4) **Cache observability:** `port.CacheObserver` interface added; `valkey.Cache.WithObserver()` + `keyOp()` added; `CacheHits{operation}` and `CacheMisses{operation}` Tier 3 counters registered in `metrics/business.go`; `cacheObs{}` in `cmd/server/main.go` implements the interface (compile-time assertion); `PoolSize=20` made explicit. (5) **S3 and Glue OTel spans:** PresignPut, PresignGet, ComputeHash, DeleteAllVersions each start a child span under `iam-user-profile/s3`; Glue `fetchVersionID` spans under `iam-user-profile/glue`. (6) **Structured success logs:** `contextLogger` gained `Info` method; provision/soft-delete/scrub-tenant log at Info on success; partial scrub logs at Warn. (7) **`delegation_ended.json` schema:** removed `delegate_id` from required array (backward-compatible with older producers; consumer already handles its absence). (8) **Notification preferences:** `PutNotifPrefsRequest.Preferences` binding changed from `min=1` to `min=0`; empty array now clears all preferences; test updated. (9) **Alert:** `IAMUserProfileQueueDepthHigh` added (`platform_queue_depth > 100` for 5m, requires `SQS_QUEUE_DEPTH_INTERVAL`; Helm default `60s`). Runbook entry added. (10) **AsyncAPI:** producer-side per-user ordering key `"user/<tenant_id>/<user_id>"` documented. (11) **Helm env vars:** added `CACHE_TTL_SECONDS`, `FALLBACK_LLM_MODELS`, `RAG_MODELS_CACHE_TTL`; documented `PROCESSED_EVENTS_TTL_DAYS ≥ SQS MessageRetentionPeriod` invariant; `SQS_QUEUE_DEPTH_INTERVAL` annotated as required for queue-depth alert. (12) **`OutboxPublisher` moved** from `internal/adapter/outbound/postgres/` to `test/fixtures/` — production code can no longer accidentally bypass `ValidatingCodec`. (13) **Dependencies:** 13 direct deps bumped to latest minor/patch; `govulncheck` clean (0 reachable vulnerabilities). (14) **Documentation:** CLAUDE.md, README.md, ARCHITECTURE.md updated; CHANGELOG.md Unreleased section added; Swagger, AsyncAPI, LLD aligned with current implementation. |
| Revision | 0.70 (2026-10-15): **Dependency updates; delegation-cascade-q cutover complete; SNS topic renamed to iam.user.events; AsyncAPI receiveAuthZEnrichment description corrected.** (1) `platform-pgcommon/v2` v2.0.0 → v2.0.1; `aws-sdk-go-v2` v1.47.1 → v1.47.3 (all aws sub-packages updated in lock-step); `prometheus/client_golang` v1.24.1 → v1.25.0; `smithy-go` v1.28.4 → v1.28.5. govulncheck: 0 vulnerabilities in production packages. Build, vet, lint pass. (2) delegation-cascade-q SNS filter narrowed from `[UserUpdated, UserStatusChanged]` to `[UserStatusChanged]` only — cutover complete (DLG-AL-GAP-003). (3) SNS topic renamed `iam-user-events` → `iam.user.events` across all non-infra files (UP-AL-GAP-006). (4) `receiveAuthZEnrichment` UserAvailabilityChanged description corrected: AE does not store OOO/delegate state; it evicts ae:ctx and lets Check() rebuild from I-8 (UP-AE-GAP-005). No API, event-schema, or runtime behaviour change. |
| Revision | 0.69 (2026-10-07): **`platform-events/v2` v2.0.0 → v2.1.0; consumer retry backoff enabled.** v2.1.0 adds `events.WithRetryBackoff(base, max)` (env `SQS_RETRY_BACKOFF` / `SQS_MAX_RETRY_BACKOFF`, wired by `config.SQSConsumerOptions`, which `newSQSConsumer` already uses — no code change). Before, a message that failed (a Postgres or downstream outage during a TenantOffboarded scrub or DelegationEnded clear) reappeared after the fixed 30 s visibility timeout and was dead-lettered on its 4th delivery about 2 minutes later, though it would have succeeded once the dependency recovered. Helm now sets 60s / 15m: retries at ~1m, 2m, 4m (+ ≤10% jitter) before the DLQ forward. Uses `sqs:ChangeMessageVisibility`, already granted on the source queues (IAM `ConsumeInboundQueues`); each call is timed in `platform_dependency_request_seconds{dependency="sqs",operation="change_message_visibility"}`. Not applied when the drain timeout cancelled the handler. Local dev: 5s / 1m. |
| Revision | 0.68 (2026-10-07): **Documentation aligned with the code as built.** The current-state sections are corrected to describe revs 0.61–0.67 as implemented; the revision rows above are unchanged. Each claim was checked against the code. **§3:** package tree — `port/event_publisher.go` and `tx_runner.go` carry the ctx accessors (there is no `event_publisher_context.go`), and `eventschema` holds five published schemas (`user_status_changed.json`) plus two consumed ones (`delegation_ended.json`); `scripts/rls-check.sh`. **§4:** `users` DDL gains `signature_erasure_requested_at` and the as-built column defaults/CHECK name; `user_availability_ooo_activation_idx` added; `cardinality` CHECKs and `user_emails_pkey`; ER `processed_events.event_id` is uuid. §4.3 `log_rls_violation`/`rls_check_tenant` use `search_path = public, pg_temp` (and `app_tenant_id` uses `pg_catalog`), redact `query_text`, `log_rls_violation`'s EXECUTE is revoked from PUBLIC and `user_profile_app`, and the RLS-log prune gives unexported rows 7 days' grace. §4.4: the system pool needs BYPASSRLS **and** UPDATE (`admin_readonly` is not valid); `checkPoolRoles`; the role split in `init-db.sql`. §4.5: `users_track_signature_erasure` trigger. **§5:** new endpoint #19 `DELETE /internal/users/:id/availability/delegate[?delegate_id=]`; `networkPolicy.internalCallers` replaces the old caller list; the batch response is the full `UserResponse` without availability, with phone per `canSeePhone`, plus `pagination`; (15) rewritten for `Insert` vs. `LockLive` enrichment, the as-built `Upsert` (no `status`), `tenant_mismatch` and `idempotency_key_reuse`; presign `expires_in`/TTL come from `S3_PRESIGN_EXPIRY_SECONDS`; §5.5 adds 400/409/413/415/422 cases. **§6:** cache-operation table (`Fill`, `Refresh`, `Invalidate` with a 60 s tombstone, `Delete`), batch `MGET`-error fallback, `up:user` with and without availability. **§7:** schema-gov v0.4.0 installed from source; `UserStatusChanged` in the Glue layout; Glue registry name from `GLUE_REGISTRY_NAME`; enqueue-time JSON only; `EnqueueOrdered`; fan-out table and filters incl. `delegation-cascade-q` = `[UserUpdated, UserStatusChanged]` during the cutover. **§8:** flows and diagrams 8.1, 8.3, 8.5–8.7a, 8.8.1–8.8.18 now show `Insert`, `LockLive`, `UserStatusChanged`, `Fill`/`Refresh`/`Invalidate`, future-window rules (`ooo_window_conflict`, complete windows, expired ooo = available), the as-built sweep SQL (sysPool, `note = ''`, half windows cleared), and #19. §9.1a: the stub uses `Insert`. **§9.3/§10/§11:** Glue resolved once at startup; Valkey fallbacks; exact signature key; presign fixed-window limiter with per-replica fallback; iam-system batch keying; reconciler random order and `signature_erasure_requested_at`; `UnknownEventAcknowledged` label cap; `max_over_time` and summed-spike alerts; Pushgateway URL required. **§12/§13:** sslmode, queue and Pushgateway requirements, render guard, replica env only on the CronJob, `internalCallers`, reconciler NetworkPolicy and selector labels, IAM v1.4 statements, Glue actions, RPS HPA opt-in, `TEST_INTERNAL_PKGS`, no `-X`, digest/`.docker-digests` check, local stack (`make rls-check`, `make docker-reset`, `FLOCI_INIT_HOOKS_TIMEOUT_SECONDS=180`). **§14:** rate-limit, cache, signature, offboarding, event, contract and security rows, plus new concurrency and internal-API rows. **§16:** C2 annotated. |
| Revision | 0.67 (2026-10-07): **Migrations consolidated back to one file.** The service has never been deployed, so `000002_ooo_activation_sweep_index`, `000003_rls_violation_export_claim` and `000004_erasure_requested_at_and_definer_hardening` are folded into `000001_schema.up.sql`/`.down.sql` and deleted: `user_availability_ooo_activation_idx` (now a plain `CREATE INDEX` — the table is new), `rls_violation_log.exported_at` + `rls_violation_log_unexported_idx` (no backfill needed), `users.signature_erasure_requested_at` + `track_signature_erasure()`/`users_track_signature_erasure`, `search_path = public, pg_temp` on `log_rls_violation`/`rls_check_tenant`, and the EXECUTE revoke on `log_rls_violation`. Verified up → down → up on Postgres 17. Revision rows 0.43, 0.64 and 0.66 describe the files as they were added. A local database that applied any of the deleted files needs `make docker-reset`. |
| Revision | 0.66 (2026-10-07): **Second production-readiness review — verified findings fixed.** (1) **Provisioning integrity:** the lazy self-provision stub now uses `UserRepository.Insert` (ON CONFLICT DO NOTHING) — it used to upsert placeholder identity over a user the Keycloak webhook had just provisioned, reset availability/preferences and emit a second `UserProvisioned`; `Upsert`'s conflict branch no longer writes `status` (a late webhook re-enabled disabled users with no event); `Provision` inserts a new user (only the inserter emits `UserProvisioned`) and enriches an existing stub under `LockLive` + an in-tx re-read, so a concurrent soft-delete is not undone and the email trigger cannot write PII back. (2) **`UserRepository.LockLive`** (`FOR NO KEY UPDATE` / `FOR SHARE` on the live users row) now serialises per-user writes: `SetAvailability`, delegate-pointer clears, `UpdateLLMPrefs` (now read-merge-write inside the tx — concurrent PATCHes lost fields) and `ReplaceNotifPrefs` (`PreferencesService.WithUserLock`, wired in `cmd/server`); this also stops child-row re-creation after a GDPR delete, a just-disabled delegate being set (the delegate is locked `FOR SHARE` and must be active), and gives cross-table per-user event order; `SoftDelete` takes `previous_status` from the locked row. (3) **Availability:** a future window kept with a non-ooo status must be complete; `ActivatePendingOOOAtomic` clears a half window instead of violating `chk_ooo_window` (one such row stalled the sweep for every tenant); scheduling a future window while an absence is in progress extends it when overlapping and returns 409 `ooo_window_conflict` when separate (it used to keep the user ooo through the gap). (4) **Cache:** a batch `MGET` error reads all ids from Postgres (it reported every user missing); new `Cache.Refresh` (replace unless tombstoned, Lua) lets `GetUser`/`GetAvailability` upgrade the batch path's availability-less entry, which `Fill` (SETNX) could never replace; tombstone TTL 15 s → 60 s. (5) **Migration 000004:** `users.signature_erasure_requested_at` stamped by trigger and used by the stale-erasure gauge (`updated_at` was reset by any profile write); `SECURITY DEFINER` functions get `search_path = public, pg_temp`; EXECUTE on `log_rls_violation` revoked from PUBLIC and the app role. The reconciler lists pending rows in random order (permanent failures starved the rest); the RLS prune keeps unexported rows 7 more days. (6) **Startup/ops:** prod/staging require `sslmode` require/verify-* on every Postgres DSN and `SQS_QUEUE_URL` / `DELEGATION_EVENTS_QUEUE_URL`; the system-pool role must hold UPDATE (`admin_readonly`, previously documented as valid, is NOLOGIN and read-only); the reconciler requires `PROMETHEUS_PUSHGATEWAY_URL`; `S3_PRESIGN_EXPIRY_SECONDS` bounded 30–900 and reported truthfully. (7) **Internal API:** body/header tenant mismatch → 400 `tenant_mismatch`; Idempotency-Key reuse with a different body → 422 `idempotency_key_reuse`; `DELETE …/availability/delegate?delegate_id=` makes the clear conditional. Presign rate limit falls back to a per-replica counter during a Valkey outage; iam-system batch callers are keyed by client address; `UnknownEventAcknowledged`'s `event_type` label is capped. (8) **Deploy:** NetworkPolicy `internalCallers` allow-list replaces `podSelector: {}`; IAM v1.4 (`SendMessage` on DLQs only); RPS HPA metric opt-in; reconciler pods no longer match the Deployment's selectors; prod render guard requires the queue/Pushgateway URLs; erasure-failing alert uses `max_over_time`; `delegation-cascade-q` filter is `[UserUpdated, UserStatusChanged]` for the cutover. (9) **CI:** `TEST_INTERNAL_PKGS` is now `./internal/... ./cmd/...` — the consumer, metrics and cmd white-box tests had never run. |
| Revision | 0.65 (2026-10-06): **New published event `UserStatusChanged {user_id, previous_status, new_status}`; `delegation-cascade-q` moves from `UserUpdated` to it (§7.4, §8.7, §8.8.15, §8.8.16).** Ported from branch `feat/user-status-changed-event`. That branch emitted the event only from `PatchIdentity`, its AsyncAPI referenced an envelope/payload schema it never defined, and its e2e fixture still subscribed the cascade queue to `UserUpdated`. Gaps closed here: (1) **soft-delete emits it too** (`previous_status → deleted`, alongside `UserDeleted`, including each user of a `TenantOffboarded` scrub), so every status transition produces exactly one `UserStatusChanged` in the same transaction; (2) **provisioning never changes status** — enriching a provisional stub used to upsert `status = active` over it, so a Keycloak disable that overtook the create webhook was silently undone with no event; `Provision` now keeps the stub's status; (3) the AsyncAPI gains `UserStatusChangedEnvelope`/`UserStatusChangedPayload`, the message on the `iamUserEvents`/`auditLogQueue` channels and their operations, and "five event types" wording; `internal/eventschema/user_status_changed.json` is derived from it by `schema-gov extract` and is byte-identical to iam-delegation's consumed copy; (4) the test Glue fixture registers the new schema, with a unit test that keeps it in step with `eventschema.ByEventType`. Ordering: both events share the per-user ordering key, so `UserUpdated`/`UserDeleted` and `UserStatusChanged` publish in enqueue order. **Deploy order:** register the `UserStatusChanged` schema in Glue first (pods refuse to start while any embedded schema is unregistered), and deploy iam-delegation's `feat/user-status-changed-cascade` consumer before switching the `delegation-cascade-q` SNS filter to `UserStatusChanged` — until then the disabled-delegate cascade receives nothing. Tests: EVT-25…31 in `test/unit/events`, and `TestE2E_SNSFilterPolicies_QueueRouting` now asserts `delegation-cascade-q` receives exactly `active->disabled` and `disabled->deleted` and no profile edits. |
| Revision | 0.64 (2026-10-06): **RLS violation export counts each row exactly once across replicas (§4.3, §11.2).** Every replica ran `runRLSViolationExporter`, and each one counted "rows with `occurred_at` in the last 5 minutes". So every pod reported the same rows, and `sum(iam_rls_violations_total)` over pods came out as true count × replicas. Ticker drift could also skip or repeat rows at the window edges. Migration `000003_rls_violation_export_claim` adds a nullable `exported_at` column (pre-existing rows are backfilled as exported, so the first run does not replay them as a spike) and a partial index over unexported ids. `MaintenanceSweeper.ClaimRLSViolations` replaces `RLSViolationCounts`. It runs `UPDATE … SET exported_at = now()` over a `FOR UPDATE SKIP LOCKED` subselect, in batches of 5000, and returns the claimed counts by type — so concurrent replicas split the rows between them. It prefers the sysPool; the app pool fallback needs `UPDATE` on the table. The exporter now runs every minute rather than every 5 minutes, so the `[5m]` alert windows see violations promptly. Delivery is at-most-once: a pod that dies between the claim commit and the counter `Add` loses that batch from the counter, but the rows stay in the table. Expand-only: older binaries ignore the column. Tests: `TestMaintenanceSweeper_ClaimRLSViolations*` (exactly-once, batch draining, 4 concurrent replicas over 400 rows). |
| Revision | 0.63 (2026-10-06): **Cache invalidation is now a tombstone, and back-fills are `SET NX` (§6.2–§6.4).** Invalidation was a plain `DEL`, so a read that loaded a row before a write committed could back-fill its pre-write snapshot after the write's post-commit `DEL`. That stale entry was then served for a full TTL — after a GDPR soft-delete, `GET /users/:id` kept returning the erased profile for up to ~5 minutes. `port.Cache` gained `Invalidate` (overwrite each key with a 15 s tombstone; reads treat it as a miss) and `Fill` (`SET NX`: skipped when a value or tombstone exists). Every read-through back-fill uses `Fill` and every post-commit invalidation uses `Invalidate`. `Delete` remains only for evicting a corrupt entry and releasing locks. Trade-off: a just-written key is uncacheable for 15 s. Regression tests: `TestGetUser_FillAfterConcurrentDelete_DoesNotCacheStaleUser` (unit) and `test/integration/valkey_cache_test.go` (real Valkey). |
| Revision | 0.62 (2026-10-06): **Least-privilege IAM role for the signature-erasure reconciler (§13, policy v1.3).** The CronJob shared the API server's ServiceAccount and IRSA role, so the serving pods held `s3:DeleteObjectVersion`/`s3:ListBucketVersions` on both buckets and the reconciler held SNS/SQS/Glue/KMS it never uses. Now each binary has its own role with only what it calls: the reconciler `iam-user-profile-reconciler` (`deploy/iam/reconciler-policy.json` — version list/delete on the primary and the tag-conditioned replica bucket, logs), its own ServiceAccount (`signatureErasure.serviceAccount`); the server `deploy/iam/policy.json` without any delete, version-listing or replica statement, plus `s3:GetObjectVersion` for the version-pinned presigned GET. The server no longer wires the replica bucket (it never erases); the Deployment no longer gets `S3_REPLICA_*`. `policy.tf.example` creates both roles; `deploy/iam/README.md` gives the rollout order (reconciler role first, then the reduced server policy). |
| Revision | 0.61 (2026-10-06): **Row-level security exercised locally; app role checked at startup.** docker-compose made the app role (`user_profile_app`) the Postgres superuser (`POSTGRES_USER`), so locally RLS never applied (superusers ignore it even with FORCE) and migrations relied on it. Now: `POSTGRES_USER` is a separate bootstrap superuser used only by `scripts/init-db.sql`, which creates `user_profile_migrator` (migrations, schema owner, BYPASSRLS system pool) and `user_profile_app` (`NOSUPERUSER NOBYPASSRLS`) with `ALTER DEFAULT PRIVILEGES FOR ROLE user_profile_migrator` grants; `MIGRATION_DATABASE_URL` runs as the migrator. `cmd/server` refuses to start if the app pool's role bypasses RLS (any environment) or, outside dev, if the system pool's cannot (`checkPoolRoles` / `pgadapter.PoolRolePosture`); the reconciler checks its system pool. `make rls-check` proves enforcement on the local stack (no GUC → 0 rows; tenant A cannot read, update or insert tenant B's rows); `make docker-reset` re-initialises an old volume. Verified against a fresh container and against the old superuser setup (startup refused). |
| Revision | 0.60 (2026-10-06): **Gateway identity-header control recorded as an accepted infrastructure dependency (§10.2).** The shared Envoy Gateway strips client-supplied `x-user-id` / `x-tenant-id` / `x-tenant-roles` and sets them from validated JWT claims; this service keeps trusting the headers (no JWT parsing) and keeps its own defence in depth for internal routes (no HTTPRoute backend for `/api/v1/internal`, `iam-system` role check on every internal route). No code change. Also corrected the ARCHITECTURE.md threat-model row that claimed this service extracts identity from validated JWT claims. |
| Revision | 0.59 (2026-10-05): **Production-readiness fixes (verified review findings).** (1) **Optimistic locking always on** — `UserRepository.Update` compare-and-swaps on the caller's `expected_version`, else on the snapshot's own `record_version` (§9.1); `UpdateUser`, `PatchIdentity`, signature confirm and delete re-read and re-apply on a conflict when no version was pinned (`retryOnVersionConflict`, 3 attempts) and return 409 when one was; a stale `expected_version` fails even on a no-op PATCH. A profile PATCH can no longer re-enable a just-disabled user or undo a signature-erasure request; of two concurrent IdP webhooks the older is skipped. (2) **Signatures** — confirm accepts only `domain.SignatureObjectKey(tenant, user)` (exact key, not a tenant prefix); presign and confirm return **409 `signature_erasure_pending`** while the previous signature is being erased; `ClearSignatureErasurePending(tenant, user, erasedKey)` clears only a row still pending on the erased key; per-version `DeleteObjects` errors fail the erasure (§8.7). (3) **Availability/delegation** — a non-`ooo` PUT drops an already-started OOO window (future windows kept); `ClearDelegatePointer(…, endedDelegate)` clears only while the pointer still names the ended delegation's `delegate_id`, CAS, no write when empty or the user is deleted; the activation event carries the full window/delegate/note; a DB failure in delegate lookup is 503, not 422. (4) **Soft-deleted users** — profile/availability/preference writes are 404 (also from the cache-hit path of `GetUser`); `SoftDelete` is guarded by `deleted_at IS NULL`. (5) **Events** — `outbox.EnqueueOrdered` with key `user/<tenant>/<user>` (§7.5); `TenantOffboarded` validated (required fields, payload `tenant_id` = envelope) and permanent failures dead-lettered (`invalid_tenant_id`, `consumed_schema_violation`, `tenant_id_mismatch`) instead of acked (§7.1); enriching a provisional stub emits `UserUpdated` and no longer resets availability/LLM prefs; the recency guard is seeded in-tx and `last_idp_sync_at` is monotonic. (6) **API** — empty `PUT /llm-preferences` is a no-op 200; email/username collision → 409; `POST /users\:batch` is a literal route; the nil-UUID `iam-system` caller never self-provisions; provision `Idempotency-Key`s are tenant-scoped with their own lock namespace, released on every early return; prod docs without `DOCS_AUTH_TOKEN` are not served (constant-time compare). (7) **Operations** — `/readyz` reports cache/sysPool as `degraded` without failing (§11.4); outbox pruning loops until caught up and runs ~1–5 min after start; consumers stop in parallel; a rollback onto a newer schema continues (logged) — migrations must be expand/contract (§4.4); startup Glue lookup bounded to 20 s. (8) **Helm/release** — preStop sleep 5 s, `terminationGracePeriodSeconds` 85; topology spread replaces hard anti-affinity, `maxSurge: 1`/`maxUnavailable: 0`; `ingress.blockedPathPrefixes` (`/api/v1/internal`); identity headers out of CORS; gateway rate limit on a `BackendTrafficPolicy`; `networkPolicy.httpEgressPorts`; prod/staging render guard (`GLUE_REGISTRY_NAME`, `RAG_SERVICE_URL`); release deploy takes `HELM_EXISTING_SECRET`/`HELM_VALUES_FILE` (§12, §13). (9) **Base migration 000001 (never deployed)** — `app_tenant_id()` pins `search_path`; `rls_violation_log.query_text` redacts quoted literals. |
| Revision | 0.58 (2026-10-05): **Local OTel/logging env aligned; body sections reconciled with the as-built code.** (1) `.env-example` and docker-compose carry the full platform-gincommon block, matching `iam-org-membership`'s keys: `OTEL_EXPORTER_OTLP_ENDPOINT=none` (no collector runs locally; export off, trace/request IDs kept — gincommon v1.6.0), `OTEL_EXPORTER_OTLP_INSECURE=true`, `OTEL_TRACES_SAMPLER_RATIO=1.0`, `OTEL_PROPAGATOR_BAGGAGE=false`, `OTEL_TRACES_IGNORE_REMOTE_PARENT_SAMPLED=false`, `LOG_LEVEL=debug`, `LOG_SAMPLING=false`. (2) **Shutdown fix:** both pools now `DrainAndClose` on their own 5 s `poolDrainCtx` instead of the HTTP step's 30 s context, which had normally expired by then (pools force-closed without waiting); budget 75 s = 30 HTTP + 30 outbox + 10 SQS + 5 pool drain (§11.4, §13). (3) Body reconciliation (no behaviour change): §3 tree (wiring.go, both consumers, glueformat, docs/observability, metrics scripts), §3.1 pins, §3.2 rules, §3.3.1–3.3.3 symbol tables (registry metrics, `InitMetrics`, DLQ forwarder, `NewSQSConsumerWithClient`, pgcommon v2 timeouts/`PoolName`/`MigrationDSNFromEnv`), §4.4 migrations + new sysPool paragraph, §7.1 both subscriptions and the inbox/DLQ pipeline, §11 (metric names, exporters, 18 alerts, Pushgateway, `honorLabels`, `/readyz`), §12 rewritten as the complete env table, §13 (IRSA, IAM v1.2, shutdown sequence), §14 test rows. |
| Revision | 0.57 (2026-10-05): **Environment passed to the shared libraries, as in `iam-org-membership`.** (1) `SYSTEM_DATABASE_URL` added to Helm `envFromSecret` (it was never passed — deployed pods silently ran the §4.4 sysPool on the RLS-scoped app DSN) and required outside dev by both binaries. (2) `PG_STATEMENT_TIMEOUT`/`PG_LOCK_TIMEOUT` are platform-pgcommon's (`SET LOCAL` per transaction, holds behind PgBouncer); the local DSN-option `ApplyStatementTimeout` is removed; migrations get no timeout; 55P03 → 503. (3) `SystemPoolConfig`: `PoolName="system"`, PgBouncer `MinConns` correction. (4) `MIGRATION_DATABASE_URL` required whenever `PG_BOUNCER_MODE=true`. (5) Helm adds gincommon `LOG_*`/`OTEL_TRACES_*`/`OTEL_PROPAGATOR_BAGGAGE`, `DOCS_ENABLED`, `SQS_DRAIN_TIMEOUT=10s` (fits the 75 s grace with the sequential shutdown). (6) Removed: `GLUE_REGISTRY_ARN` (unused — IAM policy input only), `OTEL_SERVICE_NAME` (unused since `InitTracingWithConfig`), static AWS keys in Helm (IRSA). (7) AsyncAPI page reads `APP_ENV`, not `ENV`. §12 updated. |
| Revision | 0.56 (2026-10-05): **`docs/observability/` added, mirroring `iam-org-membership`; CronJob metrics pushed.** (1) `docs/observability/` — `README.md` (libraries, identity, tiers, who counts what, adding a metric, CI checks, ratification, SLOs, HPA), generated `metric-registry.md`, `migration.md`, `runbooks.md` (one entry per alert). (2) CI/`make metrics-lint` — `check-metric-naming.sh`, `metrics-registry-lint.sh`, platform-gincommon `metricslint` over a real scrape (`metricslint.sh`, inventory drift); `TestStandard_LibrariesShareRegistryCollectors` moved into `internal/adapter/outbound/metrics/` and writes the scrape. (3) Alerts (§11.2) — `runbook` annotation on every rule; `metric_status: proposed` on the two RLS alerts; new `IAMUserProfileInboundDeadLettered` (`platform_dlq_messages_total{operation="consume"}`); the flat `app-alerts.yml` gains the compliance group so both files hold the same 18 rules. (4) **Fix:** the signature-erasure CronJob was never scraped, so `iam_user_profile_signature_erasure_failed_total` never reached Prometheus and `IAMUserProfileSignatureErasureFailing` could not fire; `cmd/reconciler` now pushes to `PROMETHEUS_PUSHGATEWAY_URL` (grouping `cronjob="signature-erasure"`). No API or event-schema change. |
| Revision | 0.55 (2026-10-05): **Shared libraries at latest and incorporated through their own APIs — aligned with `iam-org-membership`'s v2 incorporation.** (1) **Pins** — `platform-gincommon` v1.4.0 → **v1.6.0** (latest); `platform-events/v2` v2.0.0 and `platform-pgcommon/v2` v2.0.0 were already latest (§3.1). (2) **Metrics through the registry** — `business.go` builds Tier 1/2 collectors with `gincommon.NewSharedCounterVec` (`platform_duplicate_messages_total`, `iam_rls_violations_total`) and Tier 3 with `gincommon.NewCounterVec`/`NewGauge` (prefix/suffix/label validation); `Register()` is a no-op until gincommon's identity is set. The hand-built `platform_messages_{received,processed,failed}_total` collectors and `handleWithMetrics`/`consumerRegistry`/`queueLabel`/`eventTypeLabel` (rev 0.53 item 1) are **removed**: registered first, they made `events.InitMetrics` return four `RegistrationWarning`s and disable platform-events' own collectors. platform-events' SQS consumer now records them per message — `queue` is the SQS queue name (e.g. `tenant-lifecycle-user-profile-q`), `reason` ∈ `handler_error\|handler_panic\|malformed\|decode_error\|dead_letter_error`. New `metrics.AddRLSViolations` maps any `violation_type` outside the registry set (`cross_tenant_access`, `missing_or_invalid_guc`, `missing_primary_email`, `other`) to `other`. `iam_user_profile_processed_events_duplicates_total` remains authoritative until the Proposed Tier 1 name is ratified (§11.2). A unit test asserts `events.InitMetrics`/`pgmetrics.InitWithIdentity` return zero warnings and the scrape passes `obsregistry.Validate`. (3) **Consumer dedup is platform-events' `inbox`** — `port.ProcessedEventsStore` and `postgres.ProcessedEventsRepository` deleted; each consumer wraps its handler in `inbox.Handler` over an `inbox.Store` per consumer name (`user_event_consumer`, `delegation_events_consumer`), with `consumer/dedup.go`'s `countingLedger` also bumping the Tier 3 duplicate counter. Same check → handle → record-after-success semantics. **Behaviour change:** a malformed/missing envelope ID is returned as an error (retried, then dead-lettered by the queue RedrivePolicy) instead of acked and dropped. The delegation consumer now inherits `LoadSQS()` settings with only `QueueURL` overridden. `processed_events.event_id` is **`uuid`** (was `text`; base migration `000001` edited in place — the service is undeployed), matching the inbox schema; supersedes §16 A9's `text` rationale (§4.2). Pruning moved to `inbox.Store.Prune` per consumer in `runMaintenanceSweep`; `MaintenanceSweeper.CleanOldRows(ctx, rlsLogTTL)` now prunes only `rls_violation_log`. (4) **Glue decode** — `glueformat.DecodeCodec` removed; consumers use `events.GlueDecodeCodec`; `internal/glueformat` keeps `PrependHeader`/`StripHeader` for the publish-side `GlueCodec` only, and `adapters_inbound` no longer depends on it. (5) **DB errors** — `wrapConnErr` classifies through `pgcommon.IsConnectionException`/`IsInsufficientResources`/`IsOperatorIntervention`/`IsQueryCanceled`/`IsSystemError`/`IsPoolClosed` (`isDBUnavailable`) instead of string-matching `SQLSTATE 57/58` and `puddle.ErrClosedPool`; mapping unchanged (57014 → 503). (6) **Tracing** — `cmd/server` and `cmd/reconciler` use `gincommon.InitTracingWithConfig` with the full identity; `OTEL_EXPORTER_OTLP_ENDPOINT=none` disables export (gincommon v1.6.0). Local `postgres/otel_tracer.go` deleted — `pgCfg.Tracer = gincommon.NewSpanTracer`, reconciler job span via `gincommon.NewTracer`. `/metrics` served by `gincommon.MetricsHandler()` (`ContinueOnError`) instead of `promhttp.HandlerFor`. (7) **Reconciler identity** — `APP_NAME` default `iam-user-profile-reconciler` → `iam-user-profile`: gincommon accepts Tier 3 names only under the service's own `iam_user_profile_` prefix; the job is distinguished by span name. Supersedes rev 0.45 item (6). (8) **Tests** — `fixtures.InitMetrics()`/`TestObservabilityConfig()` give each test binary its single gincommon identity. (9) **DLQ forwarding** — `events.NewSQSDLQPublisherWithClient` over the shared SQS client, wired into both consumers with `events.WithDLQForwarding`: platform-events forwards a malformed message, or one still failing at `SQS_MAX_RECEIVE_COUNT` (Helm/`.env-example` `4`, strictly below the queues' RedrivePolicy `maxReceiveCount` 5), to the DLQ resolved from the queue's own RedrivePolicy. `consumer.RequireDLQ` is a startup preflight per configured queue: no usable RedrivePolicy aborts startup; a transient resolution failure is logged. `SQS_QUEUE_DEPTH_INTERVAL=60s` enables `platform_queue_depth`/`platform_dlq_depth` sampling (Proposed). (10) **Deploy fixes** — `deploy/iam/policy.json`'s SQS statement now covers both inbound queues and their DLQs with `sqs:GetQueueUrl`/`sqs:SendMessage` (the delegation-ended queue was missing entirely, so the DelegationEnded consumer had no receive permission); `policy.tf.example` passes every `policy.json` placeholder (`signatures_replica_bucket` and the queue/DLQ ARNs were missing, which `templatefile` rejects); Helm `values.yaml` sets `DELEGATION_EVENTS_QUEUE_URL` (previously absent, so the consumer could never be enabled in a deployed environment), `APP_NAME: iam-user-profile`, and `serviceMonitor.honorLabels: true` (without it prometheus-operator's `service` target label overwrote the app's identity label, renaming it `exported_service`); PrometheusRule `service=` selectors use the new `iam-user-profile.metricsService` helper (= `APP_NAME`) instead of the release fullname, which diverges under `nameOverride`/`fullnameOverride`. `inbox.Store.Process` exactly-once is not applicable (`ScrubTenant`/`ClearDelegatePointer` run their own transactions and S3 calls). No API or event-schema change. |
| Revision | 0.54 (2026-09-25): **Tenant-offboarding event fan-out documented as built — resolves an internal contradiction raised by the Audit Log Service LLD.** Rev 0.53 (item 6) corrected the AsyncAPI to say `TenantOffboarded` produces a burst of per-user `UserDeleted` events, but §8.7a, the §14 test matrix, and §16 C14 still asserted the rev 0.26 design (no per-user fan-out, no J1 sweep). The code is the tie-breaker: `ProvisioningService.ScrubTenant` calls the per-user `SoftDelete` for every active user, which enqueues one `UserDeleted` each and runs the J1 inbound-delegate sweep (one `UserAvailabilityChanged` per still-live delegator cleared). The fan-out is kept deliberately — one tested delete path, not two — and the docs now match: §8.7a rewritten (flow, "same path as §8.7" rationale, event-volume bound of ≤ 2*N* events for an *N*-user tenant, and the real single-query `ListActiveUserIDs` in place of the unbuilt `LIMIT 1000` loop); §14 test row and §16 C14 corrected; `api/asyncapi.yaml` (J1 statement and batching), `ARCHITECTURE.md` and `.claude/api-and-events.md` aligned. New unit tests pin the per-user `UserDeleted` count and the J1 `UserAvailabilityChanged`. No code-path, API, table, or event-schema change. **Downstream action:** `user-audit-q`, `user-authz-q`, `user-wf-q` consumers should size for the burst. |
| Revision | 0.53 (2026-09-22): **Enterprise Platform Observability Standard implemented; all platform library routing enforced; Swagger/AsyncAPI aligned with implementation.** (1) **Tier 1 `platform_*` metrics** — four new Prometheus counters (`platform_messages_received_total`, `platform_messages_processed_total`, `platform_messages_failed_total`, `platform_duplicate_messages_total`) added with `{domain="iam", service, environment, version}` const labels injected via `platformLabels()`. The `handleWithMetrics` wrapper in `internal/adapter/inbound/consumer/dedup.go` instruments both SQS consumers (TenantOffboarded + DelegationEnded) uniformly. `consumerRegistry` maps each `domain.ProcessedEventsConsumer` to a stable `queue` label and bounded `event_type` set. Two new alert rules added to both monitoring files: `IAMUserProfileConsumerHandlerFailing` (warning, sustained handler error rate > 0 for 5 m) and `IAMUserProfileConsumerNotProcessing` (critical, messages received but none processed for 10 m). See §11.2. (2) **All observability through `platform-gincommon`** — `/metrics` endpoint now served via `promhttp.HandlerFor(gincommon.MetricsRegisterer(), ...)` so all collectors (HTTP, business, pgcommon, platform-events) land in the same Prometheus registry. `traceEnvelopeOpts()` in `eventbus/publisher.go` is the single, documented bridge from the gincommon-installed OTel TracerProvider to `platform-events` envelope fields. (3) **All DB through `platform-pgcommon`** — direct `*pgconn.PgError` inspection replaced by `pgcommon.IsUniqueViolation()` + `pgcommon.ConstraintName()`; `pgx.ErrNoRows` wrapped in `isNoRows()` helper in `db.go`; `puddle.ErrClosedPool` wrapped in `isClosedPool()`; `port/tx_runner.go` documents pgx import as minimal bridge (pgcommon has no `WithTx`/`TxFromContext` API). (4) **All events/outbox/dedup through `platform-events`** — `processed_events` table explicitly documented as a local consumer dedup ledger (platform-events has no dedup API; consumers implement `Envelope.ID + INSERT ON CONFLICT DO NOTHING`). `MarkProcessedInTx` in `ProcessedEventsRepository` documented as adapter-internal, not part of `port.ProcessedEventsStore`. `maintenance.go` comment now clearly separates `processed_events` cleanup (local) from `outbox_events` lifecycle (platform-events). (5) **Swagger fixed** — `make swag` re-run after annotation fixes: `@Failure 403` added to `GetLLMPrefs`, `GetNotifPrefs`, `InternalPutAvailability`, `GetSignatureURL`, `GetLLMContext`; `@Failure 404` removed from `DeleteUser` (always returns 200, idempotent, LLD §8.8.17); `@Security TenantRoles` added to `InternalPutAvailability`; `ConfirmSignatureRequest.expected_version` documented in description. (6) **AsyncAPI corrected** — `consumeTenantOffboarded` description previously stated "deliberately does NOT emit per-user `UserDeleted` fan-out" — **incorrect**. `ScrubTenant` delegates to `SoftDelete` per user, which enqueues one `UserDeleted` event each via the transactional outbox. Corrected to accurately state that a burst of per-user `UserDeleted` events IS emitted during tenant offboarding. (7) **Alert fix** — `deploy/monitoring/app-alerts.yml` HTTP error-rate expressions corrected from `status=~"5.."` to `status_class="5xx"` to match the label shape platform-gincommon v1.3.0 actually emits (`status_class`, not `status`; both `IAMUserProfileHighErrorRate` and `IAMUserProfileCriticalErrorRate` were permanently silent before this fix). |
| Revision | 0.53 (2026-09-23): **Glue schema versions are resolved by definition, not "latest"; the 5-minute refresher is gone** — aligned with `iam-org-membership` rev 2.12 and the other IAM producers. `GlueCodec` (`internal/adapter/outbound/eventbus/codec.go`) now calls `glue:GetSchemaByDefinition` once at startup for each of the four produced schemas, sending the embedded `eventschema.ByEventType` file in exactly the string `schema-gov register` uploads (Python `json.dumps(schema, separators=(",", ":"))` — compact, key order preserved, non-ASCII `\uXXXX`-escaped; `registeredDefinition`, pinned against real Python per schema), and requires `AVAILABLE`. Each build therefore stamps the version that actually describes its payloads — the old `GetSchemaVersion(LatestVersion)` prefetch plus `StartRefresher` mislabelled events during deploy/registration races, after rollbacks, and when a schema was registered ahead of deploy. The UUID is fixed for the process lifetime (no refresher, no per-event Glue call); a definition not registered yet fails startup until `schema-registry.yml` registers it. `StartRefresher`, `GlueCodec.WithLogger` and `buildGlueCodec`'s logger parameter are removed. **Test fixture fix:** `test/fixtures/floci.go` registered a placeholder definition for all four schemas, which a by-definition lookup can never match — it now registers the real embedded schemas, as CI does. New e2e tests: a build keeps stamping v1 after a BACKWARD-compatible v2 is registered, and a stale definition fails startup. Also fixed a pre-existing Mermaid parse error in `event-outbox-flow.mmd` (a `;` in a note) that had kept the diagram from rendering. **Audited and deliberately unchanged:** both inbound consumers already carry `glueformat.DecodeCodec`; neither needs payload-schema validation or straight-to-DLQ routing — `TenantOffboarded` reads only envelope fields, `DelegationEnded` already validates the one field it uses (`delegator_id`), and both deliberately ack (not retry) messages that can never succeed. `glue:GetSchemaByDefinition` was already granted in `deploy/iam/policy.json`. No API, table, or event-schema change. |
| Revision | 0.52 (2026-09-21): **`test/e2e/` was never part of the CI pipeline — `validate-test.yml` ran `make test-ci` (unit + postgres + integration) but never `make test-e2e`, so the full-stack suite only ran when a developer remembered to run it locally.** Wired it in as a new step in the same `test` job, immediately after the existing race+coverage step, gating `trivy`/`smoke`/`push`/release the same way. It contributes no coverage profile (matches `Makefile`'s `test-e2e` target, which has no `-coverpkg`), so the 95% coverage gate is unaffected. **Running it end-to-end for the first time surfaced a real, previously-undetected bug:** `TestE2E_All18APIs_1By1_WithSQSVerification` (added in an earlier revision's test-coverage-expansion pass, never itself verified against a live SNS/SQS round trip in CI) never set `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, unlike its sibling `TestE2E_SNSFilterPolicies_QueueRouting`/`TestE2E_DLQ_PoisonMessage_E2E13`. Without them the AWS SDK v2 default credential chain fell through past environment/shared-config providers to EC2 IMDS, which timed out against `169.254.169.254` (3 retries) on every SNS publish attempt inside the outbox runner's `PublishTimeout` window — silently, since `outbox.Runner`'s `Logger` only logs poll-cycle failures, not per-message publish failures, so nothing appeared in test output beyond the downstream `PollQueue` timeout. All 12 event-verification steps failed identically; the 6 read-only steps passed trivially, which is what made the failure pattern initially look like a filter-policy or queue-naming bug rather than a credentials one. **Fixed** by adding the same `t.Setenv` calls as the sibling tests. Also moved the test's `outbox.Runner` onto its own pool with no `GUCProvider` and replaced its fixed `200ms` startup sleep with a `runner.Ready()` poll (30 s deadline) — matching `TestE2E_SNSFilterPolicies_QueueRouting`'s established pattern for the same reasons that test already uses it; neither change was itself the fix, both are defensive hardening applied while already in the file. Verified via a full local run of `make test-e2e` (all 9 tests pass, `TestE2E_EventPublishing_GlueEncoding` self-skipping as expected) before wiring into CI. See CHANGELOG.md. |
| Revision | 0.51 (2026-09-21): **Bug fix: `runMaintenanceSweep`'s outbox-pruning call reused `processedEventsTTL` (the SQS consumer's dedup-ledger TTL, `PROCESSED_EVENTS_TTL_DAYS`) as the "older than" argument to `runner.PrunePublished`, instead of a retention value of the outbox's own.** The two are unrelated retention policies — one bounds how long `processed_events` rows are kept for SQS redelivery dedup (PE-1, strictly > 7-day SQS lifetime), the other bounds how long already-published `outbox_events` rows are kept before deletion — that happened to share the same default (`8` days), which is why the conflation went unnoticed. **Fixed:** introduced a dedicated `OUTBOX_RETENTION_DAYS` env var (default `8`), wired into `.env-example`/`deploy/helm/values.yaml`/`README.md`/`.claude/operations.md`, and `runMaintenanceSweep` now passes it as `outboxRetention` — see §12 and the corrected §16 as-built note (previously an incorrect "Correction (rev 0.31)" claim). **Also fixed, found in the same pass while auditing this service against its own "logs/metrics/traces through gincommon only" and "events through platform-events only" conventions (LLD §7.3/§3):** (1) `cmd/reconciler/main.go` never called `pgmetrics.InitWithIdentity`, unlike `cmd/server/main.go` — the reconciler's Postgres pool/query metrics were never collected. Added the same call, matching `iam-org-membership`'s reconciler. (2) `internal/core/service/logging.go`'s `contextLogger` fell back to the stdlib `log/slog`'s `slog.Default()` (bypassing `platform-gincommon` entirely) whenever a service was constructed without `WithLogger` — removed the fallback; a nil logger is now a true no-op, matching `iam-org-membership`'s convention (production wiring always calls `WithLogger`, so this changes behavior only for services built without it, mostly tests). (3) `internal/adapter/outbound/eventbus/codec.go` defined its own `NoopCodec` type, byte-for-byte duplicating `platform-events/pkg/events.NoopCodec` — removed the local type; every call site (production and tests, ~20 locations) now uses `events.NoopCodec` directly. **Also removed:** duplicate local interfaces `service.TxRunner` (`internal/core/service/helpers.go`) and `postgres.Logger` (`internal/adapter/outbound/postgres/logger_adapter.go`), structurally identical to `internal/core/port`'s `TxRunner`/`Logger` and now just that type directly. No API or event-schema change; `go build`/`vet`/`golangci-lint`/`go-arch-lint`/`govulncheck` clean, full unit + Postgres/RLS + integration suite passing. See CHANGELOG.md for the full file list. |
| Revision | 0.50 (2026-09-18): **Local dev infrastructure: `docker-compose.yml`'s AWS emulator swapped from LocalStack Community to floci** (open-source, MIT, always-free — the same swap `iam-org-membership` and `iam-delegation` already made). Motivation: LocalStack Community gates Glue Schema Registry behind a Pro licence, so local dev previously ran with `GLUE_REGISTRY_NAME` unset and `NoopCodec` — the real `GlueCodec` wire-format path was never exercised outside CI/e2e testcontainers. floci includes Glue in its free tier, so `.env-example` now defaults `GLUE_REGISTRY_NAME=iam-events`/`GLUE_REGISTRY_ARN` to real values and local dev exercises the production wire format by default. **Changed:** `docker-compose.yml` (`localstack` service replaced by `floci` + a new `floci-ui` web console at `http://localhost:4503`; `app`'s `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` changed from `localstack`/`localstack` to `test`/`test`, matching floci's compat image); `docker-compose.pro.yml` deleted (no longer needed — floci needs no Pro-tier split); `scripts/init-localstack.sh` renamed to `scripts/init-floci.sh` and rewritten against the plain `aws` CLI (floci's compat image, not `awslocal`), same S3 bucket / SNS topic / fan-out queues / Glue registry topology, Glue registered last so the healthcheck gates on it; `Makefile`'s `docker-up-pro` target removed (no Pro tier to opt into); `.env-example` no longer has `LOCALSTACK_AUTH_TOKEN`. **Not changed:** `test/fixtures/localstack.go`/`localstack_snssqs.go` and the e2e/postgres testcontainers suites — those pull `localstack/localstack:3` directly via testcontainers-go for CI-run tests, a separate concern from the `make docker-up` local dev stack, and were out of scope for this pass. No production code, API, or event schema changed. |
| Revision | 0.49 (2026-09-11): **Bug fix: `PatchIdentity` had no guard against being called on an already-`deleted` user, unlike `Provision`'s explicit resurrection check.** Surfaced during cross-team review of the Event Consumer's EC-Q10 (unordered webhook queue: a reordered `REGISTER` could resurrect a deleted user — confirmed prevented on this side by `Provision`'s `existing.Status == deleted` check, §8.8.15, plus `Upsert`'s `WHERE deleted_at IS NULL`). Auditing the sibling endpoint, §8.8.16's `PatchIdentity` had **no equivalent check**: `FindByID` returns soft-deleted rows by design (§5.4), so a reordered/replayed PATCH — e.g. a stale `{"status":"active"}` webhook delivered after the delete — would flip `status` away from `'deleted'` while `deleted_at` stayed set, producing a partially-undead row (`Update`'s own guard only blocked writes whose *target* status was `'deleted'`, not writes against a row *already* `'deleted'`). **Fixed at two layers**, mirroring the `Provision`/`Upsert` pattern: (1) service layer — `PatchIdentity` now checks `user.Status == domain.UserStatusDeleted` immediately after `FindByID` and returns `ErrUserNotFound` (404), same idiom as `UserService.GetUser`; (2) DB layer, defense-in-depth — `UserRepository.Update`'s `WHERE` clause gained `AND deleted_at IS NULL` (mirroring `Upsert`'s `ON CONFLICT ... WHERE deleted_at IS NULL`), so a concurrent `SoftDelete` landing in the `FindByID`→`Update` window now makes `Update` a no-op that surfaces via the pre-existing `RowsAffected()==0` branch as `ErrUserNotFound` ("user not found or already deleted") instead of silently reactivating the row. New unit test `TestPatchIdentity_AlreadyDeletedUser_RejectedAsNotFound` (`test/unit/provisioning_service/provisioning_service_test.go`). No API contract change — the endpoint already documented (§5.4) that deleted users 404 on every other mutation path; this closes the one gap where it didn't. |
| Revision | 0.48 (2026-09-05): **CI's `schema-gov extract --check` started failing: `internal/eventschema/tenant_offboarded.json` was missing.** `schema-gov` (v0.4.0, pinned image) extracts a schema file for every message in `api/asyncapi.yaml`, published or consumed — it has no published/consumed filter — so the pre-existing `TenantOffboardedPayload` component (this service's *consumed*-only event, produced by the Realm Provisioner) needed a corresponding file that had simply never been generated. Before generating it, checked what a naive fix would do downstream: `schema-registry.yml` (a separate workflow, triggers on push to `main` when schema files change) runs `schema-gov register`, which loads *every* file under `internal/eventschema/` unconditionally and pushes it to the shared `iam-events` Glue Schema Registry under that schema's own name — with no owner check. `api/asyncapi.yaml`'s existing `TenantOffboardedPayload` stub (`required: [tenant_id]` only, `additionalProperties: true`, with an explicit "verify against upstream" caveat) was deliberately looser than the real payload, so extracting it as-is and letting it register would push an incomplete, competing definition of a schema this service doesn't own into a registry every IAM service reads from. **Fixed:** widened `TenantOffboardedPayload`'s `required`/`properties` to match `iam-realm-provisioner`'s real fields (`tenant_id`, `realm`, `export_s3_key`, `offboarded_at`) so this service's copy is structurally equivalent to the real owner's, kept `additionalProperties: true` (not `false`, which `iam-realm-provisioner`'s own `asyncapi.yaml` currently — incorrectly — uses; `schema-gov validate`'s Pass 5 "open-schema guard" forbids `additionalProperties: false` platform-wide, so `false` there is *their* bug, not replicated here), then ran `schema-gov extract` to generate the file. Verified via `schema-gov extract --check` (clean, 5/5 in sync) and `schema-gov validate` (all 8 passes, run against a local checkout of `platform-schemagov` pinned to the exact `v0.4.0` tag CI uses — no Docker registry access was available in this environment). No Go code changes: `tenant_offboarded.json` is not `//go:embed`'d (`internal/eventschema/schemas.go`'s `ByEventType` only covers this service's own four *published* events, used by the enqueue-time `ValidatingCodec`) — it exists purely for `schema-gov`'s cross-repo governance parity. |
| Revision | 0.47 (2026-09-05): **CI's `go-arch-lint` job started failing after being unrun for a long stretch — `.go-arch-lint.yml` had drifted from the actual package layout (missing an `api` component entirely) and two real cross-adapter import violations had crept in as the codebase grew.** All three fixed as code changes, not linter suppressions, mirroring the equivalent fix already shipped in `iam-org-membership`: (1) `internal/adapter/inbound/consumer/user_event_consumer.go` imported `internal/adapter/outbound/eventbus` solely for `GlueDecodeCodec{}` (the SQS consumer's decode-side Glue-header stripper) — `adapters_inbound` importing `adapters_outbound` is forbidden. Extracted the Glue wire-format header logic (`PrependHeader`/`StripHeader`, the `GlueCodec`/`GlueDecodeCodec` shared internals) into a new no-internal-deps leaf package, `internal/glueformat`, with `glueformat.DecodeCodec` replacing `eventbus.GlueDecodeCodec`; `eventbus.GlueCodec` now calls `glueformat.PrependHeader`/`StripHeader` instead of owning private copies. (2) `internal/adapter/outbound/eventbus/publisher.go` imported `internal/adapter/outbound/postgres` solely for `TxFromContext` (reading the active `pgx.Tx` off `ctx` to write `outbox_events` on the same transaction) — one `adapters_outbound` member may not depend on another. Moved `WithTx`/`TxFromContext`/the context key from `postgres/db.go` into `internal/core/port/tx_runner.go` (exactly `iam-org-membership`'s existing pattern); `postgres.WithTx`/`TxFromContext` remain as thin re-exports for existing call sites, `eventbus.Publisher.Enqueue` now calls `port.TxFromContext` directly. (3) `api/embed.go` (added in a prior revision, §3) was never added to `.go-arch-lint.yml` as a component, so any file importing it — `internal/adapter/inbound/http/asyncapi.go` — was flagged as depending on an untracked package. Added an `apispec` component (`in: api`, `anyVendorDeps: true`, matching `iam-org-membership`'s naming) to `adapters_inbound.mayDependOn`. No schema/API/event *behavior* changed — `GlueDecodeCodec`'s decode logic, `TxFromContext`'s semantics, and `asyncapi.go`'s embed are byte-for-byte the same, only their package location moved. Test coverage for the moved logic followed it: `test/unit/eventbus/glue_codec_test.go`'s `GlueDecodeCodec` cases moved to a new `test/unit/glueformat/glueformat_test.go`. Also incidentally: `go mod tidy` (run as part of this fix's verification) picked up `golangci-lint/v2` v2.12.2 → v2.13.2 via normal MVS resolution — unrelated to the arch-lint fix itself. |
| Revision | 0.46 (2026-09-04): **Published event type names migrated from dot-notation to PascalCase — `user.provisioned` → `UserProvisioned`, `user.updated` → `UserUpdated`, `user.availability.changed` → `UserAvailabilityChanged`, `user.deleted` → `UserDeleted`.** This closes a long-standing divergence from the HLD's own Event Catalog (§9.4), which has always specified PascalCase for every event on the platform, including this service's own four — and from every sibling IAM service's actual implementation (`iam-delegation`'s `DelegationStarted`, `iam-realm-provisioner`'s `TenantOffboarded`, etc.), all of which already used the HLD's PascalCase names verbatim with no translation layer. This service was the only one that deviated, publishing a different string as the wire-level `type`/SNS `EventType` value and running it through `domain.GlueSchemaName` — an explicit `switch` — to recover the HLD's PascalCase name for the Glue registry. That mapping function's own history is itself evidence of the cost of the divergence: LLD revisions 0.35, 0.37, and 0.38 each re-litigated *which* naming form applied *where* (envelope type vs. Glue schema name vs. AsyncAPI message name), with rev 0.35 getting it backwards before rev 0.37/0.38 corrected it back — three revisions spent untangling confusion a service following the HLD directly never has to have. Undertaken now, while this service remains undeployed (no live data, no external consumer yet depending on the dot-notation wire value), specifically because it stops being a low-risk change the moment a real deployment or a real consumer exists. **Removed:** `domain.GlueSchemaName(eventType)` (§7.3.1) — the event type constant IS the Glue schema name now, no translation, matching `iam-delegation`'s `domain.event.go` convention exactly. **Changed:** `internal/core/domain/events.go`'s four `EventUser*` constants; `internal/eventschema/schemas.go`'s `ByEventType` map keys; `internal/adapter/outbound/eventbus/codec.go`'s `fetchVersionID` (no longer translates before the Glue API call); `api/asyncapi.yaml`'s `info.description`, all `EventType` message-attribute `value:` fields, all SNS filter-policy lists, and the `EventEnvelopeBase.type` enum + `x-enum-descriptions`; `scripts/init-localstack.sh`'s SNS subscription filter policies; `scripts/patch-swagger-extensions.py`'s `x-events` swagger extension. Every test asserting on the literal event-type string (`test/unit/eventbus/`, `test/unit/events/`, `test/unit/user_service/`, `test/e2e/`, `test/fixtures/`) updated to the new PascalCase literals; `test/unit/domain/glue_schema_name_test.go` deleted (tested the now-removed function). **Deliberately left unchanged:** Keycloak's own external webhook/event naming (informally described in prose as "a user-created/user-updated webhook") — that is a different system's convention this service does not control and this migration does not touch; only `domain.EventUser*` (this service's own outbound SNS event types) were renamed. No schema/API *payload* shape changed — only the `type` string and the Glue schema name. See CHANGELOG.md for the full file-by-file list. **Update, found in a follow-up cross-service audit:** this revision's claim of "no external consumer yet depending on the dot-notation wire value" was incomplete — two real consumers exist. **`iam-delegation`** hardcoded `domain.EventUserUpdated = "user.updated"` to match this service's old wire value for its delegate-disabled cascade (Bug 2/DLG-D26); this migration would have silently broken that cascade the moment its still-unprovisioned SNS subscription went live, so `iam-delegation`'s constant, docs, and `api/asyncapi.yaml` were updated to `"UserUpdated"` in the same pass (see that repo's LLD rev 2.11). **`iam-authz-enrichment`**, by contrast, already hardcoded PascalCase (`"UserUpdated"`, `"UserAvailabilityChanged"`, `"UserDeleted"`) in its own consumer dispatch and `api/asyncapi.yaml`, matching the HLD directly rather than this service's prior as-built behavior — meaning that integration was *already silently broken* before this migration, and this revision fixes it as a side effect. No changes were needed on that repo's side. |
| Revision | 0.45 (2026-09-04): **Internal refactor of the enqueue-time event codec and the inbound-consumer dedup ledger — no schema/API/event *behavior* change, only the internal shapes described in §3 and §7.3.** (1) `internal/adapter/outbound/eventbus/validator.go`'s standalone `Validator` interface + `SchemaValidator` type were replaced by `validating_codec.go`'s `ValidatingCodec` (type-aliased as `SchemaValidator` so the name stays valid in prose) — it implements `events.Codec` directly and wraps `inner` (always `NoopCodec` at enqueue time), so `eventbus.Publisher.Enqueue` now calls `codec.Encode(ctx, eventType, payload)` purely for its validation side effect and discards the returned bytes, marshaling the *original* payload into the envelope — §7.3's "validates it against its registered JSON Schema via `SchemaValidator`" text is unchanged in substance, only the call shape (`Encode`, not `Validate`) differs. (2) `internal/core/port/idempotency.go` (`IdempotencyStore`, plain-`string` consumer key) was replaced by `processed_events.go`'s `ProcessedEventsStore{IsProcessed, MarkProcessed}`, keyed on the typed `domain.ProcessedEventsConsumer` enum rather than a bare string — deliberately multi-consumer-shaped (matching `iam-realm-provisioner`/`iam-org-membership`) even though `domain.ConsumerTenantLifecycle` remains the only registered consumer today. `CleanupExpired`/`Prune` (a since-added, never-wired method mirroring `iam-realm-provisioner`'s CronJob-based pruning shape, which doesn't fit this service's goroutine-sweep model) were removed from the port and the Postgres implementation as dead weight — `MaintenanceSweeper.pruneProcessedEvents` (unchanged) remains the sole periodic-cleanup path. (3) New `internal/core/port/tx_runner.go` formalizes the `TxRunner` interface `internal/adapter/outbound/postgres/db.go`'s `TxRunner` struct already implemented informally. (4) `internal/adapter/inbound/consumer/user_event_consumer.go` was restructured from a free function returning a closure into a `UserEventConsumer{scrubber, dedup, tx, log}` struct with a `Handle` method; a new `dedup.go` extracts the shared `skipDuplicate`/`ackUnknown`/`markProcessedInTx` helpers so a future second consumer doesn't reimplement the check-then-act, mark-last pattern. `consumer.New` now takes `eventcfg.SQSConfigEnv` (`platform-events/pkg/config.LoadSQS()`) instead of a bare queue-URL string with hand-parsed `SQS_CONCURRENCY` — `SQS_MAX_MESSAGES`/`SQS_WAIT_SECONDS`/`SQS_VISIBILITY_TIMEOUT` are now also env-driven (previously hardcoded `MaxMessages: 10, WaitSeconds: 20`, no visibility-timeout override), added to `.env-example`/`deploy/helm/values.yaml`'s `env:` block. (5) `cmd/server/main.go`'s codec/publisher construction was factored into a new `cmd/server/wiring.go` (`buildGlueCodec`, `buildSNSPublisher`) — the enqueue-time codec (`enqueueCodec`, always `ValidatingCodec`→`NoopCodec`) and the SNS-publish-time codec (`snsCodec`, real `GlueCodec` when `GLUE_REGISTRY_NAME` is set) are two distinct `events.Codec` values built separately; conflating them would either wire-encode the outbox's plain-JSON payload (breaking the PgBouncer-safe JSONB invariant §7.3 already documents) or skip schema validation entirely. (6) `cmd/reconciler/main.go` now defaults `APP_NAME` to `iam-user-profile-reconciler` (was `iam-user-profile`, colliding with `cmd/server`'s own default) and wraps its run in an OTel span, matching `iam-realm-provisioner`'s reconciler convention. (7) `iam_unknown_event_acknowledged_total`'s label set gained `consumer` (now `{consumer, event_type}`, was `{event_type}` alone) so a future second consumer's unknown-type acks are distinguishable from this one's — labeled `consumer` (not `topic`, which briefly slipped in during development and would have been inconsistent with the sibling `iam_processed_events_duplicates_total{consumer}` metric). See `ARCHITECTURE.md`'s Layer model / Write flow / Event and outbox flow diagrams and the `.claude/` reference docs for the same alignment. |
| Revision | 0.44 (2026-09-03): **Bug 2 fix: the inbound-delegate-disable sweep published a hardcoded `status: available` instead of the delegator's actual availability.** §8.8.16 corrected — this section's own "(status unchanged)" language was already correct, but the as-built `sweepInboundDelegatesTx` violated it, building `UserAvailabilityChanged` from a synthetic `{status: available}` object instead of `ClearInboundDelegates`'s actual `RETURNING` row. Fixed by widening that `RETURNING` clause to `user_id, status, ooo_from, ooo_until, note` and changing `port.AvailabilityRepository.ClearInboundDelegates`'s return type from `[]uuid.UUID` to `[]*domain.Availability`. Same shared code path also fixes §8.7's GDPR-delete sweep. Separately, §10's `UserUpdated` event catalogue gains an additive `status` field (populated conditionally, mirroring `email`) — `changed_fields` alone could never say what a status change went TO, which blocked any consumer (here, a new `iam.user.events` subscription in the Delegation Service, DLG-D26) from reacting specifically to a delegate being disabled. See `iam-delegation`'s LLD revision 2.6 (DLG-D26) for the coordinated Delegation Service fix. |
| Revision | 0.43 (2026-09-03): **Cross-service bug fix: a delegation (or any caller) requesting `status:"ooo"` with a future `ooo_from` used to flip the row to `ooo` immediately.** §8.8.5 corrected — `SetAvailability` now keeps the caller's current status until `ooo_from` is reached (persisting the window fields regardless), closing a bug where the Delegation Service creating a delegation with a future `starts_at` showed the delegator OOO — and routed Workflow to the delegate — before the leave began. New §8.9a documents the counterpart activation sweep (`ActivatePendingOOO`, riding the existing `runOOOSweep` ticker alongside §8.9's expiry sweep) that flips `status → 'ooo'` once `ooo_from` arrives, including the "missed window" case where `ooo_until` has also already elapsed by the time the row is picked up. New migration `000002_ooo_activation_sweep_index`. See `iam-delegation`'s LLD revision 2.5 (DLG-D25) for the coordinated fix on that side. |
| Revision | 0.42 (2026-09-02): **§13 Deployment reconciled against the as-built Helm chart and GitHub Actions workflows — same "documented layout ≠ real tree" bug class as rev 0.37 (§3), recurring here uncorrected.** §13's Helm-chart bullet claimed per-environment `values-{dev,staging,prod}.yaml` files and a `ConfigMap` template; the chart actually ships one `values.yaml` and has no `configmap.yaml` (env vars are set directly on the `Deployment` from `values.yaml`'s `env:`/`envFromSecret:` blocks) — corrected, with the real template list. §13's CI/CD bullet described a three-environment `cd-dev`/`cd-staging`/`cd-prod` pipeline gated by an `rc-*` branch; no such workflow files or branch trigger exist anywhere in `.github/workflows/`. Corrected to the two as-built workflows: `ci.yml` (PR + push-to-main gate: `validate-test` covers race-tested coverage, `go-arch-lint`, Swagger staleness, and AsyncAPI/schema validation; `validate-quality` covers vet/lint/govulncheck; `trivy`+`smoke` gate on both; `push` publishes to GHCR only on an actual push to `main`) and `release.yml` (triggered by `v*` tags: validate → build → docker CVE-scan/SBOM/sign → `deploy-gate` → GitHub Release), with a pointer to the new [`VERSIONING.md`](../../VERSIONING.md) for the full release process. No schema/API/event *behavior* changed — this revision only corrects the LLD's description of the as-built deployment/CI-CD mechanics, surfaced while giving `ARCHITECTURE.md` its own new Deployment/Testing-strategy sections covering the same ground in as-built (not frozen-design) form. |
| Revision | 0.41 (2026-08-28): **Org & Membership renamed to the Delegation Service throughout the OOO-delegation coordinator role (ADR-0008 Option C extraction).** Delegation was carved out of `iam-org-membership` into a standalone `iam-delegation` service — confirmed by reading that repo's own `README.md`/`.claude/CLAUDE.md` directly: `iam-delegation` now owns the `delegations` + `delegation_tenant_settings` tables (Org & Membership no longer has them), its internal dependency **DLG-6** is exactly "availability-first pointer-set/clear calls against `iam-user-profile`" (i.e. the Delegation Service, not Org & Membership, now calls this service's endpoint #18), it publishes `DelegationStarted`/`DelegationEnded`/`DelegationReviewRequested` to its own `iam.delegation.events` topic (not `iam.membership.events`), and Org & Membership's own I-8 projection "no longer embeds `active_delegations[]` at all." This revision corrects every current-state description of the OOO-with-delegation coordinator role to name the Delegation Service instead of Org & Membership — mirroring the identical fix already applied to `ARCHITECTURE.md`, `README.md`, `docs/architecture/mermaid/ooo-delegate-flow.mmd`, and the `.claude/` reference docs. **Sections touched:** §2.1 (availability/OOO scope note), §2.2 (delegation-grants ownership row), §2.3 (the full availability-vs-delegation design note, incl. the `iam.membership.events` → `iam.delegation.events` topic correction and the `POST /org/delegations` → `POST /delegations` path correction), §5.2 (internal-route NetworkPolicy allow-list and endpoint-#18 caller identity), §5.3 (endpoint #18 catalogue row), §7.4 (`UserAvailabilityChanged` note distinguishing it from the Delegation Service's `DelegationStarted`), the §8 narrative-to-diagram flow-mapping table (§8.6 row), §8.6 (full "Set OOO with delegate" narrative + path), §8.8 preamble (internal-caller list + call-18 identity), §8.8.16 (disable → clear inbound delegate pointers note), §8.8.18 (section header, sequence diagram `OM`→`DEL` participant + all message arrows, and the delegation-end note), §8.9 (Path A header and full paragraph, plus the sweep idempotency/timing notes and the "no duplicate event" note), §14 test-matrix row (OOO expiry auto-reset), and §16 register items B1 and C6 (C6's historical narrative is left describing what was true at rev 0.19, with an added note that the coordinator role has since moved). **Deliberately left unchanged:** every reference to Org & Membership's *other* responsibilities never part of this extraction — tenant/department/role/membership ownership (§2.2), tender ACL and plan/licensing ownership (§2.2), the authoritative I-8 membership/entitlement projection AuthZ Enrichment rebuilds from (§6.3, confirmed I-8 was never claimed to embed delegation data in this LLD), tenant-slug/tenant-locale source of truth (§5.4), department/role-mapping ownership (§8.1), the assignee-picker user-listing endpoint (§5.3), the tenant-offboarding PII-scrub narrative (§7.1/§8.7a/§16 C14), the shared `iam_` metric-prefix precedent (§11.2/§16 C8), the EVT-14 last-writer-wins precedent (§8.8.16), and the HLD §3.4 per-service SLO table citation (§11.1) — none of these were ever part of the delegation-coordinator role, and all still correctly describe Org & Membership. The historical `| Revision |` log rows above (notably rev 0.19, 0.20, 0.25, 0.26) are untouched, per this document's own append-only convention of correcting forward rather than rewriting history. No schema/API/event *behavior* changed — this service's own endpoint #18 semantics are identical regardless of which service calls it; this revision only corrects the LLD's description of which external service is the caller. |
| Revision | 0.40 (2026-08-27): **Migrations re-consolidated from six files to one — `000001_schema.up.sql`/`.down.sql` now contain the entire schema (extensions, ENUMs, `app_tenant_id()`, all seven tables, all indexes, trigger functions/attachments, RLS, and the `admin_readonly` role); `000002_indexes`, `000003_triggers`, `000004_rls`, `000005_admin_readonly_role`, and `000006_signature_version_id` no longer exist as separate files.** This service has never been deployed, so there was no rolling-upgrade history across those six files worth preserving as separate incremental steps — the rev-0.33 note below documents an earlier six-file consolidation from a pre-existing 31-file history; this is a second pass collapsing that six-file layout to one. `signature_version_id` (previously the standalone additive `000006`) is now a plain column in `000001_schema.up.sql`'s initial `CREATE TABLE users`, same as `signature_erasure_pending`/`last_idp_sync_at` already were. The consolidated `up`/`down` pair was verified round-trip against a real PostgreSQL 16 container (apply → drop → no leftover tables/functions/types) and the full `test/postgres` suite (`TestRLSPolicyEnforcement`, `TestRLSOnAvailability*`, `TestRLSForceEnabledOnTenantTables`, `TestAppRoleLacksBypassRLS`) passes unchanged against it. Updated every citation below that pointed at a now-removed filename or a line number that shifted (§3 directory tree, §4.2's `user_emails_primary_idx` citation, §4.3's `app_tenant_id`/`admin_readonly` citations, §4.4's own migration-file description, §4.5's trigger-split citation) to point at `000001_schema.up.sql`. No schema/API/event *behavior* changed — the as-built DDL is byte-for-byte the same statements in the same relative order, only the file boundaries moved. |
| Revision | 0.39 (2026-08-21): **§7.3 cut down to the reference link only — the "What `api/asyncapi.yaml` defines" bullet-point summary (added in rev 0.35/0.36) is removed.** That summary was itself a paraphrase of the file's structure (servers/channels/messages/envelope fields/operations/`x-*` extensions) sitting right above the sentence declaring the file "referenced, not reproduced" — a paraphrase is still a transcription that can drift from the file the moment either side changes, which is exactly the anti-duplication problem §7.3 already argues for avoiding (rev 0.29's same rationale for the REST spec). Kept: the one-paragraph intro, the anti-duplication rationale (now pointing to §7.3.1/§7.4/§7.5 for the specifics that used to live in the removed bullets), and the `api/asyncapi.yaml` link block. §7.3.1 (Glue Schema Registry) is unaffected. No schema/API/event content changed — documentation-only. |
| Revision | 0.38 (2026-08-21): **Rev 0.35's §7.3.1 "correction" (Glue schema names are dot-notation, not PascalCase) was itself wrong — reverted, and the root cause fixed in `api/asyncapi.yaml`.** Rev 0.35 changed the Registry layout table from PascalCase (`UserProvisioned`, …) to dot-notation (`user.provisioned`, …) on the strength of `api/asyncapi.yaml`'s own `info.description` text, which made the same claim. Traced through the actual runtime path instead of trusting the comment: `internal/adapter/outbound/eventbus/codec.go`'s `fetchVersionID` calls `domain.GlueSchemaName(eventType)` — an explicit `switch` mapping `user.provisioned` → `UserProvisioned` etc. — and passes that **PascalCase** result as `SchemaId.SchemaName` in the AWS `glue.GetSchemaVersionInput` call. That is what Glue actually looks up; the registry has never held dot-notation schema names. `api-and-events.md` already had this right ("Schema names in the registry are PascalCase per LLD §7.3.1") and was not touched by rev 0.35's change, so the two `.claude/` and LLD docs briefly disagreed with each other. Reverted the Registry layout table to PascalCase and rewrote the naming-forms note to trace the actual code path rather than cite the YAML comment. **Root cause, fixed in the same pass (code fix, not LLD):** `api/asyncapi.yaml`'s `info.description` itself asserted the wrong convention ("named by dot-notation event type string") — this is presumably what rev 0.35 was trusting when it made the same mistake. Corrected in `api/asyncapi.yaml` to describe the real PascalCase-via-`domain.GlueSchemaName` mechanism. No schema/API/event *behavior* changed — the actual Glue lookups were always correct; only a description string in `api/asyncapi.yaml` and this LLD's transcription of it were wrong. |
| Revision | 0.37 (2026-08-21): **§3 package tree reconciled against the as-built repository (`find internal cmd api pkg deploy test docs`), the same "documented layout ≠ real tree" audit applied to §4 in rev 0.28/0.30/0.33.** The tree had drifted materially: it showed a single `cmd/server` composition root and omitted **`cmd/reconciler/`** (the signature-erasure CronJob binary, §13) and `cmd/server/swagger_info.go`; it was missing three ports (`event_publisher_context.go`, `idempotency.go`, `logger.go`), four services (`signature_erasure_service.go`, `validator.go`, `helpers.go`, `logging.go`), and most of `internal/adapter/inbound/http/` (`internal_handler.go`, `router.go`, `middleware.go`, `enums.go`, `errors.go`, `validation.go`, `asyncapi.go`, `swagger_initializer.go`, `swagger_theme.go`); it omitted the `internal/adapter/outbound/metrics/` adapter, the `internal/eventschema/` package (the four JSON Schemas + loader referenced throughout §7), the `pkg/requestctx/` package, `api/embed.go`, and `deploy/iam/` + `deploy/monitoring/`. It also listed items that do not exist — a `test/smoke/` directory (smoke tests live in `.github/scripts/smoke-tests.sh`) and per-environment `values-{dev,staging,prod}.yaml` (the chart has a single `values.yaml`) — and understated `test/` (which has a large `test/unit/<pkg>/` tree). The §3 intro was corrected from "the only composition root" to the two real roots, with a pointer to the CI arch-lint (`.go-arch-lint.yml`). No code changed — this revision only corrects the LLD's description of the on-disk layout. |
| Revision | 0.36 (2026-08-21): **§7.3 now links to the co-located `api/asyncapi.yaml` instead of embedding it.** This is the in-repository copy of the LLD (`docs/lld/`), so the spec sits two directories up at [`../../api/asyncapi.yaml`](../../api/asyncapi.yaml); reproducing its ~1560 lines inline duplicated the contract and invited drift — precisely the anti-duplication rationale rev 0.29 applied to the REST/OpenAPI spec, and the reason `api/asyncapi.yaml` is already declared the single source of truth (§7.3, §7.2). The verbatim embed added in rev 0.35 is replaced by a reference block; the "What defines" structural bullets and the §7.3.1 Glue reconciliation are retained. (The standalone published copy under `docs/IAM_service/` may still carry the full embed for readers who do not have the repo checked out — the two are intentionally allowed to differ on *embed-vs-link* only, never on content.) No schema/API/event content changed. |
| Revision | 0.35 (2026-08-20): **§7.3 now reproduces the complete as-built `api/asyncapi.yaml` verbatim, replacing the ~114-line hand-simplified skeleton the LLD previously carried.** The skeleton was materially thinner than — and in places inconsistent with — the real 1564-line contract: it defined only the four produced messages with flat payloads and omitted the file's `servers` block (the SNS topic + four SQS consumer servers), the four consumer channels (`auditLogQueue`/`authzEnrichmentQueue`/`workflowServiceQueue`/`tenantOffboardedQueue`), the consumed **`TenantOffboarded`** message and its `consumeTenantOffboarded` receive operation, the per-event `*Envelope` wrappers composing `EventEnvelopeBase`, the `messageTraits.glueWireFormat` 18-byte Glue wire-format header, the `additionalProperties: true` open-schema contract, and the entire `info.x-*` governance suite (`x-forward-compatibility`, `x-semantic-contract`, `x-consumer-sdk`, `x-version-governance`, `x-usage-override`) plus the 256 KB/240 KB size limits and `.v2` evolution rules. The §7.3 "What defines" bullets were rewritten to describe the real structure. **§7.3.1 Glue schema-name correction:** the registry table listed PascalCase names (`UserProvisioned`, …); the as-built file names Glue schemas by the **dot-notation** event-type string (`user.provisioned`, `user.updated`, `user.availability.changed`, `user.deleted`) — corrected, with a note distinguishing the three deliberate naming forms (PascalCase AsyncAPI message + `EventType` attribute; dot-notation Glue schema + envelope `type`). This supersedes rev 0.32's claim that the Glue schema-name mapping and channel/message set were "already fully aligned" — that check compared against the skeleton, not the full file. No schema/API/event *behavior* changed — this revision only brings the LLD's embedded contract into byte-for-byte agreement with `api/asyncapi.yaml`. |
| Revision | 0.34 (2026-08-20): **§8.8's 18 per-endpoint sequence diagrams and the remaining §16 register items audited against the code — 7 fixes, the most severe being two diagrams whose core mechanism was entirely fictional.** **§8.8.1 (`GET /users/:id`):** the diagram showed a cache-first read (`GET`/`SET up:user`) — **this endpoint never touches Valkey**; both code paths (`GetUserForDirectory`, `EnsureSelfProvisioned`) call Postgres directly, consistent with §6's own intro naming only `POST /users:batch` and `GET /llm-context` as the cached hot paths. **§8.8.12 (`DELETE .../signature`):** the diagram showed an immediate `UPDATE ... SET signature_key NULL` plus a synchronous post-commit S3 `DeleteObject` — the actual `ClearSignature` only sets `signature_erasure_pending=true`, deliberately preserves both signature fields, and makes zero S3 calls; erasure is 100% reconciler-driven, the identical pattern already corrected for §8.7 in rev 0.31 but never applied to this diagram. The as-built `signature_handler.go`'s own swaggo `@Description` made the same false "synchronous S3 delete" claim (likely the source the stale diagram was drawn from) — corrected alongside a misleading code comment on the same handler, and `docs/swagger/` regenerated. **§8.8.16 (`PATCH /internal/users/:id`):** the diagram showed one conditional SQL `UPDATE`/`CASE WHEN` — the actual `PatchIdentity` does a Go-level value-equality diff per field and skips the entire transaction when nothing changed (not just individual fields); also corrected cache invalidation from `up:user` alone to the actual three keys (`up:user`, `up:llmctx`, `up:sig`) — the `up:sig` line also had a stale "600s TTL" comment in the code itself, fixed to match the real ~300s `CacheBaseTTL` (rev 0.31 already corrected this TTL claim in the LLD's §6 table). **§8.8.5/§8.8.6/§8.8.7 (availability/LLM-prefs):** three smaller cache-key inaccuracies of the same class already found in §6/§8.9 — `PUT .../availability` and `PUT .../llm-preferences` each invalidate two keys, not the one previously shown; `GET .../llm-preferences` reads `up:llmprefs`, not `up:llmctx` (a different, undocumented-until-rev-0.31 key). **§16 register (1 fix):** B5 (and the matching §4.2 notes prose) claimed the `display_name_overridden`/`job_title_overridden` flags are "never exposed in the public API response body" — false; `UserResponse` (`dto.go`) declares both as ordinary JSON fields, populated on every read. The remaining ~30 checkable register items (A3, A5, A8, A9, B1, B4, C1, C3, C4, C7, C11, C12) were verified accurate; the rest are non-checkable process/HLD-version narrative. Diagrams §8.8.2/3/4/8/9/10/11/13/14/15/17/18 were not individually verified line-by-line in this pass and may warrant a future look. No schema/API/event *behavior* changed by the LLD corrections; the two code fixes (signature_handler.go's annotation/comment, provisioning_service.go's TTL comment) are documentation-only, no logic changed. |
| Revision | 0.33 (2026-08-20): **§4.3/§4.4 reconciled against `internal/adapter/outbound/postgres/migrations/000001-000005` and `test/postgres/rls_test.go` — the same "documented DDL doesn't match as-built" bug class as rev 0.28/0.30, found in the one schema area (RLS) not yet audited.** **§4.3 (7 fixes):** the single monolithic `rls_check_tenant()` with an inline "fast path/slow path" was never the as-built design — corrected to the actual three-function split (`app_tenant_id()` for GUC parsing, `log_rls_violation()` for the sampled audit insert, `rls_check_tenant()` as the policy predicate calling both), with correct `STABLE`/`STRICT` qualifiers and parameter names. `rls_violation_log`'s `row_tenant_id`/`session_role` columns are nullable, not `NOT NULL`; its pruning index is `rls_violation_log_occurred_at_idx`, not `idx_rls_violation_log_time`; `NO FORCE ROW LEVEL SECURITY` is asserted explicitly alongside `DISABLE`. Policies are named `<table>_rls` (e.g. `users_rls`), not one shared `tenant_isolation` name — and, more significantly, `WITH CHECK` calls `rls_check_tenant(...)` identically to `USING`, not a bare `current_setting(...)` expression: the previous documentation would have meant write-side (INSERT/UPDATE) violations were never logged, when in fact they are. `admin_readonly`'s grant is an explicit per-table list (plus `NOLOGIN`), not `GRANT SELECT ON ALL TABLES IN SCHEMA public`. The migrator's `BYPASSRLS` grant also carries `CREATEROLE` (needed so migration `000005` can self-provision `admin_readonly` where Terraform hasn't already) and lives in `scripts/init-db.sql`, not a migration file. The documented "CI pipeline SQL check" for the BYPASSRLS/FORCE-RLS invariant was fictional in its exact form — it queried a nonexistent `pg_tables.forcerls` column — and is actually enforced by `test/postgres/rls_test.go`'s `TestAppRoleLacksBypassRLS`/`TestRLSForceEnabledOnTenantTables` Go integration tests (via `pg_class.relrowsecurity`/`relforcerowsecurity`), run through `make test-postgres`/`make ci`. **§4.4 (1 fix):** the migration history was consolidated at some point ("replaces legacy migrations 000001..000031") into today's six files; `signature_erasure_pending`/`last_idp_sync_at` are no longer separate additive migrations of their own (both are baked into `000001_schema.up.sql`'s baseline `CREATE TABLE`), and `idx_users_sig_erasure` is a plain `CREATE INDEX`, not `CREATE INDEX CONCURRENTLY` — both true of the pre-consolidation history, not the current migrations. No schema/API/event *behavior* changed — this revision only corrects the LLD's description of the as-built RLS mechanism and migration history. |
| Revision | 0.32 (2026-08-20): **Three-way alignment check between `api/asyncapi.yaml`, `docs/swagger/swagger.yaml`, this LLD, and the code.** §9.1's claim that `expected_version` appears "on every mutable resource" was an over-generalization — `docs/swagger/swagger.yaml` and the code were already correct; corrected the LLD to name the actual four DTOs that carry it (`PatchUserRequest`, `PutAvailabilityRequest`, `PutLLMPrefsRequest`, `ConfirmSignatureRequest`) and to note `PutNotifPrefsRequest` has no version guard at all and the internal `PatchIdentityRequest` intentionally uses the separate `event_time` recency guard instead (§8.8.16). Separately (code fix, not LLD): `docs/swagger/swagger.yaml` was missing `403 insufficient_permissions` on all three internal endpoints (`POST /internal/users`, `PATCH /internal/users/:id`, `DELETE /internal/users/:id`) even though each handler can return it — the swaggo `@Failure` annotations on `internal_handler.go`'s `ProvisionUser`/`PatchIdentity`/`DeleteUser` were stale; added the missing annotations and regenerated `docs/swagger/`. **`api/asyncapi.yaml` three-way check (code fix, not LLD):** `api/asyncapi.yaml` and `internal/eventschema/user_updated.json` both correctly list `signature_version_id` as a valid `UserUpdated.changed_fields` value (added alongside the W3/GAP-01 signature-version-pinning work) and the JSON-Schema-based `eventbus.SchemaValidator` — the mechanism actually enforced at publish time — validates against that same list, so runtime behavior was always correct. The one thing behind was `internal/core/domain/events.go`'s `UserUpdatedPayload.ChangedFields` struct tag (`validate:"dive,oneof=..."`), a go-playground-validator tag that is never actually invoked for outbound domain events (only inbound HTTP DTOs use `binding.Validator`) but reads as authoritative documentation of allowed values — it was missing `signature_version_id`; corrected. Every other leg of the three-way check (payload schemas for all four event types, the `EventEnvelopeBase` required fields including `actor`, the Glue schema name mapping, channel/message names, and SNS `MessageAttribute` bindings) was already fully aligned across `api/asyncapi.yaml`, this LLD, and the code — no further discrepancies found. No schema/API/event *behavior* changed by either fix — both only correct previously-stale-but-inert documentation/struct-tag content. |
| Revision | 0.31 (2026-08-19): **Continued as-built reconciliation across §6, §8.7, §8.9, §9, §13, §16 — same class of drift as rev 0.30, in the sections not yet covered.** **§6 Caching (4 fixes):** `up:sig` TTL corrected from a documented `600 s` to the actual `300 s ± 30 s jitter` (same as every other key); `up:sig`'s cached value corrected to include `version_id`/`updated_at`, not just `{object_key, hash}`; added the entirely undocumented `up:llmprefs:{tenant}:{user}` cache key; corrected a stale §6.3 claim that the SQS consumer "subscribes to nothing at MVP" (superseded by rev 0.26/0.30) to describe how the `TenantOffboarded` path invalidates cache (via the reused per-user `SoftDelete` path, no separate logic). **§8.7 GDPR soft-delete (2 fixes):** corrected the scrub `UPDATE` sample, which had `signature_key`/`signature_image_hash` nulled immediately — they are actually preserved while `signature_erasure_pending=true` so the reconciler knows what to erase, only nulled later by `ClearSignatureErasurePending`; added the previously-undocumented `timezone='UTC'`/`locale='en-US'` reset; and removed a documented "inline best-effort" synchronous S3 delete-all-versions step from the DELETE request path — that step was removed from the actual code (it would race the reconciler and mask true version-count failures), so erasure is 100% reconciler-driven with zero S3 calls in the request path. **§8.9 OOO sweep (1 fix, multi-part):** corrected from a documented external Kubernetes `CronJob` calling back into the service per row via RPC, to the actual single in-process ticker goroutine (`runOOOSweep`) that does the whole SELECT-and-reset in one process with no RPC boundary; corrected the sequence diagram's cache-invalidation step to delete both `up:user` and `up:llmctx` keys, not `up:user` alone. **§9 Concurrency (1 fix):** removed a documented `If-Match` header alternative to `expected_version` — only the body-field form is implemented; no `If-Match` handling exists anywhere in the code. **§13 Deployment (2 fixes):** corrected the HPA description from "RPS-based, up to 10" to its actual primary CPU(70%)/memory(75%)-utilization metrics, with RPS as an optional third metric requiring an undocumented `prometheus-adapter` prerequisite that silently no-ops without it; corrected "outbox pruning CronJob" (a resource that does not exist) to the actual in-process 24h ticker inside `runMaintenanceSweep`, with its real arguments (`processedEventsTTL`, not a hardcoded `24h`; limit `1000`, not `10000`) and removed a false claim that a `ReprocessDeadLetters` CronJob exists (it is an unwired library call). **§16 Register (2 fixes):** B3 corrected `GET /api/v1/internal/models` (read as this service's own route) to the actual outbound `GET {RAG_SERVICE_URL}/api/internal/models` call this service makes to the RAG & Generation Service; B8 corrected the `processed_events` pruning index name (`processed_events_processed_at_idx`, not `idx_processed_events_prune`) and its "hourly CronJob" framing to match the §13 correction above. No schema/API/event content changed — this revision only corrects the LLD's description of the as-built system. |
| Revision | 0.30 (2026-08-19): **Broad as-built reconciliation across §4, §5/§10, §7, §11, §12, §17 — same "documented DDL doesn't match the migrations" bug class as rev 0.28, recurring in three more tables, plus event-architecture self-contradictions and undocumented observability/config/error surfaces.** **§4 Data Model (10 fixes):** added missing `writing_tone`/`notification_channel` ENUMs (§4.1); `user_availability`, `user_llm_preferences`, and `user_notification_preferences` primary keys corrected to their actual composite forms (`(user_id, tenant_id)` / `(user_id, tenant_id)` / `(user_id, tenant_id, event_type)`) — the identical single-column-PK documentation bug just fixed for `users` in rev 0.28; `user_llm_preferences.writing_tone` corrected from an undocumented `text` sentinel to the actual (and actually type-enforced) `writing_tone` ENUM; `user_availability`'s OOO-window CHECK corrected to its real, stricter name and logic (`chk_ooo_window`, requires both dates when `status='ooo'`); `users`' username/email uniqueness corrected from table-level `UNIQUE` constraints to the actual partial unique indexes (which permit reusing a soft-deleted user's email/username — a real behavioral difference); several index name/column corrections (`idx_user_avail_delegate`, `user_emails_primary_idx`) plus one undocumented index added (`user_availability_ooo_sweep_idx`); and §4.5's single `trg_sync_primary_email AFTER INSERT OR UPDATE` trigger — which would not deploy, since `OLD` doesn't exist on `INSERT` — corrected to the actual as-built split (`user_emails_sync_primary_insert` / `..._update`), with all five `touch_row` trigger names corrected to their real form. **§5/§10 (1 fix):** documented that `POST /users:batch` carries its own in-process rate limiter, which the "read endpoints are not re-implemented here" framing previously missed. **§7 Event Architecture (4 fixes):** corrected a self-contradiction where §7.3.1's Glue-encoding code sample and prose said encoding happens before `outbox.Enqueue`, directly contradicting this same document's own rev-0.27 correction that it happens at SNS-publish time; corrected the false claim that `ip_address`/`user_agent` aren't populated (they are, for user-initiated events); corrected the inbound queue name (`tenant-lifecycle-user-profile-q`, not `tenant-user-profile-q`) in §7.1; corrected `GlueCodec.Encode`'s signature in the wiring sample. **§11/§12/§17 (6 fixes):** corrected the RLS-violation metric name/label (`iam_rls_violations_total{violation_type=...}`, not `rls_violations_total{type=...}`); added the previously-undocumented `iam_signature_erasure_pending_stale` gauge; corrected `GLUE_REGISTRY_NAME`'s documented default (empty, not `iam-user-events`) and removed its stale mutual-exclusivity-panic claim (already superseded by rev 0.27); fixed a stale line-number citation; corrected `invalid_size`'s HTTP status (413, not 422); and added three live, previously-undocumented error codes (`duplicate_request` 409, `unsupported_media_type` 415, `duplicate_event_type` 400). No schema/API/event content changed — this revision only corrects the LLD's description of the as-built system. |
| Revision | 0.29 (2026-08-19): **§3 corrected — no `api/openapi.yaml` exists; the OpenAPI 3 spec is generated.** The §3 package-layout tree listed `api/openapi.yaml` as a hand-maintained REST contract, symmetric with `api/asyncapi.yaml`. No such file exists or ever has; the REST spec is generated by `swag` (swaggo) from Gin-handler annotations into `docs/swagger/{swagger.yaml,swagger.json,docs.go}` via `make swag`, checked into git, and kept fresh by CI's `make swag-check` (fails the build on any drift from the annotations). **Decision: no canonical `api/openapi.yaml` is introduced** — the generated, CI-staleness-checked `docs/swagger/swagger.yaml` already serves that role at least as reliably as a hand-maintained file would, without the duplication/drift risk one would add; `api/asyncapi.yaml` stays hand-authored only because AsyncAPI has no equivalent generator to derive it from. Corrected every other direct reference to `api/openapi.yaml` (§5 error-taxonomy intro, §7 AsyncAPI cross-reference, §14 contract-test row) to point at the generated location instead. No schema/API/event content changed — this revision only corrects the LLD's description of where the REST contract lives and how it is produced. |
| Revision | 0.28 (2026-08-19): **§4.2 `users` primary key corrected to match the as-built schema.** This section (and the §4 ER-overview note) previously documented `id uuid PRIMARY KEY` plus a separate `CONSTRAINT uq_users_id_tenant UNIQUE (id, tenant_id)` as the FK target for the four child tables. `000001_schema.up.sql` has never actually declared either of those — it declares `CONSTRAINT users_pkey PRIMARY KEY (id, tenant_id)` directly, which serves as both the row identity and the FK target in one constraint. Corrected the DDL block, the ER-overview prose (§4), the mermaid `USERS` entity's PK markers, and the explanatory note (now documents `users_pkey` instead of the never-existent `uq_users_id_tenant`); also removed the standalone `idx_users_id_tenant` index from the DDL — it does not exist in the migrations either and would be redundant with the composite PK's own index. No schema, API, or event content changed — this revision only corrects the LLD's description of an existing constraint. |
| Revision | 0.27 (2026-08-19): **§3.1/§3.3.x reconciled against current shared-library versions.** `platform-gincommon` v1.2.0 → v1.3.0 (adds `gincommon.MetricsRegisterer()`, wired into `metrics.Register` so business counters land in the same Prometheus registry as gincommon's own HTTP metrics rather than assuming `prometheus.DefaultRegisterer`; intervening v1.2.1 closed a transitive grpc-go CVE, no API change). `platform-events` v1.3.0 → v1.4.0 (adds `events.WithCodec`/`WithConsumerCodec`; Glue Schema Registry wire-format encoding now happens at SNS-publish time, not outbox-enqueue time — **the §3.3.2 `PG_BOUNCER_MODE=true` + `GLUE_REGISTRY_NAME` mutual-exclusivity panic described under v1.3.0 no longer exists and is corrected below**; intervening v1.3.1 closed an `OutboxRecord.Payload` JSONB-encoding bug under `PGBouncerMode`). `platform-pgcommon` v1.1.1 → v1.2.1 (v1.2.0 retyped `Config.Logger`/`migrate.Runner.Logger` against a new public `domain.Logger`, previously an internal, externally-unimplementable interface — this service now bridges its own logger via a new `LoggerAdapter`; intervening v1.1.2 closed `govulncheck` findings, no API change). Also corrected the §3.3.3 integration-touch-point diagram and SQS-consumer table row, which still read "wired, empty subscription at MVP" — stale since rev 0.26 activated the `TenantOffboarded` subscription. **HLD §15.4's own go.mod pins are unaffected by this revision** — this LLD's §3.1 is the source this gap was raised against; the HLD amendment (if any) is tracked separately. No schema/API/event content changed. |
| Revision | 0.26 (2026-07-10): **Tenant offboarding now scrubs User-Profile-owned PII (tenant-offboarding-workflow cross-check, OFF1).** Offboarding deletes the Keycloak realm and scrubs Org & Membership's rows, but UP's per-user PII (name/phone/job_title/credentials/signature/availability) lives in its own DB and had no offboarding trigger — a GDPR/§13.3 hole. UP now takes its **first active inbound subscription**: it consumes `TenantOffboarded` on `iam.tenant.events` (queue `tenant-user-profile-q`, `processed_events` idempotency) and runs a **tenant-wide GDPR scrub** (§8.7a) — batched, per-row identical to the §8.7 per-user scrub (incl. durable K2 signature erasure), no per-user `UserDeleted` fan-out, no J1 sweep (whole tenant scrubbed), idempotent/resumable. Each service erases the PII it owns on the same terminal event. Paired with O&M §15.5 (UP-scrub note + `TenantOffboarded` producer/consumer clarification). Cascaded: §3.3.3, §7.1, §8.7a (flow + invariant), §14 test, §16 C14. No schema change (reuses the K2 marker). |
| Revision | 0.25 (2026-07-10): **Documented that User Profile is not on the AuthZ Enrichment authz hot path (authenticated-request-authorization-workflow cross-check, W-B).** §6.3 now states explicitly that AuthZ Enrichment rebuilds from Org & Membership's I-8 alone (User Profile holds no injected-header data, exposes no authz-rebuild endpoint, and is never consulted synchronously for an authz decision or subject-liveness check); this service's only authz-path role is emitting `UserUpdated` for AuthZ's own cache invalidation. Documentation/consistency only — no schema/API/behavior change. |
| Revision | 0.24 (2026-07-10): **Signature presign version-pinned to the recorded hash (approver-approval-workflow cross-check, W3).** Under bucket versioning (C10) a latest-version presign could return a `signature_image_hash` not matching the served bytes (cache lag / read straddling an update), breaking the approval artifact's signature-provenance proof. Endpoint 11 now records the object's S3 `versionId` (new nullable `users.signature_version_id`) and endpoint 14 pins the presigned GET to it, so served bytes always match the served hash. Additive nullable migration (lazy backfill). §4.2/§5.4(11)/(14)/§6.1, §16 C13. No HLD change. |
| Revision | 0.23 (2026-07-09): **Notation — endpoint paths written in full `/api/v1/...`.** The §5.3 catalogue (and all inline references) previously abbreviated routes to `/api/...` with a §5.1 "read as `/api/v1/`" note; all paths are now spelled out `/api/v1/...` for unambiguous, copy-paste-exact rows, and the abbreviation clause is dropped. No route, behavior, or version change — versioning was always `/api/v1` (§5.1); this only removes the shorthand. |
| Revision | 0.22 (2026-07-09): **Cross-user read minimization (L1) + endpoint-16 IdP-sync recency guard (L2).** **L1:** `phone` is now returned only to self or `tenant_admin`/`owner`; a same-tenant member reading another user gets a reduced projection (phone omitted) — an intra-tenant least-disclosure layer RLS doesn't provide (§5.2/§5.3/§10.4/§14, §16 C11). **L2:** endpoint 16 gains a recency guard — the PATCH carries the source webhook's `event_time` and applies only if `> users.last_idp_sync_at` (new nullable column), so out-of-order Keycloak webhooks can't regress `email`/`display_name`; stale events are 200 no-ops (`iam_stale_idp_sync_skipped_total`), same LWW discipline as O&M EVT-14 (§4.2/§8.8.16/§7.1/§11.2/§4.4/§14, §16 C12). Closes the third-pass review; additive migration, no HLD change. |
| Revision | 0.21 (2026-07-09): **Delegator cache eviction (K1) + durable/version-complete GDPR signature erasure (K2).** **K1:** the J1 sweep now `UPDATE … RETURNING user_id` and post-commit `DEL up:user:{tenant}:{delegator}` for each swept delegator — without it the stale delegate pointer was re-served from cache for up to the 300 s TTL, defeating J1 (§8.7/§8.8.16/§8.8.17/§4.2/§14, §16 C9). **K2:** GDPR signature-image erasure is now durable + version-complete + cross-region — new `users.signature_erasure_pending` marker (+ `idx_users_sig_erasure`), a `signature-erasure` reconciler CronJob that deletes **all** object versions in **both** primary and replica buckets and clears the marker only on confirmed erasure, `iam_signature_erasure_pending`/`_failed_total` paging, a noncurrent-version lifecycle backstop, and a documented erasure SLA (§4.2/§8.7/§8.8.17/§10.4/§11.2/§13/§13.1/§14, §16 C10). Closes the second-pass review; additive migration, no HLD change. |
| Revision | 0.20 (2026-07-09): **Stale-provisional alert (J3) + `iam_` metric-prefix decision (J4).** **J3:** a never-enriched §9.1a lazy stub (`provisional=true`, sentinel email) previously persisted silently; added scheduled gauge `iam_provisional_users_stale` (rows older than 15 min) + warn alert (§11.2), §9.1a note, §14 test (§16 C7). **J4:** resolved §11.2's `iam_`-prefix hedge — keep the shared `iam_` prefix, disambiguate by the Prometheus `job` label, with subsystem conventions (metric names unique across IAM services; multi-emitter queries aggregate `by (job)`); per-service-prefix alternative rejected. Documented identically in the Org & Membership LLD §11.2 (§16 A50/C8). No schema/metric-rename change. |
| Revision | 0.19 (2026-07-09): **Endpoint #18 delegation-end clears the delegate pointer only, never asserts `available` (architecture-review J2).** §8.9 Path A had Org & Membership send `status: available` on any delegation end, conflating "delegation ended" with "delegator returned" — so an early end (delegate removed §8.8, or admin cancel) while the user was still within their OOO window wrongly flipped a still-away user to `available`/assignable. Split the intents at endpoint #18: on delegation **end** O&M sends `{delegate_id: null}` only (clear pointer, leave `status`/`ooo_until`); the delegator's return to `available` is owned solely by User Profile (the §8.9 Path B `ooo_until` sweep or the user's explicit endpoint #5). Paired with Org & Membership LLD rev 1.46 (§16 A49). Cascaded: §8.9 Path A, §8.8.18 end-call note, endpoint-#18 catalogue row, §4.2 delegate note reconciliation, §14 test, §16 C6. No HLD/schema/event change. |
| Revision | 0.18 (2026-07-09): **Inbound delegate-pointer cleanup on delete/disable (architecture-review J1).** `user_availability.delegate_id` is a soft reference validated only at write time; nothing cleared it when the referenced delegate was later GDPR-deleted (§8.7) or disabled (endpoint 16), so a delegator's row could dangle at a scrubbed/deactivated identity ("delegating to Deleted user" in the dashboard header, HLD §10.5). Fixed by sweeping inbound pointers in the same `RunInTx` on both paths (`UPDATE user_availability SET delegate_id = NULL WHERE tenant_id = <target> AND delegate_id = :id` + `UserAvailabilityChanged` per affected delegator), backed by a new partial index `idx_user_avail_delegate`. The delegator's `status` is left unchanged (delegate-gone ≠ delegator-returned — the separate J2 concern). No HLD change (behavior + an LLD-owned index; the event already exists). Cascaded: §4.2 `user_availability` index + `delegate_id` note, §8.7 delete flow, §8.8.16 disable note, §14 test, §16 C5. |
| Revision | 0.17 (2026-07-02): **A1–A5 closed against HLD v1.39.** The HLD has been amended to **v1.39**, whose §7.4 now incorporates all five previously-open schema items: per-tenant `UNIQUE (tenant_id, username)` with nullable `username` (A1), the `signature_url` → `signature_key` storage rename with the API field `signature_url` preserved and §5.5 reworded (A2), `tenant_id NOT NULL` on `user_llm_preferences` and `user_notification_preferences` (A3), the `source`/`provisional`/`record_version`/`display_name_overridden`/`job_title_overridden` columns plus the five ENUM types and composite `(user_id, tenant_id)` child FKs (A4), and the full `user_emails` DDL (A5). The parent-design citation is updated from v1.38 to **v1.39** throughout (header, §1, §1.1, footer). §16 A1–A5 and B2 move to RESOLVED; the version-gap item B9 is closed. No LLD schema/API/event content changed — the HLD baseline caught up to the as-built LLD. Residual nit: the A6 cap-number divergence (HLD changelog illustrative ≤50/≤64/≤100 vs LLD authoritative ≤32/≤64/≤64), which the HLD delegates to this LLD. |
| Prior reconciliation | 0.16 (2026-07-02): **HLD parent-version reconciliation.** Corrected the stale parent-design citation from "IAM High-Level Design **v1.47**" to the authoritative **v1.38** throughout (header, §1 overview, §1.1, end-of-document footer). The uploaded/authoritative HLD is internally **v1.38** (changelog ends at v1.38); the LLD had been drafted against a claimed **v1.47** and asserted that its schema-amendment items were incorporated into non-existent HLD versions **v1.42–v1.46**. Verified each §16 Group-A item against the actual v1.38 §7.4 schema: **A6** (`credentials` jsonb), **A7** (`user_llm_preferences` inline `text[]`), **A8** (singleton-shadow lifecycle columns) and **A9** (`user_availability` `delegate_id`/`note`) *are* present in v1.38 (its changelog records exactly v1.36/v1.37/v1.38 for these) and remain marked resolved. **A1–A5 are NOT present in the authoritative v1.38 HLD** (v1.38 §7.4 still shows global `username citext UNIQUE`, `signature_url`, no `tenant_id` on the preference tables, none of the `source`/`record_version`/`provisional` columns or new ENUMs, and no `user_emails` DDL); their "RESOLVED (HLD v1.42–v1.46)" tags were reset to **OPEN — pending HLD amendment against v1.38** because they cite HLD versions that do not exist and describe changes absent from the authoritative baseline. These remain legitimate LLD implementation refinements and were **not** removed; they now correctly read as proposed amendments the HLD must still absorb. Also flagged the `GET`→`POST /users:batch` method divergence from HLD §5.5 as a new §16 item (C4). No schema, API, event, or behaviour content changed — this revision only realigns version references and the resolution status of the version-gap items. See §16 header and the new B9 version-gap register entry. |
| Previous revision | 0.15: Documented schema governance via **`platform-schemagov` v0.3.0** (README/ARCHITECTURE/CHANGELOG; local copy). §7.3 CI gate corrected from the stale `asyncapi validate` to `schema-gov validate` run via the pinned Docker image `ghcr.io/bcbp-solutions-fzc-llc/platform-schemagov:v0.3.0` (matches the repo's `schema-registry.yml`/`schema-prune.yml`/`schema-health-quarterly.yml`); listed the full CLI pipeline (`validate`/`diff`/`enforce-lifecycle`/`register`/`usage-check`/`metrics`/`extract`/`changelog`/`prune`). §7.3.1: Glue registration is via `schema-gov register` (only safe path); added the v0.3.0 `prune` orphaned-schema cleanup (dry-run default; `--execute` archives to `docs/schema-archive/` then deletes; `schema-prune.yml`). HLD unchanged — schema governance is a CI Docker tool, not a Go-module dependency, and is below HLD scope. |
| Prior revision | 0.14: Reconciled §3.3.3 and §7.3 against `platform-events` **v1.3.0** README/ARCHITECTURE/CHANGELOG + source (local copy). Updated the envelope spec to the v1.3.0 **CloudEvents** wire format (`data`/`time`/`specversion`/`dataschema`, plus new `subject`/`actor`/`ip_address`/`user_agent`); the service already sets `subject`/`actor`/`dataschema` via `events.WithSubject`/`WithActor`/`WithSchemaID` (verified in `eventbus/publisher.go`). Clarified SNS MessageAttributes (`EventType` name PascalCase / dot-notation value, `TenantID`, `Source`, `EventID`, `Subject`). Added the v1.3.0 selective DLQ API (`ListDeadLetters`/`ReprocessDeadLettersWith`/`DiscardDeadLetters`/`DLQFilter`/`DeadLetterRecord` + the discard counter, now `platform_outbox_dead_letter_operations_total{operation="discard"}` + migration 008 index) and config helpers (`RunnerConfigFromEnv`, `SQSConsumerOptions`). HLD §15.4 go.mod example platform-events version corrected to v1.3.0. |
| Earlier revisions | 0.6–0.14 (summary). **Shared-library reconciliations (§3.3.x/§7.3 verified against local sources):** rev 0.12 `platform-pgcommon` **v1.1.1** (`WithValidatedGUCSet`/`GUCSet.Validate`/errors/`SlowQueryTracer` setters confirmed; `MinConns:0` kept only under `PGBouncerMode:true`, else default 2; deliberate `WithGUCSet` GUC-bridge choice); rev 0.13 `platform-gincommon` **v1.2.0** (middleware order, `Config`, `ErrorResponse`, `NormalizeHeaderValue`/`ParseRoles`, `Shutdown`/`TimeoutMiddleware`/`platform_http_request_timeouts_total` all verified accurate); rev 0.14 `platform-events` **v1.3.0** (CloudEvents envelope `data`/`time`/`specversion`/`dataschema` + `subject`/`actor`; DLQ-management API; SNS `EventType`/`Subject` attributes); HLD §15.4 go.mod pins corrected to match (pgcommon v1.1.1, gincommon v1.2.0, events v1.3.0). **As-built alignment (0.6–0.11):** aligned the LLD to the as-built service — `credentials` JSONB key→value map + caps (≤32/≤64/≤64), inline `templates`/`context_documents` (text[], ≤20×≤500 / ≤10×≤1000), singleton-table lifecycle columns, `delegate_id`/`note`, `processed_events` shape, §17 error vocabulary, §11.2 `iam_*` metrics, §12 env-var names + outbox defaults, `terminationGracePeriodSeconds` 75s, `platform-events` v1.3.0 pin, PGBouncer/Glue mutual-exclusivity, S3 key layout. Corresponding HLD amendments: v1.36 (credentials), v1.37 (LLM-prefs inline text), v1.38 (`delegate_id`/`note`). |

---

## Table of Contents

1. Document Overview
2. Service Responsibilities and Boundaries
3. Architecture and Package Layout
4. Data Model
5. API Contract
6. Caching Design
7. Event Architecture (Inbound, Outbound, AsyncAPI, Glue Schema Registry)
8. Key Request Flows
9. Concurrency, Consistency, and Failure Handling
10. Security
11. Observability
12. Configuration
13. Deployment and Scaling
14. Testing Strategy
15. GDPR, Data Lifecycle, and Compliance
16. Open Questions and Sign-off Register
17. Appendix — Error Taxonomy

---

## 1. Document Overview

This document is the low-level design for the **User Profile Service**, one of the seven microservices in the IAM stack defined by the IAM HLD v1.39 (§5.5). It refines the HLD's high-level statements into an implementable specification: the exact database schema, REST and internal API contracts, event payloads, caching behaviour, request flows, and operational characteristics needed to build and run the service.

The User Profile Service owns the **application-side user record** — everything about a user that Keycloak does not own. Keycloak owns credentials, JWT issuance, federation, and MFA; the User Profile Service owns display identity, professional credentials, the approver signature reference, availability/OOO state, LLM personalisation preferences, and notification preferences. It is the source of truth for `signature_key` (the bare S3 object key; exposed as `signature_url` at the API boundary for the Approver workflow artifact pipeline) and serves the personalised `GET /users/:id/llm-context` endpoint that the RAG & Generation Service uses to build system prompts.

Where this document and the HLD disagree, the HLD is authoritative and the discrepancy is flagged in §16. Field names, event names, library names, and SLO numbers in this LLD are taken directly from the HLD; see §4 (schema, HLD §7.4), §7 (events, HLD §9.4), and §11 (SLOs, HLD §3.4).

### 1.1 Relationship to the HLD

| HLD section | What it specifies | Where this LLD refines it |
|---|---|---|
| §5.5 | Service responsibilities, tech, hot endpoint | §2, §3 |
| §7.4 | User Profile core schema | §4 |
| §7.1–7.2 | DB topology, RLS / GUC injection | §4.3, §10.1 |
| §8.2.2 / §8.2.4 | User provisioning (invitation, federated JIT) | §8.1, §8.2 |
| §8.7 | LLM context retrieval | §8.4 |
| §8.8 | Approver signature retrieval | §8.5 |
| §9.4 | Event catalog (`iam.user.events`) | §7 |
| §9.2 / §9.4 | Serialization (JSON→Protobuf), AsyncAPI contract, Glue Schema Registry | §7.2, §7.3, §7.3.1 |
| §10.2 / §10.3 / §10.5 | LLM, Tender, Dashboard integrations | §5.4, §8 |
| §15.3 | Clean Architecture repo layout | §3 |

---

## 2. Service Responsibilities and Boundaries

### 2.1 In scope

The service owns and is the sole writer for:

- **Core identity profile** — display name, job title, professional credentials (a `jsonb` key→value map of category → value, e.g. `{"certifications": "P.Eng, PMP", "employee_id": "E-1042"}`), phone, timezone, locale, and the per-tenant username/email projection mirrored from Keycloak.
- **Signature reference** — `signature_key` (a bare S3 object key; presigned URLs minted at read time) and `signature_image_hash`. This is the authoritative source for the approval-artifact pipeline (HLD §8.8), which refers to it as `signature_url`.
- **Availability / OOO** — availability status, OOO window, an optional delegate user reference, and an auto-message. (Note: the *delegation grant* with time bounds and scope is owned by the Delegation Service in `delegations`; User Profile holds only the lightweight availability flag and delegate pointer surfaced in the dashboard header — see §2.3.)
- **LLM preferences** — preferred model, writing tone, a set of inline prompt templates, and always-included inline context snippets (free text, stored verbatim — not references into an external store).
- **Notification preferences** — per-event-type channel selection and urgency threshold.

### 2.2 Out of scope (owned elsewhere)

| Concern | Owner | Why not here |
|---|---|---|
| Credentials, password policy, MFA, JWT issuance | Keycloak | Identity provider owns all authentication |
| Tenant, department, membership, tenant roles | Org & Membership | Authorization domain model |
| Delegation grants (scope, time bounds) | Delegation Service (`delegations`) | Drives workflow rerouting; User Profile keeps only the display-level delegate pointer |
| Tender access grants / ACL overlay | Org & Membership | Authorization overlay |
| Plan / feature flags / seat licensing | Org & Membership | Plan domain |
| Audit records | Audit Log | Append-only compliance store |
| Realm / Keycloak admin mutations | Realm Provisioner | Sole caller of Keycloak Admin API |

The service **never calls the Keycloak Admin API** and **never writes to another service's database**. Cross-service data is obtained via API or via subscribed events.

### 2.3 The availability vs. delegation split (design note)

The HLD references both `user_availability.delegate_user_id` (User Profile, §7.4) and the `delegations` table (Delegation Service, §7.3). These are intentionally different:

- **`delegations`** (Delegation Service) is the *authoritative* record that drives workflow rerouting. It carries `scope` (`all`/`department`/`tender`), `scope_id`, and hard time bounds, and it emits `DelegationStarted` / `DelegationEnded` on `iam.delegation.events`, which the Workflow Service consumes to reroute pending activities.
- **`user_availability`** (User Profile) is a *presentation-and-warning* record. It holds the simple `available`/`ooo`/`busy` flag, the OOO window, a free-text `note`, and a `delegate_user_id` pointer used to render "Bob is OOO — delegating to Carol" in the dashboard header (HLD §10.5) and the "Bob is OOO" warning on the override screen (HLD §8.6 step 1).

To keep these consistent, when a user sets OOO with a delegate, the frontend issues a **single** call to the Delegation Service (`POST /delegations`). The Delegation Service is the coordinator and owns the full sequence (§8.6):

1. **Pre-flight validation** — the Delegation Service validates that the delegate user is active and belongs to the same tenant before touching any database. A failure here returns 422 directly to the user immediately, before any state is written.
2. **User Profile first** — the Delegation Service calls `PUT /api/v1/internal/users/:id/availability` and waits for a 200. User Profile upserts `user_availability` and emits `UserAvailabilityChanged`. User Profile also re-validates the delegate (defense-in-depth — catches the narrow race where the delegate was disabled between step 1 and step 2); if this check fails, 422 propagates back to the Delegation Service and the delegation row is never written.
3. **Delegation row committed last** — only after User Profile succeeds does the Delegation Service execute `RunInTx{ INSERT delegations; outbox.Enqueue("DelegationStarted") }`. This ensures the delegation record and the availability presentation record are always consistent — there is no window where `DelegationStarted` is in the outbox but `user_availability` is still `available`.

The frontend does not call User Profile directly. User Profile does not create delegation grants. Workflow Service consumes `UserAvailabilityChanged` for the OOO warning surface (HLD §10.5) and `DelegationStarted` for the authoritative pending-activity reroute (HLD §9.4). See §8.6 for the full sequence and §16 B1 for the resolution record.

---

## 3. Architecture and Package Layout

The service follows the platform Clean Architecture / Ports-and-Adapters layout (HLD §15.3): dependencies point inward, `core/domain` imports nothing external, and wiring lives only in the two composition roots — `cmd/server/main.go` (the HTTP API) and `cmd/reconciler/main.go` (the signature-erasure CronJob, §13). Inward-only dependency direction is enforced in CI by `.go-arch-lint.yml` / `.github/scripts/arch-lint.sh` (§3.2).

```
iam-user-profile/
├── cmd/
│   ├── server/                            # HTTP API composition root (wiring, HLD §15.3)
│   │   ├── main.go                        # pools, metrics/tracing identity, consumers + DLQ preflight, background workers, shutdown
│   │   ├── wiring.go                      # buildGlueCodec (SNS-publish-time codec), buildSNSPublisher, noopPublisher
│   │   └── swagger_info.go                # swaggo @info metadata for the generated OpenAPI spec
│   └── reconciler/                        # signature-erasure reconciler CronJob (K2, §13)
│       └── main.go                        # one run: reconcile, record metrics, push to the Pushgateway (pushMetrics)
├── internal/
│   ├── core/
│   │   ├── domain/                        # entities, value objects, domain errors
│   │   │   ├── user.go                    # User, UserStatus, UserID, TenantID
│   │   │   ├── availability.go            # Availability, AvailabilityStatus
│   │   │   ├── llm_preferences.go         # LLMPreferences
│   │   │   ├── notification_prefs.go      # NotificationPreference, UrgencyThreshold
│   │   │   ├── llm_context.go             # LLMContext (composed read model)
│   │   │   ├── events.go                  # DomainEvent payload types
│   │   │   └── errors.go                  # ErrUserNotFound, ErrConflict, ...
│   │   ├── port/                          # interfaces required by the core
│   │   │   ├── user_repository.go
│   │   │   ├── availability_repository.go
│   │   │   ├── preferences_repository.go
│   │   │   ├── cache.go
│   │   │   ├── object_store.go            # S3 signature put/presign
│   │   │   ├── event_publisher.go         # EventPublisher + WithEventPublisher/EventPublisherFromContext (tx-bound publisher in ctx)
│   │   │   ├── tx_runner.go               # TxRunner — runs fn inside a DB tx, binds RLS GUC + tx-bound EventPublisher into ctx; WithTx/TxFromContext
│   │   │   └── logger.go                  # logging port
│   │   └── service/                       # use cases
│   │       ├── user_service.go
│   │       ├── availability_service.go    # incl. SweepExpiredOOO in-process OOO sweep (§8.9)
│   │       ├── preferences_service.go
│   │       ├── llm_context_service.go
│   │       ├── provisioning_service.go    # internal provisioning → user rows; ScrubTenant on TenantOffboarded (§8.7a)
│   │       ├── signature_erasure_service.go # durable S3 signature erasure reconcile (K2, §13)
│   │       ├── validator.go               # shared input/domain validation
│   │       ├── helpers.go
│   │       └── logging.go
│   ├── adapter/
│   │   ├── inbound/
│   │   │   ├── http/                      # Gin handlers, DTOs, router, middleware, Swagger UI
│   │   │   │   ├── user_handler.go
│   │   │   │   ├── availability_handler.go
│   │   │   │   ├── preferences_handler.go
│   │   │   │   ├── llm_context_handler.go
│   │   │   │   ├── signature_handler.go
│   │   │   │   ├── internal_handler.go    # POST/PATCH/DELETE /internal/users (§5.3, §8.8.16)
│   │   │   │   ├── router.go              # route registration
│   │   │   │   ├── middleware.go          # RequireAuth, ContextMiddleware, GUC bridge
│   │   │   │   ├── dto.go / enums.go / errors.go / validation.go
│   │   │   │   ├── asyncapi.go            # serves the embedded api/asyncapi.yaml
│   │   │   │   └── swagger_initializer.go / swagger_theme.go   # Swagger UI
│   │   │   └── consumer/                  # SQS consumers — TenantOffboarded, DelegationEnded (§7.1)
│   │   │       ├── user_event_consumer.go # UserEventConsumer{Handle}; New(client, sqsEnv, log, dlq, ledger, scrubber)
│   │   │       ├── delegation_event_consumer.go # DelegationEventConsumer{Handle}; NewDelegationConsumer(client, sqsEnv, log, dlq, ledger, avail)
│   │   │       ├── guc.go                 # withTenantGUC — binds the envelope's tenant GUC for the handler
│   │   │       └── dedup.go               # withDedup (inbox.Handler + countingLedger) · ackUnknown · newSQSConsumer (GlueDecodeCodec + WithDLQForwarding) · RequireDLQ · idleConsumer
│   │   └── outbound/
│   │       ├── postgres/                  # repository impls, db.go, migrate.go, outbox_publisher.go, maintenance.go
│   │       │   └── migrations/            # 000001_schema.up.sql/.down.sql — the single consolidated migration (rev 0.67)
│   │       ├── valkey/                    # cache impl (go-redis/v9)
│   │       ├── eventbus/                  # outbox Publisher + GlueCodec (SNS-publish time) + ValidatingCodec (aka SchemaValidator, enqueue-time JSON Schema check)
│   │       ├── s3/                        # signature object store (aws-sdk-go-v2)
│   │       └── metrics/                   # business.go (Register: registry-shared Tier 1/2 + Tier 3 via gincommon) · standard_test.go (registration order + registry validation + scrape)
│   ├── glueformat/                        # Glue wire-format header (PrependHeader/StripHeader) behind eventbus.GlueCodec
│   └── eventschema/                       # JSON Schemas (one per api/asyncapi.yaml message) + loader
│       ├── user_provisioned.json / user_updated.json / user_status_changed.json
│       ├── user_availability_changed.json / user_deleted.json   # the five published schemas (embedded, ByEventType)
│       ├── tenant_offboarded.json / delegation_ended.json   # consumed-message schemas, schema-gov parity only (not embedded)
│       └── schemas.go
├── pkg/
│   └── requestctx/                        # request-scoped tenant/user/trace context (exported package)
│       └── context.go
├── api/
│   ├── asyncapi.yaml                      # AsyncAPI 3.0 spec (iam.user.events) — hand-authored source of truth (§7.3)
│   └── embed.go                           # go:embed of asyncapi.yaml (served by http/asyncapi.go)
├── docs/
│   ├── swagger/                           # OpenAPI 3 REST spec — GENERATED by `make swag` (swaggo), checked in;
│   │   ├── swagger.yaml / swagger.json / docs.go   #   CI `make swag-check` fails the build on any drift
│   ├── lld/iam-lld-user-profile.md        # this document
│   ├── architecture/                      # README.md + mermaid/
│   ├── observability/                     # README.md, metric-registry.md (GENERATED, `make metrics-inventory`), migration.md, runbooks.md (§11)
│   └── runbook-schema-registry.md
├── deploy/
│   ├── helm/                              # Chart.yaml, values.yaml, templates/ (incl. signature-erasure-cronjob.yaml)
│   ├── iam/                               # IAM policies: policy.json (server), reconciler-policy.json (CronJob), policy.tf.example
│   └── monitoring/                        # Prometheus alert rules (app + schema-registry)
├── test/                                  # unit/<pkg>/… , postgres/ (RLS + DB, testcontainers), integration/, e2e/, fixtures/
├── scripts/                               # init-db.sql (role split), rls-check.sh (`make rls-check`), init-floci.sh, coverage/swagger helpers
├── .github/                               # workflows (ci, validate-quality, validate-test, schema-registry, release, …) + scripts (arch-lint, swag-check, metricslint, check-metric-naming, metrics-registry-lint, metrics-inventory)
├── ARCHITECTURE.md  README.md  CHANGELOG.md  CONTRIBUTING.md
└── Dockerfile  docker-compose.yml  Makefile  go.mod  go.sum  .golangci.yml  .go-arch-lint.yml
```

**Correction (rev 0.29): there is no `api/openapi.yaml`, hand-maintained or otherwise.** This section previously listed one alongside `api/asyncapi.yaml`, implying a symmetric pair of hand-authored contracts. As-built, the REST OpenAPI spec is **generated** by `swag` (swaggo) from Gin-handler doc-comment annotations (`@Summary`, `@Param`, `@Success`, etc., across `cmd/server/swagger_info.go` and `internal/adapter/inbound/http/*.go`) into `docs/swagger/{swagger.yaml,swagger.json,docs.go}` via `make swag`; the generated artifacts are checked into the repo, and CI's `make swag-check` (`.github/scripts/check-swagger-stale.sh`) regenerates them on every PR and fails the build on any diff, so the committed spec cannot drift from the handler annotations it was built from.

**Decision: no canonical `api/openapi.yaml` is introduced.** The two specs are not actually parallel cases: `platform-events`/Glue give this service no annotation-driven way to derive an AsyncAPI document from Go source, so `api/asyncapi.yaml` has to be hand-authored and stands as its own source of truth (§7.3). The REST surface has no equivalent gap — `swag` already derives the spec mechanically from the same handler code that serves the routes, and the CI staleness check makes `docs/swagger/swagger.yaml` at least as trustworthy as a hand-maintained file, without the risk of the spec silently diverging from the implementation the way a hand-maintained `api/openapi.yaml` could. Introducing one would mean either (a) hand-authoring a second REST contract that duplicates and can drift from the swaggo output, or (b) reverse-generating annotations from a spec, which `swag` does not support. Every other reference in this document to "the OpenAPI 3 contract" (§5, §13, §14, §16) means the generated `docs/swagger/swagger.yaml`, not a hand-maintained `api/` file.

### 3.1 Shared library dependencies (HLD §15.4)

```
require (
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2         v2.3.0  // /v2 module path; RFC 9457 Problem Details in pkg/problem + pkg/gincommon; type aliases Tx/TxOptions/ErrNoRows (v2.0.2+)
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2              v2.2.1
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2            v2.0.2
    github.com/aws/aws-sdk-go-v2/service/glue                      v1.157.0 // Glue Schema Registry client (GetSchemaByDefinition at startup)
    github.com/prometheus/client_golang                            v1.25.0  // only prometheus/push (reconciler Pushgateway); collectors come from gincommon
)
```

`iam-keycloakclient` is **not** a dependency — the User Profile Service never touches the Keycloak Admin API. Gin middleware, logging, and tracing come from `platform-gincommon`; the pgx pool, RLS GUC injection, migrations, and pg-error helpers from `platform-pgcommon`; the outbox runner, SNS publisher, SQS consumer, consumer dedup ledger (`pkg/inbox`), DLQ forwarder and Glue decode codec from `platform-events`. The AWS Glue SDK resolves each published schema's version ID once at startup, by definition (§7.3.1); the 18-byte wire header itself is `internal/glueformat`. All three platform libraries are at their latest release (rev 0.55).

### 3.2 Dependency rules (enforced in CI)

- `core/domain` imports nothing outside itself.
- `core/port` imports only `core/domain`.
- `core/service` imports only `core/domain`, `core/port` and `pkg/requestctx`.
- `adapter/*` implements `core/port` and uses `core/domain` types; nothing in `core/` imports `adapter/`.
- Inbound adapters (`http`, `consumer`) and outbound adapters (`postgres`, `valkey`, `eventbus`, `s3`) never import each other; shared leaf packages are `eventschema`, `glueformat` (outbound only since rev 0.55), `api` and the cross-cutting `metrics`.
- Enforced by `go-arch-lint` (`.go-arch-lint.yml`, `.github/scripts/arch-lint.sh`) in `validate-test.yml`, and locally by `make arch-lint`.

### 3.3 Shared library integration scope

This section specifies exactly how the three platform libraries are integrated into the User Profile service — which exported packages are used, where they are wired, and which features are in or out of scope. All three are private Go modules under `github.com/BCBP-SOLUTIONS-FZC-LLC/` consumed via the versions pinned in §3.1; none is deployed on its own. APIs below reflect the libraries as they exist in source, not just the HLD §15.4 summary.

Integration touch-point map:

```mermaid
flowchart LR
    subgraph svc["iam-user-profile"]
        MAIN["cmd/server/main.go<br/>composition root"]
        HTTP["adapter/inbound/http<br/>Gin handlers"]
        CONS["adapter/inbound/consumer<br/>SQS (TenantOffboarded)"]
        PG["adapter/outbound/postgres<br/>repositories"]
        EB["adapter/outbound/eventbus<br/>publisher + outbox"]
    end

    GIN["platform-gincommon"]
    PGC["platform-pgcommon"]
    EVT["platform-events"]

    MAIN -->|NewLogger, DefaultMiddlewares,<br/>Config.RequestTimeout, HealthHandler,<br/>InitTracingWithConfig, NewSpanTracer,<br/>NewShared*Vec/NewCounterVec, MetricsHandler, Shutdown| GIN
    HTTP -->|RequestContext, AbortWithProblem,<br/>problem.Problem, PropagateHeaders| GIN
    MAIN -->|NewPool, migrate.Runner,<br/>pgmetrics.InitWithIdentity| PGC
    PG -->|RunInTx, WithGUCSet,<br/>RunInSavepoint, pg-error helpers| PGC
    HTTP -->|GUCSet bridge,<br/>GUCSetFromContext| PGC
    MAIN -->|NewSNSPublisher,<br/>outbox.ApplySchema, outbox.NewRunner| EVT
    EB -->|events.NewEnvelope,<br/>outbox.Enqueue| EVT
    CONS -.->|NewSQSConsumer, GlueDecodeCodec,<br/>inbox.Handler/Store| EVT
```

#### 3.3.1 `platform-gincommon` — HTTP/gRPC middleware, logging, tracing

The User Profile service is a **Gin HTTP service only** — it exposes no gRPC server (that is AuthZ Enrichment's adapter). Therefore only the `gincommon` and `logger` packages are used; the `grpccommon` package is **out of scope**.

Packages and symbols used:

| Symbol | Where | Use in User Profile |
|---|---|---|
| `logger.NewLogger(env)` | `main.go` | Builds the Zap-backed `port.Logger` injected into the pool, middleware config, and outbox runner |
| `gincommon.Config{Logger, ServiceName, BuildVersion, Domain, Environment}` | `main.go` | One config value feeding all middleware stacks; `ServiceName = "iam-user-profile"` (required — `ObservabilityMiddlewares` panics on empty). `Domain = "iam"` and `Environment = APP_ENV` fix the observability identity (`{domain, service, environment}` const labels; one identity per process). Verified against the current **v2.0.0** pin: the optional `Tracing *TracingOptions` field (`Endpoint`/`Insecure`/`SampleRatio`/`EnableBaggage`) overrides `OTEL_*` env — **not set here**; tracing is installed by `InitTracingWithConfig` with the same identity and configured via `OTEL_*` env (`OTEL_EXPORTER_OTLP_ENDPOINT=none` disables export, v1.6.0). |
| `gincommon.Config.RequestTimeout` (30 s) | `router.go` | Per-request deadline, applied **innermost** by `ObservabilityMiddlewares` (rev 0.72) so metrics, logs and spans record the same `503` problem the client gets; replaces the outermost `TimeoutMiddleware` |
| `gincommon.ObservabilityMiddlewares(cfg)` / `gincommon.ProtectedMiddlewares(cfg)` | `router.go` (engine / `/api` group); `main.go` and `cmd/reconciler` also call `ObservabilityMiddlewares` once to fix the metrics identity before `metrics.Register` | The two halves of gincommon's stack (see order below); public routes (`/healthz`, `/readyz`, docs) sit between them, so only `/api` gets auth |
| `gincommon.HealthHandler()` | `/healthz` | Liveness; registered before auth |
| `gincommon.RequestContext(c)` | every handler | Retrieves `*domain.RequestContext{TenantID, UserID, Roles, TraceID, ClientIP}` |
| `gincommon.PropagateHeaders(c, req)` | outbound HTTP (none at MVP) | Forwards W3C `traceparent` + identity headers on any future outbound call |
| `problem.MustType` / `gincommon.AbortWithProblem` | error mapper | RFC 9457 `application/problem+json` body shape (§17) — 34 domain types in `problem_types.go`; gincommon owns serialization, logging, and tracing enrichment |
| `gincommon.InitTracingWithConfig(TracingConfig{ServiceName, BuildVersion, Domain, Environment, Logger})` / `gincommon.Shutdown(logger)` | `main.go`, `cmd/reconciler` | **rev 0.55** (was `InitTracingFromEnv`): same identity as metrics; `OTEL_EXPORTER_OTLP_ENDPOINT=none` disables export (v1.6.0). `gincommon.NewSpanTracer(service)` is `pgcommon.Config.Tracer` for both pools (the local `postgres/otel_tracer.go` was deleted). OTLP tracer init + graceful flush of OTel spans and Zap buffer on SIGTERM; `Shutdown` added in v1.2.0 — call after the HTTP server stops accepting connections, before `pool.Close()` |
| `gincommon.NewSharedCounterVec` / `NewCounterVec` / `NewGauge` / `MetricsHandler()` | `metrics/business.go`, `main.go` | **rev 0.55.** Tier 1/2 collectors come from the Platform Observability Registry (name/help/labels are the registry's); Tier 3 constructors enforce the `iam_user_profile_` prefix, suffixes and prohibited labels. `MetricsHandler()` serves `/metrics` on the metrics port (`ContinueOnError`) — replaces `promhttp.HandlerFor`. |
| `gincommon.MetricsRegisterer()` / `MetricsConstLabels()` / `MetricsGatherer()` | `main.go`, `cmd/reconciler`, `metrics/standard_test.go` | The registerer gincommon's own HTTP metrics use, and the `{domain, service, environment}` identity. `metrics.Register()` (no arguments) builds every collector through gincommon's constructors, which register on it; `events.InitMetrics` and `pgmetrics.InitWithIdentity` are given the same registerer and identity, so one scrape serves every collector. `metrics.Register` is a no-op until gincommon's identity is set, so both binaries call `ObservabilityMiddlewares` first. `MetricsGatherer()` feeds the reconciler's Pushgateway push and the registry-validation test. |
| `gincommon.NewTracer(service)` | `cmd/reconciler/main.go` | The CronJob run's `reconciler.signature-erasure` span |

**Exact middleware order** (from the library): `DefaultMiddlewares` = `ObservabilityMiddlewares` ++ `ProtectedMiddlewares`, i.e.

```
PanicRecovery → RequestID → Tracing → CorrelationHeaders → Metrics → Logging   (Observability)
        → RequireAuth → ContextMiddleware                                       (Protected)
```

`RequireAuth` validates `x-user-id` / `x-tenant-id` via `domain.NormalizeHeaderValue` (non-empty, ≤ 256 bytes, no ASCII controls / `U+2028` / `U+2029`) and rejects with `401` (HLD §7.2 step 1). `ContextMiddleware` then builds the `RequestContext`, parsing `x-tenant-roles` with `domain.ParseRoles` (drops invalid tokens, dedupes, role-token regex `^[a-zA-Z0-9_-]+$`). The service performs **no JWT validation** — it trusts gateway headers under mesh mTLS (§10.2).

`RequirePermission` / RBAC helpers are **deliberately not used**: per-route authorization in this service is simple role/ownership checks done in handlers against `rc.Roles` and `rc.UserID` (§5.2), so the optional `gincommon` RBAC layer adds no value here.

**v1.2.0 additions relevant to this service:** `metrics.RecordHTTPTimeout` / `platform_http_request_timeouts_total{method, route}` counter — incremented by `TimeoutMiddleware` when the 30 s deadline expires before the handler responds, so timeout-induced `503`s are distinguishable from other 5xx responses in the RED dashboard (§11.2). `gincommon.TraceIDFromContext(c)` and `RequestIDFromContext(c)` are available as type-safe helpers if handlers need to forward correlation IDs, but no outbound HTTP calls exist at MVP. Both are also used in the error mapper (`internal/adapter/inbound/http/middleware.go`/`errors.go`), preferred ahead of a raw OTel span read for the trace ID surfaced in `ErrorResponse`.

**v1.2.1** closed a transitively-pulled grpc-go xDS RBAC/HTTP/2 CVE (GHSA-hrxh-6v49-42gf, `grpc-go` v1.81.1 → v1.82.1) and other `govulncheck` findings; no API or behavior change. **v1.3.0** added `gincommon.MetricsRegisterer()`. **v1.4.0** made the observability identity mandatory (`Config.Domain`/`Environment`, one identity per process) and emits only the standard's `platform_*` names. **v1.5.0** added the four IAM Tier 2 registry entries, including `iam_rls_violations_total` (built here with `NewSharedCounterVec`). **v1.6.0** added `OTEL_EXPORTER_OTLP_ENDPOINT=none` / `OTEL_TRACES_EXPORTER=none` to disable trace export while keeping the in-process TracerProvider. **v2.0.0** — the current `/v2` module pin — migrated to `github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2`, added RFC 9457 Problem Details (`pkg/problem`, `gincommon.AbortWithProblem`, `BindingError`, `ShouldBindJSON`, `PropagateIdentityHeaders`), removed `gincommon.ErrorResponse`, and changed `PropagateHeaders` to send only `traceparent`/`tracestate`/`x-request-id` (not identity headers — use `PropagateIdentityHeaders` for trusted internal calls). All error responses now emit `application/problem+json` with UPPER_SNAKE_CASE `errorCode` fields (§17).

#### 3.3.2 `platform-pgcommon` — pool, RLS GUC injection, transactions, errors

This is the most deeply integrated library; it is the entire data-access substrate and the enforcement point for Layer-2 tenant isolation (§10.1).

| Symbol | Where | Use in User Profile |
|---|---|---|
| `pgcommon.NewPool(ctx, Config{...})` | `main.go` | The single `*pgcommon.Pool`, injected into all repositories and the outbox runner. Pings on creation → fails fast on bad DSN |
| `pgcommon.Config.PGBouncerMode` (env-driven) | `main.go` | Set from `PG_BOUNCER_MODE`; **default `false`** (dev/test run against direct Postgres — fixtures require `false`), **`true` in production/staging**. When `true`: SimpleProtocol (no named prepared statements) + transaction-local GUC injection. **No longer mutually exclusive with `GLUE_REGISTRY_NAME`** as of `platform-events` v1.4.0 — see corrected note below. |
| `pgcommon.Config.GUCProvider = pgcommon.GUCSetFromContext` | `main.go` | Wires the pool to pull the per-request `GUCSet` from context on every acquire |
| `pgcommon.WithGUCSet(ctx, GUCSet{...})` | `/api` GUC-bridge middleware | Stores `{UserID, TenantID, TenantRoles}` (from the typed `RequestContext`) on the request ctx for pool-time RLS injection. The bridge uses **`WithGUCSet`, not `WithValidatedGUCSet`**, by design: identity is already validated upstream — `mustRC` aborts `401` on missing identity and `x-user-id`/`x-tenant-id` are parsed to `uuid.UUID` (401 on a malformed value) before this point, so there is no raw string left for `GUCSet.Validate()` to reject. `WithValidatedGUCSet(ctx, g) (context.Context, error)` (v1.1.1; runs `GUCSet.Validate()` and maps the error → 401) remains available and is the right choice for callers that take **raw-string** GUC values straight from a header/param. |
| `domain.GUCSet.Validate()` | (available if needed outside middleware) | Rejects `UserID` set with empty `TenantID` (`ErrInconsistentGUCSet`); rejects `TenantRoles` entries containing a comma (`ErrInvalidTenantRole`) or an empty string (`ErrEmptyTenantRole` — v1.1.1). Called internally by `WithValidatedGUCSet`. |
| `pgcommon.RunInTx(ctx, pool, opts, fn)` | repositories / services | Every write; injects `app.user_id` / `app.tenant_id` / `app.tenant_roles` as `SET LOCAL` (txn-local) and commits the business row + outbox row atomically |
| `pgcommon.RunInTxWithRetry` / `…Opts` | contended writes | `40001`/`40P01` retry with optional backoff+jitter (`RetryOptions`); used only where contention is real |
| `pgcommon.RunInSavepoint` | idempotent create | Lets the default-row seeding sub-step roll back independently inside the provisioning txn |
| `pgcommon.IsUniqueViolation` / `IsForeignKeyViolation` / `IsCheckViolation` / `IsNotNullViolation` / `IsDeadlock` / `IsSerializationFailure` / `ConstraintName` | error mapping | Maps pg `SQLSTATE` to HTTP codes (§17) — never raw string matching (HLD §9.3). `IsDeadlock` (`40P01`) and `IsSerializationFailure` (`40001`) are used by `RunInTxWithRetry` internally and available for any custom retry logic. |
| `pgcommon.Pool.Health(ctx)` | `/readyz` | Pool liveness + utilization snapshot (`Healthy`, `TotalConns`, `IdleConns`, `AcquiredConns`, `MaxConns`, `Utilization`); ctx given a 5 s timeout internally |
| `pgcommon.Pool.Stat() *pgxpool.Stat` | ops/metrics | Point-in-time pool statistics snapshot; useful for custom Prometheus gauges or debug endpoints |
| `pgcommon.IsConnectionException` / `IsInsufficientResources` / `IsOperatorIntervention` / `IsQueryCanceled` / `IsLockNotAvailable` / `IsSystemError` / `IsPoolClosed` | `postgres/db.go` `wrapConnErr` → `isDBUnavailable` | **rev 0.55/0.57.** Availability classes 08/53/57 (incl. 57014 statement timeout)/58, 55P03 (lock timeout) and a closed pool map to `ErrDependencyUnavailable` (503) — replaces the former `"SQLSTATE 57/58"` string match and direct `puddle.ErrClosedPool` check. |
| `pgcommon.Config.StatementTimeout` / `LockTimeout` (from `PG_STATEMENT_TIMEOUT` / `PG_LOCK_TIMEOUT` via `ConfigFromEnv`) | both pools | **rev 0.57.** Applied by pgcommon to every transaction it opens as `SET LOCAL` — holds behind PgBouncer transaction pooling, unlike a DSN startup option. Replaces the local `ApplyStatementTimeout` (a DSN `options=-c statement_timeout` parameter). `DSNFromEnv` now returns `ConfigFromEnv().DSN` unchanged. |
| `pgcommon.MigrationDSNFromEnv()` | `postgres.MigrationDSNFromEnv` | `MIGRATION_DATABASE_URL`, else the app DSN; no statement timeout on migrations (long DDL and the advisory-lock wait must not be cut short). Required whenever `PG_BOUNCER_MODE=true` (`validateRequiredEnv`). |
| `Config.PoolName = "system"` (`postgres.SystemPoolName`) | `postgres.SystemPoolConfig` | **rev 0.57.** Keeps the BYPASSRLS pool's `platform_db_*` series separate from the app pool's (`pool="default"`). `SystemPoolConfig` also forces `PGBouncerMode=true` and resets `MinConns` to 0 unless `PG_MIN_CONNS` is set. |
| `pgcommon.Pool.DrainAndClose(ctx)` | `main.go` shutdown | Graceful shutdown: marks pool closed, waits for in-flight `WithConn`/`WithTx` callbacks to finish, then force-closes. Registered first in the LIFO defer chain so it runs last, after the outbox runner and consumer have stopped (§13). |
| `pgcommon.ConfigFromEnv() (Config, []ConfigWarning)` | `main.go` | Builds `Config` from env vars (`DATABASE_URL`, `PG_*`). Returns structured `ConfigWarning{Key, Reason}` items for insecure `sslmode`, invalid values, and missing credentials. Log via `logger.Warn` at startup; do not silently discard — misconfigured env vars surface here, not at first query. |
| `pgcommon.Config.Logger` / `migrate.Runner.Logger` (both typed against `pkg/domain.Logger`) | `main.go`, `cmd/reconciler/main.go` | **v1.2.0** retyped both fields against a new **public** `domain.Logger` interface — previously an internal, externally-unimplementable type, so no caller could actually satisfy it. New `internal/adapter/outbound/postgres/logger_adapter.go`'s `LoggerAdapter` bridges this service's own logger into it, wired into both `pgcommon.Config.Logger` and `migrate.Runner.Logger` in `main.go` and `cmd/reconciler/main.go` — Postgres slow-query warnings and migration output now land in the same structured-logging sink as everything else, instead of going nowhere. |
| `migrate.Runner{FS, DSN, Logger}.Up(ctx)` | `postgres.RunMigrations` (from `main.go`) | Runs the embedded `postgres/migrations/` on startup (tracking table `pgcommon_migrations`); the migration connection's lock wait is bounded by `Runner.LockTimeout` (default 30 s) for rolling-deploy safety |
| `pgmetrics.InitWithIdentity(pgmetrics.IdentityFromLabels(gincommon.MetricsConstLabels()), gincommon.MetricsRegisterer())` | `main.go`, `cmd/reconciler/main.go` | Registers pg Prometheus collectors with gincommon's identity on gincommon's registerer, **before** `NewPool` (pool gauges register only when metrics are initialised); returned `RegistrationWarning`s are logged (a unit test asserts there are none) |
| `Config.Tracer = gincommon.NewSpanTracer(serviceName)` | `main.go`, `cmd/reconciler/main.go` (app + sys pools) | Per-query `db.query` OTel spans through gincommon's TracerProvider — the same OTLP pipeline as HTTP spans (rev 0.55; replaced the local `postgres/otel_tracer.go`) |
| `Config.SlowQueryThreshold = 200ms` | `main.go` | Slow-query WARN logs |
| `NewSlowQueryTracer(threshold, logger)` | (standalone, if needed) | Standalone constructor for the slow-query tracer; not needed when using `NewPool` (which wires it automatically), but available for custom pgx connections |
| `SlowQueryTracer.SetSlowQueryHook(func())` | `main.go` (optional) | Callback fired on every slow query — platform-pgcommon already counts every slow query as `platform_db_slow_queries_total{pool}`, so a hook-driven counter is unnecessary; use the hook only for side effects |
| `SlowQueryTracer.SetLogTenantID(bool)` / `SetAllowFullStatements(bool)` | `main.go` (opt-in) | `SetLogTenantID(true)` opts into logging `tenant_id` in slow-query entries; **keep `false` in production** (privacy). `SetAllowFullStatements(true)` opts into full SQL text in slow-query log entries; keep `false` to prevent query parameters from reaching logs (§10.4). Both default `false`. |

**The GUC names are fixed by the library**: `app.user_id`, `app.tenant_id`, `app.tenant_roles`. Under `PGBouncerMode=true` they are set with `set_config(..., true)` (transaction-local) at the start of each `RunInTx`/`WithConn`, so they clear at commit and cannot leak across the pooled backend — this is the mechanism the §4.3 RLS policies depend on. **Pool sizing (§16 B7):** `Config.MinConns = 0` under PgBouncer transaction pooling — verified against the current `platform-pgcommon/v2` v2.0.0 pin (unchanged since v1.1.1): the library keeps `MinConns: 0` **only when `PGBouncerMode: true`** (PgBouncer manages the backend pool, so the pool holds no idle server connections between requests; CHANGELOG v1.1.0). In **direct-Postgres mode** (dev/test, `PGBouncerMode: false`) a `MinConns` of `0` is replaced by the library default **`2`** (`pool.go`: `if cfg.MinConns == 0 && !cfg.PGBouncerMode { cfg.MinConns = 2 }`; `PG_MIN_CONNS` default 2). `Config.MaxConns = 10–20` per pod instance (exact value to be confirmed during load testing and set via `pool_size` accordingly). **GUC-bridge middleware:** the bridge calls `pgcommon.WithGUCSet(ctx, GUCSet{UserID, TenantID, TenantRoles})` to store the identity for pool-time injection. It **deliberately uses `WithGUCSet` rather than `WithValidatedGUCSet`**: by this point the identity has already been validated upstream — `mustRC` aborts `401` on missing identity, and `x-user-id`/`x-tenant-id` have been parsed to `uuid.UUID` (401 on a malformed value) — so there is no raw string left for `GUCSet.Validate()` to reject, and re-validating already-typed UUIDs buys no new safety. `WithValidatedGUCSet` (v1.1.1; runs `GUCSet.Validate()` → `ErrInconsistentGUCSet` / `ErrInvalidTenantRole` / `ErrEmptyTenantRole`, mapped to `401`) is the correct choice for callers that receive GUC values as **raw strings**; it is available but redundant for this caller. **Slow-query logger defaults (§10.4):** `SetLogTenantID` and `SetAllowFullStatements` both default to `false`; do not change these in production — GUC values and SQL text must not reach logs (privacy/data-residency). Wire `SetSlowQueryHook` to a Prometheus counter so slow queries are observable without enabling full SQL logging. **PgBouncer mode is env-driven and defaults off (§12):** `PGBouncerMode` is set from `PG_BOUNCER_MODE` and **defaults to `false`** — development and tests run against direct Postgres (the test fixtures explicitly set `PGBouncerMode: false`); production/staging set `PG_BOUNCER_MODE=true`. The LLD's "`= true`" elsewhere describes the production setting, not the code default. When it is `true`, migrations must bypass PgBouncer (`MIGRATION_DATABASE_URL` on the direct 5432 port, since advisory locks are session-scoped). **Correction (rev 0.27): `PG_BOUNCER_MODE=true` is no longer mutually exclusive with `GLUE_REGISTRY_NAME`.** Under `platform-events` v1.3.0, `GlueCodec` wrote its binary 18-byte header directly into `outbox_events.payload`, which is not valid JSONB and would be silently corrupted under simple-query protocol — `main.go` panicked at startup if both were set. **`platform-events` v1.4.0** (§3.3.3) moved Glue wire-format encoding from outbox-enqueue time to SNS-publish time via the new `events.WithCodec` publisher hook; `outbox_events.payload` now always holds plain, schema-validated JSON regardless of `GLUE_REGISTRY_NAME`, so the conflict no longer exists and the startup panic has been removed from `main.go`. `GLUE_REGISTRY_NAME` may now be set in every environment, including production, where Helm defaults `PG_BOUNCER_MODE=true`. **v1.1.2 and v1.2.1** each closed outstanding `govulncheck` findings (Go toolchain, `golang.org/x/text`). **v2.0.0** — the current pin, at the `/v2` module path — emits only `platform_db_*` metrics with the mandatory identity (`pgmetrics.InitWithIdentity`), and adds `Config.StatementTimeout`/`LockTimeout` (`SET LOCAL` per transaction), `Config.PoolName`, `IsPoolClosed`, `IsOperatorIntervention`, `IsLockNotAvailable` and `MigrationDSNFromEnv`, all used here (rows above).

#### 3.3.3 `platform-events` — outbox, SNS publisher, SQS consumer

User Profile is a **single-topic producer** (`iam.user.events`). So it uses the outbox + SNS publisher fully. It also has **two SQS subscriptions**: `TenantOffboarded` on `iam.tenant.events` (queue `tenant-lifecycle-user-profile-q`, §7.1), which drives the tenant-wide GDPR scrub (§8.7a, §16 C14), and `DelegationEnded` on `iam.delegation.events` (queue `delegation-ended-user-profile-q`), which clears a stale delegate pointer. Both use platform-events' inbox for `processed_events` idempotency (§4.2) and its DLQ forwarder (§7.1).

| Symbol | Where | Use in User Profile |
|---|---|---|
| `outbox.ApplySchema(ctx, runner)` | `main.go` | Creates `outbox_events` / `outbox_dead_letters` via the library's embedded migrations (`001`–`011` at v2.0.0; own tracking table) — run before the domain migrations |
| `events.NewEnvelope(type, source, payload, opts...)` | service layer (`eventbus/publisher.go`) | Builds the CloudEvents-aligned envelope (v1.3.0); `source = "iam-user-profile"`, `ID` is UUID v7 (dedup key). Options used: `WithTenantID`/`WithTraceID` (from `RequestContext`/active span) plus the v1.3.0 `WithSubject`, `WithActor`, `WithSchemaID` (Glue schema version UUID → `dataschema`). v1.3.0 renamed the envelope JSON keys to CloudEvents (`data`/`time`/`specversion`/`dataschema`) — see §7.3. `Publisher.Enqueue` no longer sets `SchemaID` on the envelope at enqueue time (**v1.4.0** change, row below) — the SNS publisher's configured `events.Codec` sets it at publish time instead. |
| `outbox.Enqueue(ctx, tx, env)` | inside `RunInTx` | Writes the event row in the **same** `pgx.Tx` as the business change (no dual-write). As of **v1.4.0**, the payload written here is always plain, schema-validated JSON — Glue wire-format encoding no longer happens at this stage (row below). |
| `events.NewSNSPublisher(SNSConfig{TopicARN, Region}, opts...)` | `main.go` | Single SNS publisher → `iam.user.events`; **no RoutingPublisher** (HLD §9.2 — only Org & Membership needs one). **v1.4.0** adds the `events.WithCodec(codec events.Codec)` publisher option (row below); `main.go` passes this service's `GlueCodec`/`NoopCodec`. |
| `events.WithCodec(codec)` / `events.WithConsumerCodec(codec)` (`pkg/events/publisher.go`, `pkg/events/codec.go`) | `main.go` (publisher: `GlueCodec`/`NoopCodec`); `consumer/dedup.go` (consumer: `events.WithConsumerCodec(events.GlueDecodeCodec{})`) | **v1.4.0.** Moves wire-format encoding of an envelope's payload from outbox-enqueue time to immediately before SNS publish. `internal/adapter/outbound/eventbus/codec.go`'s `GlueCodec` and `NoopCodec` implement `events.Codec` directly (`Encode` takes `json.RawMessage`; both gained a `Decode` method for interface completeness) and are wired via `events.NewSNSPublisher(..., events.WithCodec(rawCodec))`. Resolves the architectural limitation where `GlueCodec`'s binary 18-byte header broke `outbox_events.payload` (JSONB) under `PGBouncerMode` — see the corrected §3.3.2 note on the removed startup panic. On the consumer side both SQS consumers pass `events.WithConsumerCodec(events.GlueDecodeCodec{})` — platform-events' decode-only codec strips the Glue header from producers that publish with one (iam-realm-provisioner, iam-delegation); plain-JSON envelopes never reach a codec, so mixed traffic is safe. |
| `outbox.NewRunner(config.RunnerConfigFromEnv(config.LoadOutbox(), pool, snsPublisher, log))` | `main.go` | Env-driven (Helm: `OUTBOX_POLL_INTERVAL` 500ms, `OUTBOX_BATCH_SIZE` 50, `OUTBOX_MAX_ATTEMPTS` 5, `OUTBOX_DRAIN_TIMEOUT` 30s, `OUTBOX_PUBLISH_CONCURRENCY` 4, `OUTBOX_PUBLISH_TIMEOUT` 10s, `OUTBOX_STARTUP_JITTER` 2s, `OUTBOX_CLAIM_LEASE_DURATION` 10m; §12). Background publisher; `Pool` is the `*pgcommon.Pool`; `Stop()` drained before pool close (LIFO defers). `ClaimLeaseDuration` (v1.1.0) hides a claimed record from other runner instances until it is published or the lease expires, replacing the prior optimistic-locking approach. `StartupJitter` desynchronises horizontally-scaled replicas on startup; use 5–10 s in production. |
| `outbox.Runner.ReprocessDeadLetters(ctx, limit)` (+ v1.3.0 DLQ API) | operator replay (not wired to an endpoint or job; `docs/observability/runbooks.md#iamuserprofileoutboxstuck`) | v1.1.0: moves up to `limit` dead-letter records back to `outbox_events` for re-delivery. **v1.3.0 adds selective DLQ management:** `ListDeadLetters(ctx, DLQFilter, limit) ([]DeadLetterRecord, error)`, `ReprocessDeadLettersWith(ctx, DLQFilter, limit)` (filtered replay), and `DiscardDeadLetters(ctx, DLQFilter, limit)` (permanent delete; increments `platform_outbox_dead_letter_operations_total{operation="discard"}`). `DLQFilter{EventType, TenantID, FailedBefore}` — zero value matches all; migration 008 adds the `(event_type, tenant_id)` DLQ index. Safe to call from a `CronJob` or admin endpoint. |
| `outbox.Runner.PrunePublished(ctx, olderThan time.Duration, limit int) (int64, error)` | `runMaintenanceSweep` (`main.go`, every 24 h, in-process) | **v1.2.0.** Deletes published `outbox_events` rows older than `OUTBOX_RETENTION_DAYS` (default 8), `limit` 1000 per call, preventing unbounded table growth. Called from the same daily in-process sweep that prunes `processed_events` (`inbox.Store.Prune`) and `rls_violation_log` — not a CronJob. |
| `config.LoadOutbox()` / `config.LogWarningsTo(logger, warnings)` | `main.go` | **v1.2.0.** `config.LoadOutbox()` reads outbox env vars (see §12) and returns a typed config with a `Warnings []ConfigWarning` field for misconfigured or missing vars. `config.LogWarningsTo(logger, outboxEnv.Warnings)` emits them via the structured logger (falls back to `stderr` if logger is nil). Call both before constructing `outbox.NewRunner` so startup misconfiguration is surfaced immediately rather than at first poll cycle. **v1.3.0** adds `config.RunnerConfigFromEnv(env, pool, publisher, logger)` (builds `outbox.Config` from env directly) and `config.SQSConsumerOptions(env)` (assembles `[]ConsumerOption` from env), reducing wiring boilerplate in `main.go`. |
| `events.NewSQSConsumerWithClient(config.SQSConfigFromEnv(env, log), client, handler, config.SQSConsumerOptions(env)...)` | `adapter/inbound/consumer/dedup.go` (`newSQSConsumer`) | Both subscriptions (§7.1). `config.LoadSQS()` supplies concurrency, visibility timeout, `SQS_MAX_RECEIVE_COUNT`, `SQS_QUEUE_DEPTH_INTERVAL`, `SQS_DRAIN_TIMEOUT` and — rev 0.69, platform-events v2.1.0 — `SQS_RETRY_BACKOFF` / `SQS_MAX_RETRY_BACKOFF` (`events.WithRetryBackoff`: an unsettled message is hidden for base·2^(n-1) after its n-th delivery via `ChangeMessageVisibility`, capped, with jitter; Helm 60s / 15m) (`SQS_HANDLER_TIMEOUT` deliberately unset); the delegation consumer reuses the same env with only `QueueURL` overridden. Panicking handlers are recovered; the consumer records `platform_messages_{received,processed,failed}_total` itself, per message. |
| `events.NewSQSDLQPublisherWithClient(DLQConfig{Region, ConsumerName, Logger}, sqsClient)` + `events.WithDLQForwarding(dlq)` | `main.go`, `newSQSConsumer` | **rev 0.56.** Forwards a malformed message, or one still failing at `SQS_MAX_RECEIVE_COUNT` (4, strictly below the queues' RedrivePolicy `maxReceiveCount` 5), to the DLQ resolved from the source queue's own RedrivePolicy, and counts it once in `platform_dlq_messages_total{operation="consume"}`. `consumer.RequireDLQ` resolves each configured queue's DLQ at startup: no usable RedrivePolicy aborts startup, a transient error is only logged. |
| `inbox.NewStore(pool, consumer)` / `inbox.Handler(ledger, h)` / `Store.Prune` (`pkg/inbox`) | `main.go`, `adapter/inbound/consumer/dedup.go` | **rev 0.55.** Consumer dedup over `processed_events` — replaces the hand-rolled `ProcessedEventsStore`/`ProcessedEventsRepository`. One `Store` per consumer name; `inbox.Handler` checks, runs the handler, and records only on success; non-UUID ids are returned as errors (→ retried, then forwarded to the DLQ by `events.WithDLQForwarding`). Duplicates are counted by the library in `platform_duplicate_messages_total`. `Store.Process` (claim in the handler's tx) is not used: both handlers run their own transactions (and S3 calls). |
| `events.GlueDecodeCodec{}` via `events.WithConsumerCodec` | `adapter/inbound/consumer/dedup.go` | **rev 0.55.** Strips the Glue header from inbound messages published with a Glue codec (replaces the local `glueformat.DecodeCodec`). |
| `events.TraceIDFromContext(ctx)` | not used | v1.1.0: the publishing service's trace ID on a consumed message's ctx. The consumers do not read it today; `eventbus/publisher.go` reads the active span directly (`traceEnvelopeOpts`). |
| `events.SystemTenantID` / `events.WithSystemTenant()` | not used at MVP | v1.1.0: sentinel for background/cross-tenant events. User Profile always has a tenant context; provided for completeness if a future maintenance task needs to publish without a per-tenant context. |
| `events.InitMetrics(events.MetricsIdentityFromLabels(gincommon.MetricsConstLabels()), gincommon.MetricsRegisterer())` | `main.go` | Registers platform-events' `platform_*` metrics with gincommon's identity, after `metrics.Register` (which builds the registry-shared `platform_duplicate_messages_total` the inbox adopts). `RegistrationWarning`s are logged; `TestStandard_LibrariesShareRegistryCollectors` asserts there are none. Outbox dead-letters are counted in `platform_dlq_messages_total{operation="outbox_publish", reason="max_attempts"}` (`IAMUserProfileOutboxStuck`). |

**HMAC signing/verification (`events.Sign`/`Verify`/`VerifyEnvelope`) is out of scope** for User Profile. HMAC guards the raw Keycloak webhook boundary, which only the Event Consumer terminates (HLD §5.3); User Profile receives provisioning as authenticated in-mesh HTTP calls (§7.1), and any SNS→SQS delivery is trusted AWS-internal transport. The `Envelope` is published with its UUID v7 `ID` as the dedup key so every downstream consumer (Audit, AuthZ, Workflow) stays idempotent (HLD §9.3).

**Retryable-error handling (v1.1.0):** The SNS adapter now wraps transient AWS errors (`ThrottlingException`, `ServiceUnavailable`, `InternalFailure`, `RequestTimeout`) in `domain.RetryableError`. The outbox `OutboxService` detects retryable errors and reschedules the record *without* advancing its attempt counter toward `MaxAttempts`, so transient SNS throttling never dead-letters an event. The threshold becomes `MaxAttempts + 1` only for non-retryable permanent failures.

---

## 4. Data Model

Database: `user_profile` on the shared RDS PostgreSQL Multi-AZ instance (HLD §7.1). Fronted by PgBouncer in transaction-pooling mode. The pool is created with `pgcommon.NewPool(... PGBouncerMode: <PG_BOUNCER_MODE>, GUCProvider: pgcommon.GUCSetFromContext, MinConns: 0, MaxConns: 10–20 ...)` — `PGBouncerMode` is env-driven (`true` in production/staging where PgBouncer fronts the DB, `false` in dev/test; §3.3.2); `MinConns: 0` applies under PgBouncer transaction pooling (the library keeps it `0` only when `PGBouncerMode: true`; direct-Postgres mode defaults it to `2` — §3.3.2); `MaxConns` is set in the range 10–20 per pod instance with the exact value confirmed during load testing (§3.3.2, §16 B7).

The schema below extends the HLD §7.4 baseline. Additions beyond the HLD are explicitly marked **(LLD addition)** with rationale; everything else is reproduced verbatim from the HLD. The `citext` and `pgcrypto` extensions are required.

**Entity-relationship overview.** `users` is the hub (its `id` is the Keycloak `sub`); its own primary key is the **composite `PRIMARY KEY (id, tenant_id)`** (`users_pkey`, §4.2) — not `id` alone with a separate FK-target constraint. The four child tables hang off it via a **composite `(user_id, tenant_id)` foreign key** — not `user_id` alone — referencing `users(id, tenant_id)`, satisfied directly by that primary key's own index. Using the composite key means the DB itself prevents a child row from referencing a `users` row in a different tenant; a plain `REFERENCES users(id)` FK would leave that gap open. All four FKs carry `ON DELETE CASCADE`. `user_availability` and `user_llm_preferences` are 1:1 (one row per user); `user_notification_preferences` (one row per event type) and `user_emails` (one row per address) are 1:N. `user_availability.delegate_user_id` is a *soft* reference to another user — validated in the service layer, **not** a database FK (§4.2) — shown dashed. `processed_events` is a standalone operational table (not tenant-scoped, no FK). Mermaid has no array type, so `text[]`/`uuid[]` columns appear as `text_array`/`uuid_array`.

```mermaid
erDiagram
    USERS ||--o| USER_AVAILABILITY : "has (1:1)"
    USERS ||--o| USER_LLM_PREFERENCES : "has (1:1)"
    USERS ||--o{ USER_NOTIFICATION_PREFERENCES : "has many"
    USERS ||--o{ USER_EMAILS : "has many"
    USERS ||..o{ USER_AVAILABILITY : "is delegate for (soft ref, not FK)"

    USERS {
        uuid id PK "= keycloak sub, composite PK with tenant_id"
        uuid tenant_id PK "RLS scope, NOT NULL, composite PK with id"
        citext username "UNIQUE (tenant_id, username), nullable"
        citext email "nullable, NULL = no active primary email"
        text display_name
        boolean display_name_overridden "user overrode IdP value"
        text job_title
        boolean job_title_overridden "user overrode IdP value"
        jsonb credentials "key->value map (map[string]string)"
        text signature_key "bare S3 key"
        text signature_image_hash
        text phone
        text timezone
        text locale
        user_status status "ENUM: active|disabled|deleted"
        user_source source "ENUM: local|federated"
        boolean provisional "lazy-stub flag"
        bigint record_version "optimistic lock, CHECK > 0"
        timestamptz created_at
        timestamptz updated_at
        timestamptz signature_erasure_requested_at "set by trigger while erasure pending"
        timestamptz deleted_at
    }

    USER_AVAILABILITY {
        uuid user_id PK "FK (user_id, tenant_id) -> users"
        uuid tenant_id "FK anchor, NOT NULL"
        user_availability_status status "ENUM: available|ooo|busy"
        timestamptz ooo_from
        timestamptz ooo_until
        uuid delegate_user_id "soft ref -> users.id"
        text note
        bigint record_version "CHECK > 0"
        timestamptz updated_at
    }

    USER_LLM_PREFERENCES {
        uuid user_id PK "FK (user_id, tenant_id) -> users"
        uuid tenant_id "FK anchor, NOT NULL"
        text preferred_model "empty-string sentinel default"
        text writing_tone "service-validated: formal|technical|concise|persuasive|neutral"
        text_array templates "inline prompt templates, NOT NULL DEFAULT {}, max 20, no NULLs"
        text_array context_documents "inline text snippets, NOT NULL DEFAULT {}, max 10, no NULLs"
        bigint record_version "CHECK > 0"
        timestamptz updated_at
    }

    USER_NOTIFICATION_PREFERENCES {
        uuid user_id PK "FK (user_id, tenant_id) -> users"
        text event_type PK "open vocabulary"
        uuid tenant_id "FK anchor, NOT NULL"
        text_array channels "NOT NULL DEFAULT {}, max 4, no NULLs"
        urgency_threshold_level urgency_threshold "ENUM: any|normal|high|critical"
        bigint record_version "CHECK > 0"
        timestamptz created_at
        timestamptz updated_at
        timestamptz deleted_at
    }

    USER_EMAILS {
        uuid id PK
        uuid user_id "FK (user_id, tenant_id) -> users"
        uuid tenant_id "FK anchor, NOT NULL"
        citext email "UNIQUE active: (tenant_id, email) WHERE deleted_at IS NULL"
        boolean is_primary "UNIQUE active: (user_id) WHERE is_primary AND deleted_at IS NULL"
        timestamptz verified_at "NULL = unverified, replaces verified boolean"
        email_source source "ENUM: local|sso|import|admin"
        bigint record_version "CHECK > 0"
        timestamptz created_at
        timestamptz updated_at
        timestamptz deleted_at
    }

    PROCESSED_EVENTS {
        uuid event_id PK "composite PK; UUID envelope ids only (platform-events inbox, rev 0.55)"
        text consumer PK "composite PK with event_id"
        timestamptz processed_at
    }
```

### 4.1 Extensions and enums

```sql
CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pgcrypto;   -- gen_random_uuid()

-- user_status ENUM (replaces CHECK constraint — stricter, faster index scans)
CREATE TYPE user_status              AS ENUM ('active', 'disabled', 'deleted');
CREATE TYPE user_availability_status AS ENUM ('available', 'ooo', 'busy');
CREATE TYPE urgency_threshold_level  AS ENUM ('any', 'normal', 'high', 'critical');
CREATE TYPE email_source             AS ENUM ('local', 'sso', 'import', 'admin');
CREATE TYPE user_source              AS ENUM ('local', 'federated');  -- replaces CHECK on users.source
CREATE TYPE writing_tone             AS ENUM ('formal', 'technical', 'concise', 'persuasive', 'neutral'); -- (rev 0.30) replaces CHECK on user_llm_preferences.writing_tone
CREATE TYPE notification_channel     AS ENUM ('email', 'push', 'slack', 'teams'); -- (rev 0.30) validates user_notification_preferences.channels[] elements
```

**Correction (rev 0.30):** the two ENUM types above were missing from this list — they exist in `000001_schema.up.sql:17,19` alongside the other five.

### 4.2 Tables

#### `users`

```sql
CREATE TABLE users (
  id                   uuid NOT NULL DEFAULT gen_random_uuid(), -- = keycloak_sub; the service always supplies it (the column default is never used by the service)
  tenant_id            uuid NOT NULL,
  username             citext,                     -- per-tenant unique, NOT global (see partial unique index below)
  email                citext,                              -- NULL when user has no active primary email (see sync_primary_email trigger, §4.5)
  display_name              text NOT NULL DEFAULT '',
  display_name_overridden   boolean NOT NULL DEFAULT false, -- (LLD/B5) true = user explicitly set; IdP refresh skips (§8.2, §16 B5)
  job_title                 text DEFAULT '',     -- nullable: the GDPR scrub sets NULL (§8.7)
  job_title_overridden      boolean NOT NULL DEFAULT false, -- (LLD/B5) true = user explicitly set; IdP refresh skips (§8.2, §16 B5)
  credentials          jsonb NOT NULL DEFAULT '{}', -- (LLD rev 0.6) key->value map, e.g. {"certifications":"P.Eng, PMP","employee_id":"E-1042"}; merged on PATCH
  signature_key        text,                       -- bare S3 object key (NOT a URL); see §10.3
  signature_image_hash text,                       -- SHA-256 hex of the signature image bytes
  signature_version_id text,                        -- (LLD/W3) S3 versionId of the confirmed object; endpoint 14 pins the presigned GET to it so served bytes always match signature_image_hash (§16 C13). Nullable (pre-W3 rows / no signature).
  phone                text,
  timezone             text NOT NULL DEFAULT 'UTC',  -- validated IANA tz name in service layer
  locale               text NOT NULL DEFAULT 'en-US',-- validated BCP-47 tag in service layer
  status               user_status NOT NULL DEFAULT 'active',               -- ENUM (replaces CHECK)
  source               user_source NOT NULL DEFAULT 'local',                  -- (LLD addition) ENUM replaces CHECK
  provisional          boolean NOT NULL DEFAULT false,  -- (LLD addition) true = lazily self-provisioned stub awaiting enrichment (§9.1a)
  signature_erasure_pending boolean NOT NULL DEFAULT false, -- (LLD/K2) true = GDPR-scrub committed but the S3 signature object's versions are not yet confirmed erased in both regions; the `signature-erasure` reconciler (§13) converges it (§8.7)
  signature_erasure_requested_at timestamptz,     -- when signature_erasure_pending last flipped true; stamped/cleared by the users_track_signature_erasure trigger (§4.5). The stale-erasure gauge (§11.2) measures from it — updated_at is reset by any later profile write
  last_idp_sync_at     timestamptz,               -- (LLD/L2) CloudEvents `time` of the most recent Keycloak-derived attribute change applied via endpoint 16; recency high-water mark so an out-of-order webhook can't regress email/name (§8.8.16). NULL until the first IdP sync.
  record_version       bigint NOT NULL DEFAULT 1,   -- (LLD addition) optimistic-lock token; bumped by trigger (§4.5)
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),
  deleted_at           timestamptz,
  CONSTRAINT users_pkey               PRIMARY KEY (id, tenant_id),  -- composite PK; also the FK target for child tables (see note below)
  CONSTRAINT users_record_version_check CHECK (record_version > 0)
);

-- Indexes
CREATE INDEX idx_users_tenant_id     ON users (tenant_id);
CREATE INDEX idx_users_email         ON users (email);
CREATE INDEX idx_users_status        ON users (status);
CREATE INDEX idx_users_tenant_status ON users (tenant_id, status) WHERE deleted_at IS NULL; -- tenant-wide filtered listings (active/disabled only)
CREATE INDEX idx_users_sig_erasure   ON users (id) WHERE signature_erasure_pending; -- (K2) reconciler sweep of pending signature-object erasures; tiny partial index

-- (rev 0.30) Uniqueness is enforced by PARTIAL UNIQUE INDEXES, not table-level
-- UNIQUE constraints — this is a real behavioral choice, not just naming: the
-- WHERE clause excludes soft-deleted rows, so a deleted user's email/username
-- is free for another user to take. A plain UNIQUE(tenant_id, username) would
-- forbid that reuse.
CREATE UNIQUE INDEX users_tenant_email_active_idx    ON users (tenant_id, email)
    WHERE status <> 'deleted';
CREATE UNIQUE INDEX users_tenant_username_active_idx ON users (tenant_id, username)
    WHERE username IS NOT NULL AND username <> '' AND status <> 'deleted';
```

Notes:

- **`id` is the Keycloak `sub`.** It is supplied by the inbound provisioning event (Event Consumer → `POST /internal/users`), never generated by this service. This makes the User Profile row a 1:1 projection of the Keycloak identity and lets every other service join on `sub` without a translation table.
- **`username` is unique *per tenant*, not globally** *(LLD fix)*. The HLD §7.4 wrote `username citext UNIQUE`, which is a single global index — it would forbid two tenants from each having a user "asha". Since this is a multi-tenant single-table model, uniqueness is scoped to `(tenant_id, username)`. `username` is nullable (federated JIT users may arrive without one). Flagged for HLD §7.4 amendment in §16.
- **`signature_key`** *(renamed from `signature_url`)* stores the **bare S3 object key**, never a URL. Presigned URLs are minted at read time (§8.5, §10.3); persisting a URL would bake in an expiring/region-specific value. The HLD §5.5/§7.4 field name `signature_url` is preserved at the API boundary (§5.4 #14) for compatibility; only the storage column is renamed for accuracy. Flagged in §16.
- **`credentials`** *(LLD rev 0.6)* is a **`jsonb` key→value map** (`map[string]string`), **not** a `text[]` of bare strings. Keys are credential categories (e.g. `certifications`, `employee_id`, `org`) and values are the corresponding labels (a value may itself be a comma-separated list). This is what enables **partial-merge PATCH semantics** (endpoint #3, §5.4): supplied keys are merged into the stored map and keys named in `delete_credentials[]` are removed, without rewriting the whole field. A flat `text[]` cannot express this — deletion would have to be by value rather than by label, and merge/patch would be impossible. Validated in the service layer at **≤ 32 keys, each key ≤ 64 chars, each value ≤ 64 chars** (values match `^[a-zA-Z0-9-/(). ]+$`). Stored as `jsonb`; the repository pre-serialises the map with `json.Marshal` before binding — this is required because PgBouncer transaction-pooling uses the simple-query protocol, which cannot bind a binary `jsonb` parameter, and is unrelated to the data-model choice. The earlier HLD/LLD `text[]` (`["P.Eng","PMP"]`) form is superseded; flagged for HLD §7.4 amendment in §16 A6.
- **`record_version`** *(LLD addition)* is the optimistic-concurrency token used by §9.1 (a monotonic counter, not the `updated_at` timestamp — timestamps collide under sub-millisecond concurrent writes). It and `updated_at` are maintained automatically by the trigger in §4.5.
- **`source`** *(LLD addition)* is a `user_source` ENUM (`'local' | 'federated'`) — same pattern as `user_status`, `email_source`, etc. (replaces a `text … CHECK` constraint; stricter, faster on index scans, enforced at type level). Records whether the row was created from a local-account provisioning event or a federated `IDENTITY_PROVIDER_FIRST_LOGIN` JIT event (HLD §8.2.4). Useful for support and for deciding which fields are authoritative (federated rows may have name/title overwritten by SAML attributes on each login — conditional on `_overridden` flags; see §8.2 and §16 B5). Adding a new source value requires `ALTER TYPE user_source ADD VALUE` (no full table rewrite in PostgreSQL ≥ 12).
- **`display_name_overridden` / `job_title_overridden`** *(LLD addition, §16 B5)* per-field boolean flags, both `DEFAULT false`. When `display_name` or `job_title` is PATCHed via endpoint #3 on a **`source='federated'`** user, the service sets the corresponding flag to `true` — unless the same request sends that flag explicitly, which then wins. Local-source users' flags are not changed implicitly (`user_service.go`, `updateUserOnce`). Subsequent SSO attribute refreshes (endpoint #16, Event Consumer) skip any field whose flag is `true` — the user's chosen value is preserved. On first JIT provisioning the flags are `false`, so the IdP-supplied values are always written initially. **Correction (rev 0.34): these flags ARE exposed in the public API response body** — `UserResponse` (`internal/adapter/inbound/http/dto.go`) declares `DisplayNameOverridden`/`JobTitleOverridden` as ordinary (non-`omitempty`) JSON fields, populated by every `toUserResponse` call site (`GET /users/:id`, batch, self-read); they are not internal-only metadata as previously documented here. The user themself (self PATCH via endpoint #3) or a `tenant_admin`/`owner` can set or reset a flag (`display_name_overridden` / `job_title_overridden`); another non-admin user gets `403` (`user_handler.go` PatchUser). Resetting to `false` re-enables IdP sync for that field. Endpoint #16 (`PatchIdentity`) applies an incoming `display_name`/`job_title` only while the flag is `false`.
- **`status` lifecycle**: `active` → `disabled` ↔ `active`, and `active`/`disabled` → `deleted` (terminal). **`disabled`** is set by the Event Consumer (endpoint 16) when Keycloak emits a user-disable event (admin deactivation that stops login without deleting the account — distinct from GDPR delete); it is reversible by a matching enable event. Disabled users are still **returned** by reads (with a `status:"disabled"` flag) so dashboards can show "(deactivated)" on historical assignees, but they hold no active session (Keycloak blocks login). **`status='deleted'` + `deleted_at`** implements the GDPR soft-delete: PII is scrubbed but the row (and its `id`) is retained for audit FK integrity (HLD §13.3, §8.9). Read behaviour for deleted rows is defined in §5.4; a `deleted` row is never transitioned back. See §15. `status` is a native PostgreSQL `user_status` ENUM (replacing the prior `CHECK` constraint) — stricter, faster on index scans, and enforced at the type level; adding a new value requires `ALTER TYPE … ADD VALUE` (no full table rewrite in PostgreSQL ≥ 12).
- **`email` uniqueness** is scoped to `(tenant_id, email)` — the same pattern as `username`. A global `UNIQUE(email)` would wrongly forbid the same address from existing under two different tenants. **Correction (rev 0.30):** this is enforced by the partial unique index `users_tenant_email_active_idx` (`WHERE status <> 'deleted'`), not a plain table-level `UNIQUE` constraint — see the DDL above. The index doubles as a lookup index, so no separate `idx_users_email` is strictly necessary for equality lookups, but the standalone `idx_users_email` on `email` alone is retained for cross-tenant admin queries (support tooling).
- **Indexes**: `idx_users_tenant_id` supports all RLS-filtered list queries; `idx_users_email` supports cross-tenant admin lookups; `idx_users_status` supports dashboard and reporting queries that filter by lifecycle state.
- **`email` / `username`** are projections mirrored from Keycloak; this service treats them as read-mostly and updates them only from `UserUpdated`-class inbound events (email change) — see §7.1.
- **Correction (rev 0.28): the actual primary key is the composite `PRIMARY KEY (id, tenant_id)` (`users_pkey`), not `id uuid PRIMARY KEY` plus a separate `uq_users_id_tenant UNIQUE (id, tenant_id)` constraint** as this section previously documented (and as the §4 ER-overview note previously cited). The as-built `000001_schema.up.sql` never declares a standalone `id`-only primary key or a `uq_users_id_tenant` constraint — it declares `CONSTRAINT users_pkey PRIMARY KEY (id, tenant_id)` directly. This is the correct model, not a workaround bolted onto a simpler one: `id` alone is the Keycloak `sub` and is expected to be globally unique in practice, but the schema does not rely on that assumption — every lookup is RLS-scoped by `tenant_id` regardless (§10.1), and the composite key makes that scoping structural rather than incidental. It still serves the same role a separate `uq_users_id_tenant` constraint would have: PostgreSQL requires an FK's referenced columns to be covered by a unique constraint, and the primary key's own index on `(id, tenant_id)` satisfies that directly, with no additional two-column unique constraint or index needed — the previously-documented standalone `idx_users_id_tenant` index (removed from the DDL above) was therefore also redundant with the PK's own index, not a separate requirement. Each child table's `FOREIGN KEY (user_id, tenant_id) REFERENCES users(id, tenant_id)` then makes it impossible at the DB level for a child row to reference a `users` row under a different `tenant_id`, closing the cross-tenant mismatch gap that a plain `REFERENCES users(id)` FK leaves open.

#### `user_availability`

```sql
CREATE TABLE user_availability (
  user_id          uuid NOT NULL,
  tenant_id        uuid NOT NULL,
  status           user_availability_status NOT NULL DEFAULT 'available', -- ENUM (replaces CHECK)
  ooo_from         timestamptz,
  ooo_until        timestamptz,
  delegate_user_id uuid,                                              -- display pointer only (§2.3); renamed from delegate_id by migration 000002 (rev 0.74, see note)
  note             text NOT NULL DEFAULT '',                          -- free-text OOO note shown in the dashboard (≤ 500 chars, service-validated); deliberately NOT named auto_message (it is not auto-sent)
  record_version   bigint NOT NULL DEFAULT 1 CHECK (record_version > 0), -- (LLD addition) optimistic token (§4.5, §9.1)
  updated_at       timestamptz NOT NULL DEFAULT now(),
  -- No created_at / deleted_at: singleton shadow of the parent users row (see "Lifecycle columns" note below)
  CONSTRAINT user_availability_pkey      PRIMARY KEY (user_id, tenant_id),
  CONSTRAINT fk_user_availability_user   FOREIGN KEY (user_id, tenant_id)
                                             REFERENCES users(id, tenant_id) ON DELETE CASCADE,
  CONSTRAINT chk_ooo_window              CHECK (
                                             status <> 'ooo'
                                             OR (ooo_from IS NOT NULL AND ooo_until IS NOT NULL AND ooo_until >= ooo_from)
                                           )
);

-- Indexes
CREATE INDEX idx_user_avail_tenant ON user_availability (tenant_id);
CREATE INDEX idx_user_avail_ooo    ON user_availability (tenant_id, status)
                                     WHERE status <> 'available'; -- OOO expiry sweep (§8.9, in-process ticker — not a CronJob) + dashboard queries
CREATE INDEX idx_user_avail_delegate ON user_availability (tenant_id, delegate_user_id)
                                     WHERE delegate_user_id IS NOT NULL; -- (review J1) inbound-pointer cleanup on delegate delete/disable (§8.7, §8.8.16)
CREATE INDEX user_availability_ooo_sweep_idx ON user_availability (ooo_until)
                                     WHERE status = 'ooo' AND ooo_until IS NOT NULL; -- (rev 0.30) narrower partial index the §8.9 OOO-expiry sweep actually scans
CREATE INDEX user_availability_ooo_activation_idx ON user_availability (ooo_from)
                                     WHERE status <> 'ooo' AND ooo_from IS NOT NULL; -- §8.9a activation sweep (ActivatePendingOOOAtomic) candidate rows
```

**Migration `000002_rename_delegate_user_id` (rev 0.74).** `ALTER TABLE public.user_availability RENAME COLUMN delegate_id TO delegate_user_id;` (down: the reverse). The base schema `000001` still creates `delegate_id`; `000002` renames it. Reason: one name — `delegate_user_id` — everywhere (column, Go, HTTP, events, HLD). Postgres rewrites `idx_user_avail_delegate`'s columns and partial predicate automatically (the index name is unchanged); no data moves. Plain `RENAME COLUMN` (no expand/contract): pods run migrations at startup, so during a rolling update an old pod's availability SQL fails (`column "delegate_id" does not exist`) until it is replaced. This is accepted because no live production traffic is assumed for this service (LLD rev 0.67). If it is already running in an environment that must not see this, use expand/contract instead (add `delegate_user_id`, dual-write and backfill, switch reads, then drop `delegate_id`).

**Correction (rev 0.30), same bug class as the rev-0.28 `users` fix:** the actual primary key is the composite `CONSTRAINT user_availability_pkey PRIMARY KEY (user_id, tenant_id)` (`000001_schema.up.sql:84`), not `PRIMARY KEY (user_id)` alone as previously documented — consistent with every other child table's composite `(user_id, tenant_id)` FK target. Also corrected: the CHECK constraint is named `chk_ooo_window`, not `ooo_window_valid`, and is materially stricter than documented — it requires **both** `ooo_from` and `ooo_until` to be set whenever `status = 'ooo'` (the previously-documented version would have permitted `status = 'ooo'` with no dates at all); and `idx_user_avail_delegate` is keyed on `(tenant_id, delegate_user_id)`, not `delegate_user_id` alone.

`delegate_user_id` is **not** a foreign key with `REFERENCES users(id)` enforced at the DB level on purpose: although the delegate is normally in the same tenant, enforcing the FK would couple availability writes to user-row existence ordering during bulk imports. Referential validity is checked in the service layer (the delegate must be an `active` user in the same tenant) and surfaced as `422` if invalid.

**Pointer lifecycle after the target is invalidated (review J1).** Write-time validation guarantees the pointer is valid *when set*, but the referenced delegate can be **deleted or disabled later**. Because it is a soft reference (no FK, so no `ON DELETE SET NULL`), the service is responsible for cleaning up **inbound** pointers: when a user is **GDPR-deleted** (§8.7) or **disabled** (endpoint 16), the same transaction runs `UPDATE user_availability SET delegate_user_id = NULL WHERE tenant_id = <target> AND delegate_user_id = :id RETURNING user_id` (covered by `idx_user_avail_delegate`), emits `UserAvailabilityChanged` per affected delegator, **and post-commit evicts `up:user:{tenant}:{delegator}` for each `RETURNING` delegator (review K1)** — the sweep is a local write to those delegators' availability, so their cache must be invalidated like any other local write (§6.3), else the stale delegate pointer is re-served from cache for up to the 300 s TTL. Without this, a delegator's row would dangle at a scrubbed/deactivated identity and the dashboard header (HLD §10.5) would render "delegating to Deleted user". The delegator's `status` is **not** changed by this sweep — they remain OOO; only the now-invalid delegate pointer is cleared (distinguishing "delegate gone" from "delegator returned" — the latter is owned by User Profile alone: the §8.9 Path B `ooo_until` sweep or the user's own endpoint #5, never a delegation-end or a delegate becoming invalid; review J2).

**Naming (rev 0.74).** The column, the Go field (`DelegateUserID`), the public API request/response field and the `UserAvailabilityChanged` event payload (§7.4) all use `delegate_user_id`. The column was `delegate_id` until migration `000002_rename_delegate_user_id` renamed it (`ALTER TABLE … RENAME COLUMN`; `idx_user_avail_delegate` keeps its name and follows the column) so the name matches the wire name and the HLD. The wire uses only `delegate_user_id` (rev 0.75): iam-delegation sends that name on #18, #19 and `DelegationEnded`. **Cache key:** `domain.Availability` is stored as JSON in the `up:user` Valkey entry and its field keeps the explicit JSON key `DelegateID` (its pre-rename name), so entries written before and after the rename stay readable during a rolling deploy. The OOO display string column is `note` (free text rendered in the dashboard), deliberately **not** `auto_message`, which would wrongly imply the platform sends it automatically.

**Lifecycle columns (`created_at` / `deleted_at`) — deliberately omitted on `user_availability` and `user_llm_preferences`.** These two tables are **singleton shadows** of the parent `users` row (exactly one row per user, no independent lifecycle), so neither column would carry information:

- `created_at` would always equal `users.created_at` — both child rows are seeded in the **same** `RunInTx` as the parent during provisioning (§8.8.15). Storing it again is duplication, not signal; read it from the parent row.
- `deleted_at` would imply a soft-delete semantics these tables do not have. GDPR delete **hard-deletes** them (`DELETE FROM user_availability WHERE user_id = $1`, and likewise `user_llm_preferences`; §8.7), so a soft-delete marker would mislead future readers. This is the deliberate contrast with `user_notification_preferences`, which **does** carry `deleted_at` because it supports per-row (per-event-type) soft-delete and reactivation — a semantics that genuinely needs the column.

Both tables keep `updated_at` (maintained by the §4.5 `touch_row` trigger) and `record_version` for optimistic concurrency. See §16 A8.

#### `user_llm_preferences`

```sql
CREATE TABLE user_llm_preferences (
  user_id             uuid NOT NULL,
  tenant_id           uuid NOT NULL,                       -- (LLD addition, for RLS — see §4.3)
  preferred_model     text NOT NULL DEFAULT '',                 -- empty-string sentinel; the service always writes this column explicitly, so the default is never reached. A hard-coded model name here would be a maintenance hazard (model names change). Service-layer validated against the RAG & Generation allow-list.
  writing_tone        writing_tone,                             -- (rev 0.30) nullable ENUM, NULL = preference not set — NOT a text sentinel, IS type-level-enforced (see note below)
  templates           text[] NOT NULL DEFAULT '{}',             -- inline prompt-template strings (≤ 20 entries, each ≤ 500 chars); stored verbatim, not UUID references
  context_documents   text[] NOT NULL DEFAULT '{}',             -- always-included inline context snippets (≤ 10 entries, each ≤ 1000 chars); stored verbatim, not UUID references
  record_version      bigint NOT NULL DEFAULT 1 CHECK (record_version > 0), -- (LLD addition) optimistic token (§4.5, §9.1)
  updated_at          timestamptz NOT NULL DEFAULT now(),
  -- No created_at / deleted_at: singleton shadow of the parent users row (see "Lifecycle columns" note below)
  CONSTRAINT user_llm_preferences_pkey      PRIMARY KEY (user_id, tenant_id),
  CONSTRAINT fk_user_llm_preferences_user   FOREIGN KEY (user_id, tenant_id)
                                                REFERENCES users(id, tenant_id) ON DELETE CASCADE,
  CONSTRAINT chk_context_documents_max_10   CHECK (cardinality(context_documents) <= 10),
  CONSTRAINT chk_context_documents_no_nulls CHECK (array_position(context_documents, NULL::text) IS NULL),
  CONSTRAINT chk_templates_max_20           CHECK (cardinality(templates) <= 20),
  CONSTRAINT chk_templates_no_nulls         CHECK (array_position(templates, NULL::text) IS NULL)
);

-- Indexes
CREATE INDEX idx_user_llm_prefs_tenant ON user_llm_preferences (tenant_id);
```

**Correction (rev 0.30), same bug class as the rev-0.28 `users` fix:** the actual primary key is the composite `CONSTRAINT user_llm_preferences_pkey PRIMARY KEY (user_id, tenant_id)` (`000001_schema.up.sql:110`), not `PRIMARY KEY (user_id)` alone. Also, `writing_tone` is the nullable `writing_tone` ENUM (`000001_schema.up.sql:105`, values `formal|technical|concise|persuasive|neutral`, §4.1), not a `text NOT NULL DEFAULT ''` sentinel — it **is** enforced at the type level, contrary to what this section previously said; `NULL` (not `''`) means "preference not set".

The HLD §7.4 row has no `tenant_id`. **(LLD addition)**: a `tenant_id` column is added so the table can carry the same RLS policy as every other tenant-scoped table (HLD §7.2 requires *every domain row* in `user_profile` to have an indexed, required `tenant_id`). Without it, RLS could not be applied and the table would be the weak link in Layer-2 isolation. `preferred_model` is validated against an allow-list **owned by the RAG & Generation Service**, fetched via an outbound `GET {RAG_SERVICE_URL}/api/internal/models` call *(rev 0.31: this is a call this service makes **to** the RAG & Generation Service, not a route this service exposes — no `models` route exists in this service's own router, and there is no `/v1` segment; corrected from a previously-documented `GET /api/v1/internal/models`, which read as this service's own API namespace)* on service startup and refreshed on a 5-minute TTL. This keeps the catalogue in one place (RAG & Generation Service, which is responsible for actually calling the Claude API) and lets it change without a User Profile migration or config redeployment. If the fetch fails, the last cached list is used (fail-open for the write validation only — RAG & Generation Service re-validates the stored model name at inference time). The allow-list is enforced at the service layer, not as a DB CHECK constraint, for the same reason. See §16 B3. `context_documents` and `templates` store **inline free text**, not references. Earlier drafts modelled them as `uuid[]` pointers into a separate document/template service; no such service exists or is planned in this platform, so the columns hold the actual content the user always wants applied — `context_documents` holds context snippets / excerpts (≤ 10 entries, each ≤ 1000 chars) and `templates` holds prompt-template strings (≤ 20 entries, each ≤ 500 chars). The RAG & Generation Service consumes this text **directly** when assembling the system prompt (generation-flow step 5); there is nothing to resolve, look up, or own across a service boundary, and no risk of dangling references. Cardinality and per-element length are enforced primarily at the API layer (`max=10`/`max=20`, `dive,min=1`); the DB adds defense-in-depth CHECKs: `chk_context_documents_max_10` / `chk_templates_max_20` (`cardinality(…) <= N`; `cardinality('{}')` is 0, so the empty array is allowed), and `chk_context_documents_no_nulls` / `chk_templates_no_nulls`, which reject any array containing a `NULL` element — PostgreSQL's `NOT NULL` column modifier does not propagate into array elements, so this must be enforced explicitly.

#### `user_notification_preferences`

```sql
CREATE TABLE user_notification_preferences (
  user_id           uuid NOT NULL,
  tenant_id         uuid NOT NULL,                          -- (LLD addition, for RLS)
  event_type        text NOT NULL,                          -- e.g. 'tender_assigned', 'approval_needed'
  channels          text[] NOT NULL DEFAULT '{}',           -- ["email","push","slack"]; '{}' = explicitly muted for this event type
  urgency_threshold urgency_threshold_level NOT NULL DEFAULT 'any', -- ENUM (replaces CHECK)
  record_version    bigint NOT NULL DEFAULT 1 CHECK (record_version > 0),
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  deleted_at        timestamptz,
  CONSTRAINT user_notification_preferences_pkey    PRIMARY KEY (user_id, tenant_id, event_type), -- soft-delete is final: service UPDATEs deleted_at, never re-inserts
  CONSTRAINT fk_user_notification_preferences_user FOREIGN KEY (user_id, tenant_id)
                                                       REFERENCES users(id, tenant_id) ON DELETE CASCADE,
  CONSTRAINT chk_channels_max_4    CHECK (cardinality(channels) <= 4), -- (rev 0.30) actual expression is `cardinality(channels) <= 4`, not `array_length`-based; behaviorally equivalent
  CONSTRAINT chk_channels_no_nulls CHECK (array_position(channels, NULL::text) IS NULL)
);

-- Indexes
CREATE INDEX idx_user_notif_prefs_tenant ON user_notification_preferences (tenant_id);
CREATE INDEX idx_user_notif_event        ON user_notification_preferences (event_type);
CREATE INDEX idx_user_notif_active       ON user_notification_preferences (user_id, event_type)
                                           WHERE deleted_at IS NULL; -- partial: skips soft-deleted rows
```

**Soft-delete semantics (Option A):** `(user_id, event_type)` is the natural PK and soft-delete is treated as final. The service layer always `UPDATE … SET deleted_at = now()` rather than `DELETE`, and never re-inserts a row for the same pair. To "restore" a preference the service clears `deleted_at` (sets it back to `NULL`) via an explicit reactivation path — it does not insert a new row. This keeps the PK simple and avoids the unique-constraint conflict that would arise from re-inserting after a soft-delete.

`channels` entries are validated against `{email, push, slack, teams}` in the service layer. An empty array `'{}'` is **explicitly permitted** and means the user has muted that event type across all channels — it is distinct from a missing row (no preference recorded) and must be interpreted as opted-out by the Notification Service. To re-enable notifications the client sends a non-empty channels array; to mute, it sends `[]`. Deleting the preference row entirely resets to the tenant default. `event_type` is an open vocabulary aligned with the Notification Service's catalogue (HLD §10.4) — it is not constrained by a CHECK so new notification types can be added without a User Profile migration.

#### `user_emails` *(HLD §7.1 lists this table; schema defined here)*

The HLD database topology (§7.1) lists `user_emails` among the `user_profile` tables but does not give its DDL. This LLD defines it as the secondary/historical email index used for federated-identity email matching and email-change history:

```sql
CREATE TABLE user_emails (
  id           uuid NOT NULL DEFAULT gen_random_uuid(),
  user_id      uuid NOT NULL,
  tenant_id    uuid NOT NULL,
  email        citext NOT NULL,
  is_primary   boolean NOT NULL DEFAULT false,
  verified_at  timestamptz,                        -- NULL = unverified; non-NULL = timestamp of verification (replaces verified boolean)
  source       email_source NOT NULL DEFAULT 'local', -- how the email was added: local | sso | import | admin
  record_version bigint NOT NULL DEFAULT 1 CHECK (record_version > 0),
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  deleted_at     timestamptz,
  CONSTRAINT user_emails_pkey            PRIMARY KEY (id),
  CONSTRAINT fk_user_emails_user         FOREIGN KEY (user_id, tenant_id)
                                             REFERENCES users(id, tenant_id) ON DELETE CASCADE,
  CONSTRAINT chk_primary_must_be_verified CHECK (NOT is_primary OR verified_at IS NOT NULL) -- primary email must be verified
);

-- Indexes
CREATE INDEX idx_user_emails_user_tenant       ON user_emails (user_id, tenant_id);             -- covers user_id-only lookups via left-prefix; FK check and join performance
CREATE INDEX idx_user_emails_primary_lookup    ON user_emails (user_id, tenant_id, is_primary, deleted_at, verified_at DESC)
                                                 WHERE is_primary = true AND deleted_at IS NULL; -- covers sync_primary_email Case 2 fallback SELECT; makes it constant-time
CREATE UNIQUE INDEX uq_user_emails_active ON user_emails (tenant_id, email)
                                            WHERE deleted_at IS NULL;                       -- allows email reuse after soft-delete; historical rows retained
CREATE UNIQUE INDEX user_emails_primary_idx ON user_emails (user_id, tenant_id)
                                            WHERE is_primary = true AND deleted_at IS NULL; -- enforces at most one active primary email per user
```

**Correction (rev 0.30):** this index is named `user_emails_primary_idx` and keyed on `(user_id, tenant_id)`, not `uq_user_primary_email` on `user_id` alone as previously documented (`internal/adapter/outbound/postgres/migrations/000001_schema.up.sql:237,241`).

Rationale: federated JIT (HLD §8.2.4 / §5.3) matches an incoming SSO identity to an existing user "from email match". A dedicated table lets a user carry more than one verified address (corporate alias migrations) and records which address each row matched on. The primary address is mirrored back onto `users.email`. This is flagged in §16 as confirm-with-product, since the HLD does not detail multi-email semantics.

#### `processed_events` (consumer idempotency, HLD §9.3)

```sql
CREATE TABLE processed_events (
  event_id     uuid NOT NULL,                     -- rev 0.55: uuid (was text) — platform-events' inbox only records UUID envelope IDs and rejects anything else; same shape as the inbox package's own 001_create_processed_events
  consumer     text NOT NULL,
  processed_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (event_id, consumer)               -- composite: same event may be processed by different consumers; this PK is the table's sole job (idempotency), so there is no event_type column — it is never queried and would only add write overhead per consumed event
);

CREATE INDEX processed_events_processed_at_idx ON processed_events (processed_at); -- (rev 0.31: actual name; prevents full table scan on the 24h in-process maintenance sweep, §13 — not a CronJob, and not hourly)
```

Used by the inbound SQS consumers (§7.1) through platform-events' `inbox` package (rev 0.55) — this service writes no SQL against the table itself. **Idempotency pattern:** each consumer wraps its handler in `inbox.Handler` over an `inbox.Store` for its consumer name (`user_event_consumer`, `delegation_events_consumer`): check the ledger (`IsProcessed`), run the handler, and record the id (`MarkProcessed`, `INSERT … ON CONFLICT DO NOTHING`) only after the handler returns nil. A crash between the handler and the record replays the handler, which is idempotent (`ScrubTenant`, `ClearDelegatePointer`); `inbox.Store.Process` (claim in the handler's own transaction) is not used because both handlers run their own transactions and `ScrubTenant` also deletes S3 objects. A non-UUID envelope id cannot be deduplicated: `inbox.Handler` returns an error, so the message is retried and then dead-lettered (`WithDLQForwarding` past `SQS_MAX_RECEIVE_COUNT`, §7.1). A duplicate increments `platform_duplicate_messages_total{queue,event_type}` (inbox) and `iam_user_profile_processed_events_duplicates_total{consumer}` (§11.2).

**Pruning:** the 24 h in-process maintenance sweep (`runMaintenanceSweep`, §13 — not a CronJob) calls `inbox.Store.Prune(PROCESSED_EVENTS_TTL_DAYS, 1000)` for each consumer; the library deletes that consumer's expired rows in batches until none remain, so no single statement holds locks for long. `PROCESSED_EVENTS_TTL_DAYS` (default 8) must stay strictly above the 7-day SQS retention (PE-1). The outbox tables (`outbox_events`, `outbox_dead_letters`) are **not** hand-written — they are created by `outbox.ApplySchema` at startup (HLD §7.3 note, §9.2); published rows are pruned by `outbox.Runner.PrunePublished(OUTBOX_RETENTION_DAYS)` from the same daily sweep, and `outbox_dead_letters` is retained for manual inspection (alerted on, §11.2).

### 4.3 Row-Level Security

Per HLD §7.2 (Layer 2), every tenant-scoped table carries an RLS policy keyed on the `app.tenant_id` GUC, which `platform-pgcommon` injects transaction-locally (`SET LOCAL`) under PgBouncer transaction-pooling mode. The connection role lacks `BYPASSRLS`. The `true` (missing-ok) flag on `current_setting('app.tenant_id', true)` is critical: without it, any connection that hasn't had the GUC set (e.g. a raw `psql` session, a misconfigured pool, or a direct admin query outside `RunInTx`) would raise an error rather than silently returning `NULL`. With `missing_ok = true`, an unset GUC evaluates to `NULL`, which makes `tenant_id = NULL::uuid` always false — so the policy denies all rows rather than erroring or, worse, allowing everything. This is the correct fail-closed behaviour.

```sql
ALTER TABLE users                          ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_availability              ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_llm_preferences           ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_notification_preferences  ENABLE ROW LEVEL SECURITY;
ALTER TABLE user_emails                    ENABLE ROW LEVEL SECURITY;

-- FORCE RLS: enforces policies even for the table owner, preventing accidental bypass
-- if role assignments change or a superuser-adjacent role is granted in future.
ALTER TABLE users                          FORCE ROW LEVEL SECURITY;
ALTER TABLE user_availability              FORCE ROW LEVEL SECURITY;
ALTER TABLE user_llm_preferences           FORCE ROW LEVEL SECURITY;
ALTER TABLE user_notification_preferences  FORCE ROW LEVEL SECURITY;
ALTER TABLE user_emails                    FORCE ROW LEVEL SECURITY;

-- DEFAULT DENY: strip all PUBLIC privileges so no accidental access path can exist.
-- The application role (user_profile_app) is granted only what it needs explicitly.
REVOKE ALL ON users                         FROM PUBLIC;
REVOKE ALL ON user_availability             FROM PUBLIC;
REVOKE ALL ON user_llm_preferences          FROM PUBLIC;
REVOKE ALL ON user_notification_preferences FROM PUBLIC;
REVOKE ALL ON user_emails                   FROM PUBLIC;

-- ── Audit logging on policy violations ──────────────────────────────────────
-- PostgreSQL RLS has no native violation callback; the USING clause simply
-- filters rows. We intercept suspicious cases (GUC not set, or GUC set to a
-- non-matching tenant) in a SECURITY DEFINER helper that logs to rls_violation_log
-- before returning false. Normal queries (correct GUC, matching tenant) pay only
-- the cost of the uuid comparison — the log branch is never entered.

CREATE TABLE IF NOT EXISTS rls_violation_log (
  id               bigserial   PRIMARY KEY,
  table_name       text        NOT NULL,
  row_tenant_id    uuid,                    -- (rev 0.33: nullable, not NOT NULL as previously documented) tenant_id of the row that was blocked
  app_tenant_id    uuid,                    -- value of app.tenant_id GUC (NULL if not set / malformed)
  violation_type   text        NOT NULL,    -- 'missing_or_invalid_guc' | 'cross_tenant_access' | 'missing_primary_email'
  user_id          uuid,                    -- subject user where applicable (enables fast indexed dedup)
  session_role     text        DEFAULT SESSION_USER,             -- (rev 0.33: nullable, not NOT NULL as previously documented)
  client_addr      inet        DEFAULT inet_client_addr(),       -- network origin of the session
  application_name text        DEFAULT current_setting('application_name', true), -- identifies misbehaving service
  query_text       text,       -- populated explicitly in INSERT (not as column DEFAULT — avoids evaluating current_query() on every row)
  occurred_at      timestamptz NOT NULL DEFAULT now(),
  exported_at      timestamptz              -- (rev 0.64) set when runRLSViolationExporter claims the row; NULL = not yet counted in iam_rls_violations_total
);
CREATE INDEX rls_violation_log_unexported_idx ON rls_violation_log (id) WHERE exported_at IS NULL;  -- the exporter's claim scan (§11.2)

CREATE INDEX idx_rls_violation_log_dedup
  ON rls_violation_log (user_id, row_tenant_id, violation_type, occurred_at DESC)
  WHERE user_id IS NOT NULL; -- partial: only indexes rows where user_id is set (dedup path)

-- RLS is permanently DISABLED on this table to prevent recursion:
-- rls_check_tenant() is SECURITY DEFINER and writes here; if this table
-- ever gained an RLS policy the INSERT inside the function would re-invoke
-- the policy, causing infinite recursion or silent failure.
-- This is intentional and must never be changed.
ALTER TABLE rls_violation_log DISABLE ROW LEVEL SECURITY;
ALTER TABLE rls_violation_log NO FORCE ROW LEVEL SECURITY; -- (rev 0.33: also asserted explicitly, not just implied by DISABLE)

CREATE INDEX rls_violation_log_occurred_at_idx ON rls_violation_log (occurred_at); -- (rev 0.33: actual name) pruning-sweep range scan (§13, in-process — not a CronJob)

-- Correction (rev 0.33): grants on rls_violation_log are NOT restricted to
-- "INSERT only for user_profile_app" as previously documented here — the
-- as-built dev init script (scripts/init-db.sql) grants user_profile_app a
-- blanket SELECT/INSERT/UPDATE/DELETE on every table the migrator creates via
-- ALTER DEFAULT PRIVILEGES FOR ROLE user_profile_migrator (rev 0.61), with no
-- table-specific carve-out for this one;
-- production grants for the app role are provisioned outside this repo
-- (Terraform), which this LLD does not have visibility into either way.
-- The one grant that IS explicit and checkable is admin_readonly's SELECT
-- access (below).

-- Correction (rev 0.33): the actual implementation is THREE functions, not
-- one — app_tenant_id() (GUC parsing), log_rls_violation() (sampled audit
-- INSERT), and rls_check_tenant() (the policy predicate, which calls the
-- other two). The previous single-function design with an inlined
-- "fast path / slow path" split does not match the as-built migration
-- (internal/adapter/outbound/postgres/migrations/000001_schema.up.sql)
-- — there is no fast-path optimisation that skips a function call on the
-- common case; every check calls app_tenant_id().

-- app_tenant_id(): STABLE (not just STRICT) SECURITY DEFINER. Reads the GUC
-- set by the pgcommon GUC bridge; fail-closed to NULL on any error
-- (malformed UUID, GUC unset). Declared early in 000001_schema.up.sql
-- because the RLS policies later in the same file need it to already exist.
CREATE OR REPLACE FUNCTION app_tenant_id() RETURNS uuid
LANGUAGE plpgsql STABLE SECURITY DEFINER
SET search_path = pg_catalog AS $$
DECLARE v text;
BEGIN
  v := current_setting('app.tenant_id', true);
  IF v IS NULL OR v = '' THEN RETURN NULL; END IF;
  RETURN v::uuid;
EXCEPTION WHEN OTHERS THEN RETURN NULL;
END;
$$;

-- log_rls_violation(): SECURITY DEFINER, 1% sampled INSERT into
-- rls_violation_log. Swallows its own exceptions so a logging failure can
-- never abort the caller's transaction — a stricter guarantee than the
-- previously-documented single-function design provided.
CREATE OR REPLACE FUNCTION log_rls_violation(
  p_table_name text, p_row_tenant_id uuid, p_violation_type text
) RETURNS void
LANGUAGE plpgsql SECURITY DEFINER
SET search_path = public, pg_temp AS $$   -- pg_temp last: a session cannot shadow rls_violation_log with a temp table
BEGIN
  IF random() > 0.01 THEN RETURN; END IF;
  INSERT INTO rls_violation_log (table_name, row_tenant_id, app_tenant_id, violation_type, query_text)
  VALUES (p_table_name, p_row_tenant_id, app_tenant_id(), p_violation_type,
          -- quoted literals redacted: under PgBouncer's simple protocol the
          -- statement text carries interpolated PII; capped at 1000 chars
          left(regexp_replace(current_query(), '''(?:[^'']|'''')*''', '''?''', 'g'), 1000));
EXCEPTION WHEN OTHERS THEN
  NULL; -- logging failure must never abort the caller's transaction
END;
$$;

-- rls_check_tenant(): STABLE STRICT SECURITY DEFINER — the policy predicate
-- used in both USING and WITH CHECK (see the policy block below).
CREATE OR REPLACE FUNCTION rls_check_tenant(p_tenant_id uuid, p_table_name text)
RETURNS boolean
LANGUAGE plpgsql STABLE STRICT SECURITY DEFINER
SET search_path = public, pg_temp AS $$
DECLARE
  v_app uuid;
BEGIN
  v_app := app_tenant_id();
  IF v_app IS NULL THEN
    PERFORM log_rls_violation(p_table_name, p_tenant_id, 'missing_or_invalid_guc');
    RETURN false;   -- USING/WITH CHECK: false = row hidden / write rejected (fail-closed)
  END IF;
  IF p_tenant_id <> v_app THEN
    PERFORM log_rls_violation(p_table_name, p_tenant_id, 'cross_tenant_access');
    RETURN false;
  END IF;
  RETURN true;      -- USING/WITH CHECK: true = row visible / write allowed
END;
$$;

-- Only rls_check_tenant (running as the function owner) calls log_rls_violation,
-- so no other role needs EXECUTE; without this the app role could write forged
-- audit rows directly. rls_check_tenant stays executable (policies call it as
-- the querying role). Revoked from user_profile_app explicitly too, because
-- scripts/init-db.sql's default privileges grant it EXECUTE on every function.
REVOKE EXECUTE ON FUNCTION log_rls_violation(text, uuid, text) FROM PUBLIC;
REVOKE EXECUTE ON FUNCTION log_rls_violation(text, uuid, text) FROM user_profile_app; -- inside a DO block, only if the role exists

-- Retention: rls_violation_log is pruned by the 24 h in-process maintenance
-- sweep (MaintenanceSweeper.CleanOldRows, §13 — not a CronJob). Retain 30 days —
-- long enough for post-incident forensics. A row the exporter has not yet
-- counted (exported_at IS NULL) gets 7 more days' grace, so an exporter outage
-- cannot lose violations from iam_rls_violations_total. Batched to avoid lock
-- contention:
--   DELETE FROM rls_violation_log WHERE id IN (
--     SELECT id FROM rls_violation_log
--     WHERE occurred_at < $cutoff
--       AND (exported_at IS NOT NULL OR occurred_at < $cutoff - interval '7 days')
--     LIMIT 1000
--   );   -- repeated until a short batch

-- Performance note: rls_check_tenant() is called once per row during a scan.
-- For the hot POST /users:batch path (served from Valkey first) this is the cache-miss
-- fallback and the overhead is acceptable.
-- For heavy reporting scans or analytics on cold data, replace the function call
-- with the bare inline expression on those tables:
--   USING (tenant_id = current_setting('app.tenant_id', true)::uuid)
-- This trades per-row audit logging for scan speed; violations are then caught at
-- the service layer (structured logs on empty result sets) rather than at the DB level.

-- Explicit FOR ALL (the default when neither FOR SELECT/INSERT/UPDATE/DELETE
-- is stated) with BOTH a USING (read/visibility) and a WITH CHECK
-- (write/INSERT+UPDATE) clause. WITH CHECK is stated explicitly rather than
-- relying on Postgres's "omitted WITH CHECK falls back to USING" behaviour, so
-- that INSERTs (provisioning, §8.1/§8.2) and UPDATEs are constrained to the
-- caller's tenant — a row can never be written with a foreign tenant_id.
--
-- Correction (rev 0.33): the policy is named "<table>_rls" per table
-- (users_rls, user_availability_rls, ...), not one shared "tenant_isolation"
-- name — and WITH CHECK calls rls_check_tenant(...) IDENTICALLY to USING, not
-- a bare current_setting(...) expression as previously documented. This is a
-- real behavioral difference, not cosmetic: the previous WITH CHECK bypassed
-- log_rls_violation entirely, meaning a rejected cross-tenant INSERT/UPDATE
-- would never be recorded in rls_violation_log. As-built, write-side
-- violations ARE logged, the same as read-side ones.
CREATE POLICY users_rls ON users
  USING      (rls_check_tenant(tenant_id, 'users'))
  WITH CHECK (rls_check_tenant(tenant_id, 'users'));
-- identical USING/WITH CHECK policy (named "<table>_rls") on each of the
-- other four tenant-scoped tables: user_availability_rls, user_llm_preferences_rls,
-- user_notification_preferences_rls, user_emails_rls.

-- processed_events is NOT tenant-scoped (operational table) → no RLS,
-- accessed only by the consumer using the service role.
```

**Invariant: `tenant_id` is never NULL on any tenant-scoped table.** All five tables declare `tenant_id uuid NOT NULL`. This is a load-bearing constraint for RLS correctness: the policy `rls_check_tenant(tenant_id, ...)` compares `row_tenant_id = app_tenant` — if `tenant_id` were nullable, a `NULL` row value would make the comparison evaluate to `NULL` (not `false`), which PostgreSQL treats as not satisfying the `USING` clause, silently hiding the row. While that would still be fail-closed, it would mask a data-integrity bug rather than rejecting it. The `NOT NULL` constraint ensures any write that omits `tenant_id` is rejected at the column level before RLS is even evaluated, and the composite FK `FOREIGN KEY (user_id, tenant_id) REFERENCES users(id, tenant_id)` on child tables means no child row can exist without a valid `(user_id, tenant_id)` pair in `users`. This invariant must be preserved in all future migrations — adding a nullable `tenant_id` to any table, or removing `NOT NULL`, is a breaking RLS change.

Because the GUC is set with `SET LOCAL` inside `pgcommon.RunInTx` / `WithConn`, it is cleared at transaction end and cannot leak across the pooled backend connection between unrelated requests (HLD §7.2 step 3). Operator support tooling that must read across tenants uses the separate `admin_readonly` `BYPASSRLS` role and writes a `cross_tenant_access` audit event (HLD §7.2 Layer 3); the User Profile Service itself never uses that role — in particular it is **not** a valid `SYSTEM_DATABASE_URL` role (it is `NOLOGIN` and read-only, and the system pool must `UPDATE`; §4.4).

**Least-privilege role.** The service connects as a dedicated `user_profile_app` role that holds only `SELECT, INSERT, UPDATE, DELETE` on its own tables and **no DDL** (migrations run as a separate `user_profile_migrator` role at startup, §4.4), no `BYPASSRLS`, and no access to other services' schemas. This bounds the blast radius of a compromised connection to RLS-scoped data in this one database.

**`admin_readonly` BYPASSRLS role safety.** Operator support tooling uses a separate `admin_readonly` role (`NOLOGIN BYPASSRLS` — `NOLOGIN` because it is assumed via `SET ROLE`/connection pooling by operator tooling, never a direct login) for cross-tenant reads. This role is strictly read-only — it holds only `SELECT`, never `INSERT/UPDATE/DELETE`:

```sql
-- Correction (rev 0.33): the actual grant is an explicit per-table list, not
-- a blanket "ALL TABLES IN SCHEMA public" — narrower than previously
-- documented (internal/adapter/outbound/postgres/migrations/000001_schema.up.sql).
-- In production this role is provisioned by Terraform (CREATE ROLE + BYPASSRLS);
-- the migration re-asserts BYPASSRLS and attaches these grants idempotently,
-- skipping gracefully (RAISE NOTICE) if the migrator lacks the privilege to do so.
GRANT SELECT ON users, user_availability, user_llm_preferences,
                user_notification_preferences, user_emails
    TO admin_readonly;
GRANT SELECT ON rls_violation_log, processed_events TO admin_readonly;
-- No INSERT, UPDATE, DELETE — enforced at role level, not just convention.
```

Every session opened by `admin_readonly` writes a `cross_tenant_access` audit event (HLD §7.2 Layer 3). The role is never used by the application service itself and its usage is monitored separately from `rls_violation_log`.

**Provisioning writes and the RLS actor.** The internal provisioning endpoints (§5.3 #15–17) create or mutate a user under the *target* tenant. The Event Consumer therefore calls them with the target tenant's `x-tenant-id` and a reserved system principal `x-user-id` (the well-known UUID `00000000-0000-0000-0000-0000000000a1`, "iam-system"), so the GUC-bridge builds `GUCSet{UserID: system, TenantID: target}` — which passes `GUCSet.Validate()` (tenant present) and makes the INSERT's `WITH CHECK` succeed for the new row. The first `users` row for a brand-new tenant is written under that tenant's GUC; no row is ever inserted without a tenant context. The system principal is recognised only on `/api/v1/internal/*` routes (NetworkPolicy-restricted to in-mesh service callers, §10.2) and is rejected on public routes.

### 4.4 Migrations

Migrations live in `internal/adapter/outbound/postgres/migrations/` (embedded) and run via `platform-pgcommon`'s `migrate.Runner` at startup (`postgres.RunMigrations` → `Runner{FS, DSN, Logger}.Up(ctx)`, tracking table `pgcommon_migrations`) on `MIGRATION_DATABASE_URL` — a direct-Postgres DSN, required whenever `PG_BOUNCER_MODE=true` because the migration advisory lock is session-scoped. The runner bounds the lock wait with `Runner.LockTimeout` (default 30 s) to avoid long lock waits during deploys; no statement timeout is applied to migrations. **As built (rev 0.67+):** a single migration, `000001_schema` — the OOO activation index (§8.9a), `rls_violation_log.exported_at` (rev 0.64) and the rev 0.66 erasure-request trigger and SECURITY DEFINER hardening were folded into it, since nothing has been deployed. `outbox.ApplySchema` runs **first**, on the same DSN with its own tracking table, then the domain migrations. **Correction (rev 0.40): the migration history is now a single file.** `000001_schema.up.sql`/`.down.sql` contain the entire schema — extensions, ENUMs, `app_tenant_id()`, all seven tables (including `signature_erasure_pending`, `last_idp_sync_at`, and `signature_version_id` directly on the initial `CREATE TABLE users`), all indexes (`idx_users_sig_erasure` is a plain `CREATE INDEX`, not `CREATE INDEX CONCURRENTLY`), trigger functions/attachments, RLS, and the `admin_readonly` role, in that order. There is no separate `000002`–`000006` any more, and no `archive/` directory (this service has never been deployed, so there is no rolling-upgrade history across the old six files worth preserving). Migrations are forward-only and additive where possible; once a real deployment exists, column drops should be split across two releases (deprecate-then-drop) to stay compatible with rolling deploys of 3–10 replicas — not a constraint that applied to this consolidation, since nothing has ever been deployed against the six-file layout it replaces.

**Rollback onto a newer schema (rev 0.59).** Old and new pods share one schema during every rolling update, and `helm rollback` / `--atomic` runs the previous image against the newer schema, so **migrations must be expand/contract**: additive first, destructive changes only once no running image needs the old shape. When the recorded version is newer than every migration the image embeds (and the schema is not dirty), `RunMigrations` logs a warning and continues instead of failing on `ErrVersionNotInSource` (which crash-looped the rollback); a foreign or dirty version still fails startup. `outbox.ApplySchema` gets the same tolerance for platform-events' own tables.

**RLS safety during migrations.** `user_profile_migrator` owns the tables and therefore would normally bypass RLS — but `FORCE ROW LEVEL SECURITY` (§4.3) overrides ownership bypass, so policies apply to the migrator role too. To prevent migrations from being blocked by their own RLS policies (e.g. a `SELECT` needed for a data migration with no `app.tenant_id` GUC set), the migrator role is granted `BYPASSRLS` explicitly and narrowly:

```sql
-- Granted only to the migrator role, never to the application role.
-- Correction (rev 0.33): this is not a repo migration statement — it lives
-- in the dev-only scripts/init-db.sql (production provisions the role via
-- Terraform, mirroring admin_readonly above), and it grants CREATEROLE
-- alongside BYPASSRLS, not BYPASSRLS alone: the migrator needs CREATEROLE
-- so 000001_schema's admin_readonly block can self-provision the role in
-- environments where Terraform hasn't already (dev/CI).
ALTER ROLE user_profile_migrator NOSUPERUSER BYPASSRLS CREATEROLE;
-- and the app role, created by the same script (rev 0.61):
ALTER ROLE user_profile_app NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE;
```

The application role (`user_profile_app`) is **not** granted `BYPASSRLS` — it always operates under RLS. **Correction (rev 0.33): this invariant is verified by Go integration tests, not a standalone CI-pipeline SQL check** — `test/postgres/rls_test.go`'s `TestAppRoleLacksBypassRLS` and `TestRLSForceEnabledOnTenantTables` (run via `make test-postgres`, part of `make ci`) assert it on every run against a real Postgres (testcontainers). The previously-documented SQL sample below also queried a nonexistent `pg_tables.forcerls` column — `pg_tables` has no such column; the actual tests correctly query `pg_class.relrowsecurity`/`pg_class.relforcerowsecurity`:

```sql
-- Equivalent to what TestAppRoleLacksBypassRLS asserts:
SELECT rolname, rolbypassrls, rolsuper
FROM pg_roles
WHERE rolname = 'user_profile_app';
-- must show rolbypassrls = false, rolsuper = false

-- Equivalent to what TestRLSForceEnabledOnTenantTables asserts (note: pg_class,
-- not pg_tables — pg_tables has no forcerowsecurity-equivalent column):
SELECT c.relname, c.relrowsecurity, c.relforcerowsecurity
FROM pg_class c
WHERE c.relname IN ('users','user_availability','user_llm_preferences',
                     'user_notification_preferences','user_emails');
-- must show rowsecurity = true AND forcerowsecurity = true for all five —
-- and, for rls_violation_log specifically, both must be false (RLS must stay
-- disabled there to avoid the log-recursion described above).
```

If either query returns rows the migration pipeline fails and the deploy is blocked.

**System pool (`sysPool`, BYPASSRLS).** Cross-tenant work cannot run under the request-scoped RLS pool: the OOO expiry/activation sweeps (§8.9, §8.9a), the inbound-delegate sweeps, the compliance gauge exporters (`runProvisionalStaleExporter`, `runSignatureErasurePendingExporter`) and the signature-erasure reconciler (§13) enumerate rows across every tenant. They use a second `*pgcommon.Pool` built from `SYSTEM_DATABASE_URL` — a role with `BYPASSRLS` **that can write** (`user_profile_migrator`, or a dedicated role with `UPDATE` on `users` and `rls_violation_log`; the reconciler's flag clear, the OOO sweeps and the RLS export all `UPDATE` through this pool, so the read-only `NOLOGIN` `admin_readonly` is **not** valid here) — via `postgres.SystemPoolConfig`: no `GUCProvider`, `PGBouncerMode` forced `true`, `MinConns` 0 unless `PG_MIN_CONNS` is set, the app pool's sizing and `PG_STATEMENT_TIMEOUT`/`PG_LOCK_TIMEOUT`, and `PoolName = "system"` so its `platform_db_*` series stay separate (rev 0.57). **`SYSTEM_DATABASE_URL` is required outside dev** (rev 0.57): `validateRequiredEnv` (server) and `cmd/reconciler` refuse to start without it, because the dev fallback — the RLS-scoped app DSN — makes every cross-tenant query silently return zero rows with no error and no alert. Helm passes it from the Secret (`envFromSecret`); locally `.env-example`/docker-compose point it at `user_profile_migrator`. `/readyz` checks it separately (`pool.Health`, reported `degraded` without failing). **Startup role posture (`checkPoolRoles`, rev 0.61/0.66):** `cmd/server` reads each pool's role attributes (`pgadapter.PoolRolePosture`) and refuses to start if the **app** role bypasses RLS (superuser or `BYPASSRLS`, any environment), or — outside dev, or whenever `SYSTEM_DATABASE_URL` is set — if the **system** role cannot bypass RLS or lacks `UPDATE` (`RolePosture.CanWrite`); in dev with `SYSTEM_DATABASE_URL` unset those two are warnings. `cmd/reconciler` checks its system pool the same way. In prod/staging every Postgres DSN must also carry `sslmode=require|verify-ca|verify-full` (§12).

**RLS integration tests (run in CI against a real PostgreSQL instance via `testcontainers`).** These three cases must pass after every migration:

```sql
-- Case 1: Missing GUC → fail-closed (0 rows, no error)
RESET app.tenant_id;
SELECT count(*) FROM users;
-- expect: 0

-- Case 2: Cross-tenant write → rejected
SET LOCAL app.tenant_id = 'aaaaaaaa-0000-0000-0000-000000000001';
INSERT INTO users (id, tenant_id, email, ...) VALUES (gen_random_uuid(), 'bbbbbbbb-0000-0000-0000-000000000002', ...);
-- expect: ERROR (new row violates WITH CHECK policy)

-- Case 3: Malformed GUC → fail-closed (0 rows, no error — EXCEPTION handler catches bad cast)
SET LOCAL app.tenant_id = 'not-a-uuid';
SELECT count(*) FROM users;
-- expect: 0
```

These are the canonical fail-closed tests that validate the `rls_check_tenant` function, the `EXCEPTION` guard, and the `WITH CHECK` constraint together. They live in `test/postgres/rls_test.go` and run as part of the repository integration-test suite (separated from the adapter package tests so the RLS suite can be invoked independently via `go test ./test/postgres/...` without pulling in the full adapter package, and skipped by default in fast unit-test runs via build tag).

### 4.5 Triggers — `updated_at` and optimistic-lock version

`updated_at` and `record_version` are maintained by the database, not by application code, so every write path (including the rare direct/operator UPDATE) keeps them correct and the §9.1 optimistic-concurrency guard is reliable.

The trigger carries a `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard so it fires **only when a row actually changes**. This matters for the provisioning upsert (§5.4 #15): a replayed at-least-once event whose `COALESCE` produces an identical row writes nothing, so `record_version` does not churn and a concurrent optimistic-lock holder is never spuriously invalidated.

```sql
CREATE OR REPLACE FUNCTION touch_row() RETURNS trigger AS $$
BEGIN
  NEW.updated_at := now();
  NEW.record_version := OLD.record_version + 1;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- WHEN guard: skip no-op UPDATEs entirely (no updated_at move, no version bump).
-- (rev 0.30: trigger names corrected to the as-built `<table>_touch_row` form)
CREATE TRIGGER users_touch_row        BEFORE UPDATE ON users
  FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*) EXECUTE FUNCTION touch_row();
CREATE TRIGGER user_availability_touch_row BEFORE UPDATE ON user_availability
  FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*) EXECUTE FUNCTION touch_row();
CREATE TRIGGER user_llm_preferences_touch_row BEFORE UPDATE ON user_llm_preferences
  FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*) EXECUTE FUNCTION touch_row();
CREATE TRIGGER user_notification_preferences_touch_row BEFORE UPDATE ON user_notification_preferences
  FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*) EXECUTE FUNCTION touch_row();
CREATE TRIGGER user_emails_touch_row  BEFORE UPDATE ON user_emails
  FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*) EXECUTE FUNCTION touch_row();

-- (rev 0.66) Stamps users.signature_erasure_requested_at when the erasure flag
-- flips true — on every path that sets it (SoftDelete, signature removal via
-- Update) — and clears it with the flag. The stale-erasure gauge (§11.2)
-- measures from it; updated_at was reset by any later profile write, which hid
-- stuck erasures. BEFORE trigger on the same UPDATE: adds no row version.
CREATE OR REPLACE FUNCTION track_signature_erasure() RETURNS trigger AS $$
BEGIN
  IF NEW.signature_erasure_pending AND NOT OLD.signature_erasure_pending THEN
    NEW.signature_erasure_requested_at = now();
  ELSIF NOT NEW.signature_erasure_pending THEN
    NEW.signature_erasure_requested_at = NULL;
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER users_track_signature_erasure
  BEFORE UPDATE OF signature_erasure_pending ON users
  FOR EACH ROW EXECUTE FUNCTION track_signature_erasure();

-- Invariant: users.email must always equal the email of the active primary row
-- in user_emails (is_primary = true AND deleted_at IS NULL), or NULL if none exists.
-- This trigger is the sole enforcement point for that invariant.
--
-- Fires AFTER so the user_emails row is already committed and visible.
CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
DECLARE
  next_email text;
BEGIN
  -- Case 1: row is (or becomes) the active primary → push email to users.
  IF NEW.is_primary = true AND NEW.deleted_at IS NULL THEN
    UPDATE users
    SET    email = NEW.email
    WHERE  id        = NEW.user_id
      AND  tenant_id = NEW.tenant_id
      AND  email IS DISTINCT FROM NEW.email;  -- skip no-op write; avoids WAL churn

  -- Case 2: row was primary but is now demoted or soft-deleted → find next primary.
  ELSIF OLD.is_primary = true AND (NEW.is_primary = false OR NEW.deleted_at IS NOT NULL) THEN

    -- Single SELECT: returns NULL into next_email if no active primary exists.
    -- idx_user_emails_primary_lookup covers this query (see index block below).
    -- ORDER BY verified_at DESC NULLS LAST: deterministic; prefers most recently verified.
    SELECT email INTO next_email
    FROM   user_emails
    WHERE  user_id    = NEW.user_id
      AND  tenant_id  = NEW.tenant_id
      AND  is_primary = true
      AND  deleted_at IS NULL
    ORDER BY verified_at DESC NULLS LAST
    LIMIT 1;
    -- next_email is NULL when no successor exists (LIMIT 1 on empty result sets NULL).

    -- Guard: skip write if value would not change (avoids unnecessary WAL entry).
    UPDATE users
    SET    email = next_email
    WHERE  id        = NEW.user_id
      AND  tenant_id = NEW.tenant_id
      AND  email IS DISTINCT FROM next_email;

    -- NULL email semantics:
    -- users.email = NULL means the system has no valid primary email for this user.
    -- This is intentional and must be treated as an alert condition, NOT as "unknown"
    -- or a value to silently skip. Do not COALESCE to the old value — that would hide
    -- the inconsistency. Downstream code must handle NULL email explicitly.
    --
    -- Data-quality alert: deduplicated over a 5-minute window per user to prevent
    -- flooding when multiple rapid updates occur on the same row.
    -- NOTE: logged to rls_violation_log for now (semantic mismatch — data quality vs
    -- RLS violation); extract to data_quality_alerts table in a future migration.
    IF next_email IS NULL THEN
      INSERT INTO rls_violation_log (violation_type, app_tenant_id, row_tenant_id, user_id, table_name, query_text)
      SELECT 'missing_primary_email', NULL, NEW.tenant_id, NEW.user_id, 'user_emails',
             format('user_id=%s lost its last primary email', NEW.user_id)
      WHERE NOT EXISTS (
        SELECT 1 FROM rls_violation_log
        WHERE  violation_type = 'missing_primary_email'
          AND  user_id        = NEW.user_id           -- indexed equality; avoids LIKE scan
          AND  row_tenant_id  = NEW.tenant_id
          AND  occurred_at    > now() - interval '5 minutes'
      );
    END IF;
  END IF;
  RETURN NULL;
END;
$$ LANGUAGE plpgsql;

-- (rev 0.30) Split into an INSERT trigger and an UPDATE trigger — see
-- correction note below for why a single AFTER INSERT OR UPDATE trigger
-- with an OLD-referencing WHEN clause does not deploy.
CREATE TRIGGER user_emails_sync_primary_insert
  AFTER INSERT ON user_emails
  FOR EACH ROW EXECUTE FUNCTION sync_primary_email();

CREATE TRIGGER user_emails_sync_primary_update
  AFTER UPDATE OF is_primary, email, deleted_at ON user_emails
  FOR EACH ROW
  WHEN (
    NEW.is_primary IS DISTINCT FROM OLD.is_primary OR
    NEW.email      IS DISTINCT FROM OLD.email      OR
    NEW.deleted_at IS DISTINCT FROM OLD.deleted_at
  )
  EXECUTE FUNCTION sync_primary_email();
```

**Correction (rev 0.30): the single `trg_sync_primary_email AFTER INSERT OR UPDATE ...` trigger shown above in prior revisions would not deploy.** `OLD` does not exist for a pure `INSERT` event, so a `WHEN` clause referencing `OLD.*` on a trigger that fires on `AFTER INSERT OR UPDATE` fails at `CREATE TRIGGER` time in PostgreSQL. The as-built migration (`internal/adapter/outbound/postgres/migrations/000001_schema.up.sql:380-390`) necessarily splits it into two triggers on the same `sync_primary_email()` function, shown above: `user_emails_sync_primary_insert` fires unconditionally on every `INSERT` (a newly-inserted primary row has no prior state to compare against — Case 1 always applies or is a no-op), and `user_emails_sync_primary_update` fires on `UPDATE OF is_primary, email, deleted_at` with the original `OLD`-referencing `WHEN` guard, which is valid there. The `touch_row` trigger names are also corrected above to their as-built `<table>_touch_row` form (e.g. `users_touch_row`, not `trg_touch_users`).

(The `WHEN` clause compares `OLD.*`/`NEW.*` *before* the trigger runs, so it sees the row as the UPDATE statement proposes it — `updated_at` has not yet been touched, so an otherwise-identical row correctly evaluates as not-distinct and the trigger is skipped. Mutations always change at least one business column, so they always fire.) All five domain tables now carry `updated_at` and `record_version`, maintained automatically by `touch_row()`. Because the version bump happens in a `BEFORE UPDATE` trigger, the §9.1 guard (`WHERE id=$1 AND record_version=$2`) compares against the pre-update value and the new value is written atomically in the same statement.

`sync_primary_email` fires on `INSERT`, and on `UPDATE OF is_primary, email, deleted_at` restricted by a `WHEN` guard to the three columns that affect primary-email semantics (`verified_at` changes, for example, do not fire it) — skipping invocations where the column value did not actually change, preventing redundant function calls on no-op updates. Two cases are handled: **Case 1** — the row is or becomes the active primary: `users.email` is updated to `NEW.email`, guarded by `IS DISTINCT FROM` to skip no-op writes and avoid WAL churn. **Case 2** — the row was primary but is now demoted or soft-deleted (UPDATE only, since it depends on `OLD`): the trigger selects the next candidate `ORDER BY verified_at DESC NULLS LAST` for deterministic behaviour (the most recently verified active address wins; `NULLS LAST` handles unverified addresses). The fallback `UPDATE` is also guarded by `IS DISTINCT FROM` to skip writes where the value wouldn't change. If no remaining primary exists (`next_email IS NULL`), `users.email` becomes `NULL` and a `missing_primary_email` record is written to `rls_violation_log` for monitoring. Concurrency safety is guaranteed by the `user_emails_primary_idx` partial unique index — two concurrent promotions cannot both succeed. The `tenant_id` guard on the `UPDATE users` prevents cross-tenant writes. The function returns `NULL` (correct for `AFTER` row triggers).

---

## 5. API Contract

### 5.1 Conventions

- **API version** in the path: all routes are under `/api/v1`. Breaking changes ship under a new prefix (`/api/v2`) with both served during a deprecation window; additive, backward-compatible changes stay on `v1`. The endpoint catalogue (§5.3) and specs write paths **in full** (`/api/v1/...`) so every row is unambiguous and copy-paste-exact.
- All routes sit behind `gincommon.DefaultMiddlewares`, whose exact order is `PanicRecovery → RequestID → Tracing → CorrelationHeaders → Metrics → Logging → RequireAuth → ContextMiddleware` (verified against the library — see §3.3.1), followed by the GUC-bridge middleware shown in HLD §15.3 main.go. `/healthz` and `/readyz` are registered before auth.
- The service **trusts the gateway-injected headers** `x-user-id`, `x-tenant-id`, `x-tenant-roles` (mTLS guarantees they came from Envoy — HLD §4.3, §8.3). There is no JWT parsing in this service; `RequireAuth` only validates header presence/shape.
- Identity is never taken from the request body or path for authorization. `tenant_id` for every query is the GUC, not a parameter.
- Success responses: `Content-Type: application/json`. Error responses: `Content-Type: application/problem+json` (RFC 9457, implemented by `platform-gincommon/v2 pkg/problem` + `pkg/gincommon.AbortWithProblem`). Timestamps are RFC 3339 UTC. See §17 for the error taxonomy.
- **Input validation** is applied in the service layer before any write: `email` against RFC 5321 + RFC 5322 (max 254 chars total, local part ≤ 64 chars, no consecutive dots, no leading/trailing dot in local part, fully lowercase, ASCII domain, TLD ≥ 2 chars); `timezone` against the IANA tz database; `locale` against BCP-47; `preferred_model` against the model allow-list (§16); `channels` and `urgency_threshold` against their value sets; and `record_version`/`expected_version` for concurrency (§9.1). Free-text fields are length-capped — `display_name` ≤ 200, `job_title` ≤ 200, the OOO `note` ≤ 500; `credentials` is a `jsonb` key→value map merged on PATCH (≤ 32 keys; each key ≤ 64 chars, each value ≤ 64 chars; keys removed via `delete_credentials[]`); `context_documents` is an array of inline context snippets (≤ 10 entries, each ≤ 1000 chars) and `templates` an array of inline prompt strings (≤ 20 entries, each ≤ 500 chars). Validation failures return `422` with the specific code from §17. **This service validates but never normalises email** — the upstream (BFF → Keycloak → Event Consumer) must supply a fully-lowercase address.
- **Single-resource and mutation responses include `record_version` and `updated_at`** so clients can round-trip the optimistic-concurrency token (§9.1). Example: `GET /api/v1/users/:id` and the `PATCH`/`PUT` responses return `{ ..., "record_version": 7, "updated_at": "…" }`. The `POST /users:batch` entries use the same `UserResponse` shape (so they carry `record_version` too) but never include `availability` — the batch path reads only `users` (§6.2).
- Two route classes:
  - **Public/edge routes** (`/api/v1/users/...`) — reached by browsers/domain services through Envoy with full `x-*` headers.
  - **Internal routes** (`/api/v1/internal/...`) — reached only by other backend services on the mesh (Event Consumer, Delegation Service, RAG & Generation Service, Tender Service). Subject to mTLS + headers, never routed by the gateway (`ingress.blockedPathPrefixes`, §10.2), restricted to the NetworkPolicy `networkPolicy.internalCallers` allow-list (§13), require the `iam-system` role (`RequireSystemRole`), and authorized as described in §5.2.

### 5.2 Authorization rules per route

**Public routes.** A user may always read and write **their own** profile (`x-user-id == :id`). Reading **another** user's profile in the same tenant is permitted for any authenticated tenant member (the dashboard, assignee pickers, and override screens need display data); cross-tenant reads are impossible because RLS scopes every query to `app.tenant_id`. Writing another user's profile/preferences requires `tenant_admin` or `tenant_owner` (parsed from `x-tenant-roles` via `domain.ParseRoles`). The signature object is writable only by the owning user (an approver manages their own signature).

**Field-level read minimization (review L1).** A cross-user read (a same-tenant member reading *another* user via endpoint #1 or the batch #2) returns a **reduced projection** — `id`, `display_name`, `job_title`, `credentials`, `availability` (`status`/`ooo_from`/`ooo_until`/`delegate_user_id`), `email`, `status` — that serves the documented display use cases (dashboard header, assignee picker, override screen), but **`phone` is omitted**. `phone` is personal contact PII with no cross-user consumer in any documented flow, so it is returned **only** to the user themselves (`x-user-id == :id`) or to a `tenant_admin`/`tenant_owner`. RLS enforces the tenant boundary; this rule is the *intra-tenant* least-disclosure layer RLS does not provide (it is applied in the projection/serialization layer, keyed on the caller relationship, not the DB). The batch (#2) applies the same rule per entry (`canSeePhone`: the caller's own entry, or every entry for an admin, carries `phone`). (`credentials` and `email` are retained cross-user as directory-appropriate — `credentials` drives "who can approve," and email is the tenant directory contact — but if product wants those minimized too, the same relationship-keyed projection extends to them; the point is the field set is a recorded decision, not an unexamined default.)

**Internal routes (`/api/v1/internal/*`).** These are not user-facing and use a distinct authorization model:

- They are reachable only from in-mesh service callers admitted by the Helm `networkPolicy.internalCallers` allow-list (rev 0.66 — default `iam-event-consumer`, `iam-delegation`, `iam-org-membership` by `app.kubernetes.io/name`; it replaced `podSelector: {}`, which admitted every pod in the namespace; `[]` admits none). Because this service trusts the identity headers, any admitted pod can claim `iam-system` for any tenant, so the list must name only real internal callers — the RAG & Generation and Tender services, the callers of #13/#14, must be added per environment (they are not in the default). The public Envoy listener does not route `/internal/*`.
- The read endpoints (`/llm-context`, `/signature`) still carry the end user's `x-user-id`/`x-tenant-id` (e.g. the RAG & Generation Service forwards the calling user's identity per HLD §8.7) and run under that tenant's GUC.
- The write endpoints (`POST/PATCH/DELETE /internal/users`) are called by the Event Consumer with the **target tenant's** `x-tenant-id` and the reserved system principal `x-user-id` (`…00a1`, "iam-system"), establishing the RLS write actor described in §4.3. The system principal is accepted only on `/internal/*` and is rejected elsewhere.
- **The `llm-system` principal (rev 0.76).** The llm-workers Temporal workers call #13 with `x-user-id: llm-system`, `x-tenant-roles: llm-system` and the target tenant's `x-tenant-id`; the GUC bridge maps the id to the sentinel `…00d1`. `llm-system` is admitted **only** to `GET /api/v1/internal/users/:id/llm-context` (`llmSystemAllowedRoutes`, enforced by `RequireInternalCaller`) and is refused with `403` on every other internal route and, by `RejectLLMSystemPrincipal`, on every user-facing route — recognised by user id or role, so extra roles never widen it. The subject is the path `:id`. In the network they are admitted by the Helm `llmWorkersCaller` NetworkPolicy peer (pods `app.kubernetes.io/name: llm-workers` in namespace `llm-workers`), not by `internalCallers`.
- Endpoint #18 (`PUT /api/v1/internal/users/:id/availability`) is called by **the Delegation Service** (not the Event Consumer) under its own service-account identity, also with the target tenant's `x-tenant-id` (§2.3, §8.6, §8.8.18).

### 5.3 Endpoint catalogue

| # | Method & path | Purpose | AuthZ | Cached |
|---|---|---|---|---|
| 1 | `GET /api/v1/users/:id` | Profile incl. availability + delegate (dashboard header, HLD §10.5). **`phone` returned only to self or `tenant_admin`/`owner`; omitted for other same-tenant members** (review L1, §5.2 field-minimization) | self or same-tenant member (reduced projection) | yes |
| 2 | `POST /api/v1/users:batch` | **Hot endpoint** — many profiles in one call | same-tenant member | yes (Valkey) |
| 3 | `PATCH /api/v1/users/:id` | Update display_name, job_title, credentials, phone, timezone, locale. `credentials` is a key→value map **merged by key** (remove keys via `delete_credentials`, not by value) — see §5.4 (3). For `source='federated'` users, explicitly providing `display_name` or `job_title` in the body also sets the corresponding `_overridden` flag to `true`, preventing IdP overwrite on next SSO login (§8.2, §16 B5). | self, or tenant_admin/owner | invalidates |
| 4 | `GET /api/v1/users/:id/availability` | Availability/OOO detail | self or same-tenant member | yes |
| 5 | `PUT /api/v1/users/:id/availability` | Set availability/OOO + delegate pointer | self, or tenant_admin/owner | invalidates |
| 6 | `GET /api/v1/users/:id/llm-preferences` | LLM prefs | self, or tenant_admin/owner | yes |
| 7 | `PUT /api/v1/users/:id/llm-preferences` | Update LLM prefs | self | invalidates |
| 8 | `GET /api/v1/users/:id/notification-preferences` | Notification prefs (all event types) | self, or tenant_admin/owner | yes |
| 9 | `PUT /api/v1/users/:id/notification-preferences` | Replace notification prefs | self | invalidates |
| 10 | `POST /api/v1/users/:id/signature` | Request a presigned S3 upload URL for the signature image | self | — |
| 11 | `PUT /api/v1/users/:id/signature` | Confirm upload: store `signature_key` + `signature_image_hash` | self | invalidates |
| 12 | `DELETE /api/v1/users/:id/signature` | Remove signature | self, or tenant_admin/owner | invalidates |
| 20 | `POST /api/v1/internal/users:notification-context` | **Notification** (`notification-router`, `notification-dispatcher`, `notification-api`): batch recipient context — `{tenant_id, user_ids ≤ 100}` → per user `email` (primary or null; always present in JSON, never absent), `email_verified` (true exactly when `email` is non-null: `chk_primary_must_be_verified` makes every primary verified), `display_name`, `locale`, `status` (`active`/`disabled`/`deleted`), active `preferences[]` (`event_type`, `channels`, `urgency_threshold`); soft-deleted users included with `status=deleted`, `email=null`, `preferences=[]`; unknown IDs omitted silently; `tenant_id` must equal `x-tenant-id` (400 `tenant_mismatch`); `notification-system` or `iam-system`, `llm-system` refused; `notification-api` calls this endpoint (batch, up to 100 user IDs per request) for the U-9 single-user email suppression check (NA-OQ-1) and T-12 delivery-status check; also admitted: **`tender-departure`** (departure-export notify — resolves Tenant Owner email, I-22); registered as `` `/users\:notification-context` `` | service caller (`iam-system`) | no |
| 13 | `GET /api/v1/internal/users/:id/llm-context` | **RAG & Generation Service** personalised context (HLD §8.7, §10.2); **llm-workers** prompt layer 3 (rev 0.76) | service caller (`iam-system`), or `llm-system` — its only route | yes |
| 14 | `GET /api/v1/internal/users/:id/signature` | **Tender Service** signature URL for approval artifact (HLD §8.8) | service caller | yes |
| 15 | `POST /api/v1/internal/users` | **Event Consumer** provision/JIT-create user from auth event | service caller | invalidates |
| 16 | `PATCH /api/v1/internal/users/:id` | **Event Consumer** apply Keycloak-derived change (email change, etc.) | service caller | invalidates |
| 17 | `DELETE /api/v1/internal/users/:id` | **Event Consumer / lifecycle** soft-delete + PII scrub (HLD §8.9, §15) | service caller | invalidates |
| 18 | `PUT /api/v1/internal/users/:id/availability` | **Delegation Service**: on delegation **create**, sets `status:ooo` + the delegate (body key `delegate_user_id`; an unknown body key → `400 VALIDATION_FAILED`, rev 0.75) (§2.3, §8.6); on delegation **end**, clears the **delegate pointer only** (`delegate_user_id:null`, status/`ooo_until` untouched) — it never asserts `status:available` (the user's return is User-Profile-owned: §8.9 Path B `ooo_until` sweep or endpoint #5; review J2) | service caller | invalidates |
| 19 | `DELETE /api/v1/internal/users/:id/availability/delegate[?delegate_user_id=]` | **Delegation Service**: clear only the delegate pointer when a delegation ends/is cancelled/expires (status, OOO window and note kept; `204`, idempotent). With `delegate_user_id`, the clear is **conditional** — applied only while the pointer still names that delegate (UUIDs compared parsed, so case does not matter); on a mismatch nothing is written, no event is emitted and the answer is still `204`, so a late clear for delegation A cannot wipe the pointer delegation B set since. Without it → unconditional clear; a non-UUID value → `400 INVALID_ID` (rev 0.66/0.74/0.75; same `AvailabilityService.ClearDelegatePointer` as the `DelegationEnded` consumer, §7.1) | service caller (`iam-system`) | invalidates |

Public listing of users for assignee pickers (`GET /tenants/:id/users`) is **owned by Org & Membership** (HLD §5.6), not here — User Profile only supplies the per-user display fields that the picker hydrates via `POST /users:batch`.

### 5.4 Key endpoint specifications

#### (2) `POST /api/v1/users:batch` — hot endpoint

The single most-called endpoint (HLD §5.5). Used by the dashboard and by the Workflow assignee picker to hydrate display data for a list of user ids.

**Routing (rev 0.59):** registered as the literal path `` `/users\:batch` `` — gin treats any unescaped `:` as a parameter prefix, so `"/users:batch"` had registered `/users` + param `batch` and also routed `POST /api/v1/usersXYZ` to this handler.

**Why POST, not GET:** 200 UUIDs × 37 chars each ≈ 7,400-character query string, which exceeds the practical safe limit (~2,000 chars) for browsers, proxies, and CDNs. A query string of this size is frequently truncated, rejected, or logged in full (bloating access logs). Using POST with a JSON body avoids all of these issues. HTTP-level caching is not lost because batch reads are served from Valkey (§6), not from CDN or browser cache.

Request:
```jsonc
// POST /api/v1/users:batch
{ "ids": ["2b1f8e6a-...", "9ac3...", "77de..."] }  // max 200 IDs; returns 400 if exceeded
```

Response:
```jsonc
// 200 OK
{
  "users": [
    {
      "id": "2b1f8e6a-...",
      "display_name": "Asha Menon",
      "email": "asha@acme.example",
      "job_title": "Principal Engineer",
      "credentials": { "certifications": "P.Eng" },
      "status": "active",
      "record_version": 7
      // ... the full UserResponse field set (tenant_id, username, timezone, locale,
      //     source, provisional, *_overridden, created_at, updated_at); phone only
      //     for the caller's own entry or an admin caller; never `availability`
    }
    // ... in the same order as requested; unknown/foreign ids are omitted
  ],
  "missing": ["00000000-0000-0000-0000-000000000000"],
  "pagination": { "limit": 3, "total": 2 }
}
```

Behaviour:

- IDs not in the caller's tenant are silently dropped by RLS and reported under `missing` — never an error, never cross-tenant leakage. A foreign-tenant UUID and a non-existent UUID are indistinguishable in the response (both land in `missing`), so the endpoint cannot be used to probe other tenants.
- **Soft-deleted users are returned**, not omitted: a `status='deleted'` row comes back with its scrubbed fields (`display_name: "Deleted user"`, `email: "deleted+<id>@invalid"`, `job_title`/`credentials`/`phone` null/empty) and `status: "deleted"`. The `email` placeholder is a non-null sentinel value (not `NULL`) so historical audit views can distinguish a scrubbed row from a live user with no primary email. Dashboards and audit views frequently reference users who were later deleted, so omitting them would break historical assignee/“approved by” displays. Callers render deleted users in a muted style. (Only a row that does not exist in the tenant appears under `missing`.)
- Read path: Valkey `MGET` on `up:user:{tenant}:{id}` keys (§6); cache misses (and tombstoned keys) are fetched from Postgres with one `WHERE id = ANY($miss)` query, back-filled into Valkey with `Fill` (`SET NX`), then merged. This bounds DB load to the miss set even under fan-out. If the `MGET` itself fails (Valkey down/slow), **every** id is read from Postgres (rev 0.66 — it used to report every user as missing).
- `signature_key` is **not** included in the batch payload (it is sensitive); callers needing the signature use endpoint 14.

#### (3) `PATCH /api/v1/users/:id` — credentials merge semantics

`credentials` is a `jsonb` **key→value map** (`map[string]string`), not a list of bare strings — keys are credential categories, values are the corresponding labels. The PATCH is a **partial merge**, not a replace:

- keys present in the body's `credentials` object are upserted into the stored map (named keys overwritten, all other keys untouched);
- keys listed in `delete_credentials: [...]` are removed by key;
- like every other PATCH field, omitting both leaves the map unchanged.

```jsonc
// PATCH /api/v1/users/2b1f...
{ "credentials": { "certifications": "AWS-SAA", "employee_id": "E-1042" },
  "delete_credentials": ["legacy_badge"] }
```

This map model is precisely why deletion is by **key** (`delete_credentials`) and not by value: a flat `text[]` could not express targeted add/update/remove, nor a stable merge. Validation: ≤ 32 keys; each key ≤ 64 chars; each value ≤ 64 chars and matching `^[a-zA-Z0-9-/(). ]+$` (a value may be a comma-separated list of items, each validated). Invalid input returns `422`. The write emits `UserUpdated` with `credentials` in `changed_fields`.

#### (13) `GET /api/v1/internal/users/:id/llm-context` — RAG & Generation Service

Returns exactly the shape the RAG & Generation Service expects (HLD §8.7 step 2, §10.2):

```jsonc
// 200 OK
{
  "user_id": "2b1f8e6a-...",
  "preferred_model": "claude-sonnet-4-6",
  "writing_tone": "technical",
  "templates": ["You are a senior tender engineer; write in a precise, standards-citing style."],
  "context_documents": ["Company HSE policy: every lifting plan must reference BS 7121."],
  "credentials": { "certifications": "P.Eng" },
  "display_name": "Asha Menon",
  "job_title": "Principal Engineer",
"locale": "en-US",          // user locale only; no tenant-level locale is injected — there is no tenant default language, correspondence language is determined by the Tender (§16 B4)
  "timezone": "Asia/Kolkata",
  "deleted": false            // true for a GDPR soft-deleted user: the row is still returned, scrubbed (display_name "Deleted user"); consumers must not render it into a prompt
}
```

Composed from `users` + `user_llm_preferences` in a single tenant-scoped read, cached in Valkey under `up:llmctx:{tenant}:{user}` (§6). If the user has no `user_llm_preferences` row, empty values are returned (empty `preferred_model`/`writing_tone` sentinels and empty `templates`/`context_documents` arrays); the RAG & Generation Service applies its own model/tone fallback at inference time. The endpoint never 404s for an existing user. `deleted` is `true` when `users.status = 'deleted'` (derived from the same read; no extra query) — an explicit signal so consumers need not match the `"Deleted user"` placeholder text. Tenant-level locale is intentionally *not* injected here. There is no `tenants.default_locale` for the RAG & Generation Service to resolve — the locked design has no tenant-level language input; correspondence language is determined by the Tender document. This service returns only the user's own `users.locale`.

**`templates` and `context_documents`:** both are returned as arrays of **inline free text** — `templates` are prompt-template strings, `context_documents` are context snippets the user always wants included. They are not UUID references, so the RAG & Generation Service injects the strings directly into the system prompt (generation-flow step 5) with nothing to resolve or look up. User Profile stores and returns the text verbatim and does not interpret it; there is no cross-service ownership split and no dangling-reference risk.

#### (14) `GET /api/v1/internal/users/:id/signature` — Tender Service

```jsonc
// 200 OK — signature_url here is a freshly-minted, short-lived presigned GET URL
{ "user_id": "2b1f...",
  "signature_url": "https://iam-signatures.s3.ap-south-1.amazonaws.com/<tenant_id>/<user_id>/signature?X-Amz-...",
  "signature_image_hash": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855", "updated_at": "2026-05-02T10:14:00Z" }
// 404 if the user has never uploaded a signature
```

The persisted column is `signature_key` — a **bare object key** keyed by `tenant_id` (the UUID the service holds in the GUC), `s3://iam-signatures/{tenant_id}/{user_id}/signature` (fixed suffix, no file extension — content type lives in S3 object metadata, and the key is opaque to all consumers). The service does **not** key by tenant slug: the slug lives in Org & Membership and would require a cross-service lookup the service doesn't otherwise need. The Tender Service receives a short-lived **presigned GET URL** minted on read (never the raw bucket path) so artifact rendering (HLD §8.8 steps 5–6) fetches the image without the bucket being public. Presign TTL = `S3_PRESIGN_EXPIRY_SECONDS` (default 300 s = 5 min; startup rejects values outside 30–900, rev 0.66). The `signature_image_hash` lets the Tender Service record tamper-detection metadata on the signed artifact (HLD §8.8 step 7). The response field is named `signature_url` to match HLD §8.8's vocabulary, even though the stored column is `signature_key`.

**Hash↔bytes consistency — the presigned GET is version-pinned (review W3, §16 C13).** Because the bucket is versioned (K2) and the object key is fixed per user, a bare "latest-version" presign could — if a signature update's best-effort cache `DEL` lagged, or two reads straddled an update — return a `signature_image_hash` that doesn't match the bytes the URL resolves to, breaking the "the artifact used the intended signature" proof the approver-approval workflow relies on (`approver-approval-signature-workflow.md`, Stage 5–7). To eliminate that window, confirm (endpoint 11) records the uploaded object's **S3 `versionId`** alongside `signature_key`/`signature_image_hash` (all three written in one `RunInTx`, and cached together in `up:sig` as `{object_key, version_id, hash}`), and endpoint 14 mints the presigned GET **pinned to that exact `versionId`** (`GetObject?versionId=…`). The served hash and the served bytes therefore always correspond — the presign resolves to precisely the version whose SHA-256 is `signature_image_hash`, regardless of any later update or cache lag. On GDPR erasure (K2, all-versions delete) a subsequent I-12… (endpoint 14) read returns `signature_not_found` (the row's `signature_key` was NULLed). `version_id` is an additive nullable column (§4.2 `users`), backfilled lazily on the next signature confirm; a row with a NULL `version_id` (pre-migration signature) falls back to a latest-version presign until its next update, an accepted transitional bound.

#### (10)/(11) Signature upload (two-phase)

Direct-to-S3 upload to keep large image bytes off the API pods:

1. `POST /api/v1/users/:id/signature` with `{ "content_type": "image/png", "byte_size": 48213 }`. Service validates content type ∈ {`image/png`, `image/jpeg`}, size ≤ 1 MB, then returns `200 { "upload_url": "<presigned PUT>", "object_key": "<tenant_id>/<user_id>/signature", "expires_in": 300 }` — `expires_in` is the URL's real lifetime in seconds (`S3_PRESIGN_EXPIRY_SECONDS`, default 300; rev 0.66 — it used to be a constant regardless of configuration). **`image/svg+xml` is deliberately not allowed**: a signature image is rendered into approval-artifact PDFs and previewed in the UI, and SVG can carry `<script>` / external references — accepting it would be a stored-XSS / SSRF vector. Raster formats only; there is no functional need for SVG signatures. **The presigned PUT cryptographically binds the upload constraints** — it is generated with a fixed `Content-Type` and a `content-length-range` condition (0–1 MB) and a server-set `x-amz-server-side-encryption: aws:kms` header — so the validation at this step is *enforced by S3 at upload time*, not merely advisory. A client cannot use the URL to upload a different content type, an oversized object, or an unencrypted object.
2. Client `PUT`s the bytes straight to S3 (the request must match the signed `Content-Type` and size range or S3 rejects it).
3. `PUT /api/v1/users/:id/signature` with `{ "object_key": "<tenant_id>/<user_id>/signature", "sha256": "9f86d0..." }` → service requires `object_key` to be **exactly** the key presign issued for this user, `<tenant_id>/<user_id>/signature` (`domain.SignatureObjectKey`; rev 0.59 — a tenant-prefix check let user A bind user B's object, and A's later DELETE then erased B's signature), refuses with **`409 signature_erasure_pending`** while the previous signature is still being erased (presign checks the same: the key is per user, so an upload in that window would be erased with the old one), confirms the object exists, independently recomputes the SHA-256 by streaming the object from S3 (the client-supplied value is treated as a claim to verify, not trusted — see §16 on the ETag-vs-rehash trade-off), writes `signature_key` + `signature_image_hash` **+ the object's S3 `versionId` (`signature_version_id`, review W3/§16 C13)** — all three in one `RunInTx` so they can't diverge — invalidates cache, emits `UserUpdated`. Returns `201` if no signature existed before, else `200`. Endpoint 14 later pins its presigned GET to this `signature_version_id`, so the served bytes always match the served hash.

#### (15) `POST /api/v1/internal/users` — provisioning (Event Consumer)

Idempotent create from an auth event (HLD §8.2.2 step 7, §8.2.4 step 7). Body carries the Keycloak `sub` as `id`, tenant, email, and any SAML-derived attributes:

> **As built (rev 0.59).** *Idempotency-Key:* the replay cache and its lock are **tenant-scoped** (`provision:idp:<tenant>:<key>`, lock `provision:idemlock:<tenant>:<key>` — its own namespace, distinct from self-provisioning's `provision:lock:<user>`), and the lock is released on every exit except a completed, cached provision (an early 400/422 used to keep it for 24 h, so the corrected retry got 409). *Provisional stub:* when the target is a lazily self-provisioned (`provisional`) row, the provision enriches it **without** re-seeding `user_availability`/`user_llm_preferences` (whatever the user set since is kept) and emits **`UserUpdated`** with the changed identity fields — the stub already announced `UserProvisioned`. `event_time` seeds `last_idp_sync_at` inside the same transaction (`TouchLastIdpSync` is monotonic: `GREATEST(existing, new)`). An email or username already used by another active user returns `409 user_already_exists`. *(rev 0.66)* A body `tenant_id` that differs from `x-tenant-id` returns **`400 tenant_mismatch`** (the header is the RLS actor; the body field is checked, never trusted); an `Idempotency-Key` replayed with a **different body** (SHA-256 of the raw body is stored with the cached response) returns **`422 idempotency_key_reuse`** instead of replaying the first response; a replay with the same body returns the cached `200`, and one that arrives while the first is still running gets `409 duplicate_request`.

```jsonc
{ "id": "2b1f...", "tenant_id": "acme-uuid", "email": "asha@acme.example",
  "username": "asha", "display_name": "Asha Menon", "job_title": "Principal Engineer",
  "source": "federated", "saml_attributes": { "department": "engineering" } }
```

**Create vs. enrich (as built, rev 0.66).** `ProvisioningService.Provision` reads the row first: a `deleted` row → `404 user_not_found` (never resurrected); an existing **non-provisional** row → idempotent replay, returned unchanged with no write and no event. Otherwise, inside one `RunInTx`:

- **No row yet → `UserRepository.Insert`** (`INSERT … ON CONFLICT (id, tenant_id) DO NOTHING`). Only the inserter (one row affected) seeds the primary `user_emails` row, default `user_availability` and `user_llm_preferences`, seeds `last_idp_sync_at` from `event_time`, and enqueues **`UserProvisioned`** — so of two concurrent creates (a replayed webhook without an Idempotency-Key, or a first-login lazy stub, §9.1a) exactly one announces the user. The loser falls through to the enrichment branch.
- **Existing provisional stub → enrich.** `LockLive(…, forUpdate=true)` (`SELECT status … WHERE deleted_at IS NULL FOR NO KEY UPDATE`) plus an in-tx re-read, so a soft-delete that committed since the snapshot stops the enrichment (otherwise `UpsertPrimaryEmail`'s trigger would write the real email back into a scrubbed row), then `UserRepository.Upsert`, `UpsertPrimaryEmail`, `TouchLastIdpSync`, and **`UserUpdated`** with the changed identity fields (the stub already announced `UserProvisioned`). Availability and LLM preferences are **not** reseeded. The stub's `status` is kept — a Keycloak disable that overtook the create webhook stays in force.

`Upsert`'s conflict branch:

```sql
INSERT INTO users (id, tenant_id, email, username, display_name, display_name_overridden,
                   job_title, job_title_overridden, timezone, locale, phone,
                   signature_key, signature_image_hash, status, source, provisional, credentials,
                   created_at, updated_at)
VALUES ($1, …, $17::jsonb, $18, $19)
ON CONFLICT (id, tenant_id) DO UPDATE SET
  email        = EXCLUDED.email,
  username     = EXCLUDED.username,
  -- Per-field override flags (§8.2, §16 B5): keep the user's own value
  display_name = CASE WHEN users.display_name_overridden THEN users.display_name ELSE EXCLUDED.display_name END,
  job_title    = CASE WHEN users.job_title_overridden    THEN users.job_title    ELSE EXCLUDED.job_title    END,
  timezone     = EXCLUDED.timezone,
  locale       = EXCLUDED.locale,
  credentials  = EXCLUDED.credentials,
  provisional  = false,                                   -- enrichment clears the lazy-stub flag (§9.1a)
  source       = CASE WHEN users.source = 'local' AND EXCLUDED.source = 'federated'
                      THEN 'federated' ELSE users.source END  -- one-way promotion
  -- status is deliberately NOT written (rev 0.66): a status change here would
  -- bypass UserStatusChanged and could undo a disable committed after the read.
WHERE users.deleted_at IS NULL                            -- never resurrect a GDPR-deleted user
  AND (users.provisional                                  -- ...and only write when something changes
       OR users.email       IS DISTINCT FROM EXCLUDED.email
       OR users.username    IS DISTINCT FROM EXCLUDED.username
       OR (NOT users.display_name_overridden AND users.display_name IS DISTINCT FROM EXCLUDED.display_name)
       OR (NOT users.job_title_overridden    AND users.job_title    IS DISTINCT FROM EXCLUDED.job_title)
       OR users.timezone    IS DISTINCT FROM EXCLUDED.timezone
       OR users.locale      IS DISTINCT FROM EXCLUDED.locale
       OR users.credentials IS DISTINCT FROM EXCLUDED.credentials
       OR (users.source = 'local' AND EXCLUDED.source = 'federated'));
```

`updated_at`/`record_version` are **not** set in this statement — the §4.5 `BEFORE UPDATE` trigger owns them, and it only fires a real bump when a business column actually changed. The `WHERE` on the conflict clause makes a replayed event a true no-op. A unique violation on the active email/username index maps to `409 user_already_exists` (both `Insert` and `Upsert`). The primary `user_emails` row is written with `is_primary=true`, `verified_at=now()` — provisioning runs only *after* Keycloak `VERIFY_EMAIL` for local accounts (HLD §8.2.2) or an IdP-asserted email for federated (§8.2.4), so the primary address is always already verified. `saml_attributes.department` is **not** acted on here — department/role mapping is Org & Membership's job (HLD §5.3); it is passed through for traceability only and otherwise ignored.

**`user_emails` maintenance.** Every provisioning insert writes the primary `user_emails` row, and every email change via endpoint 16 inserts/updates the corresponding `user_emails` row (marking the new address primary, keeping the old as a non-primary history row) and mirrors the primary back onto `users.email`. This is what makes the federated email-match in §8.2 work and what enforces per-tenant active-email uniqueness (partial unique index `uq_user_emails_active (tenant_id, email) WHERE deleted_at IS NULL` — allows email reuse after soft-delete); without it `users.email` alone carries no uniqueness guarantee.

#### (9) `PUT /api/v1/users/:id/notification-preferences` — set semantics

The body is the **full set** of preference rows for the user; the write is a transactional reconcile (upsert present rows, delete omitted ones) rather than a blind delete-all-then-insert, so it is idempotent and doesn't momentarily leave the user with no preferences:

```jsonc
{ "preferences": [
    { "event_type": "tender_assigned",  "channels": ["email","push"], "urgency_threshold": "normal" },
    { "event_type": "approval_needed",  "channels": ["email","slack"],  "urgency_threshold": "high" }
] }
```

Behaviour: rows in the body are upserted on `(user_id, event_type)`; rows for this user *not* in the body are deleted; `channels` are validated against `{email, push, slack, teams}` and `urgency_threshold` against the `urgency_threshold_level` ENUM values (`422 invalid_channel` / `invalid_urgency_threshold` otherwise). A `PATCH` variant for single-event updates may be added later; at MVP the UI always submits the full set, which keeps the contract simple. Emits `UserUpdated` with `changed_fields: ["notification_preferences"]` (not relevant to AuthZ).

### 5.5 Status codes

| Code | When |
|---|---|
| `200` | Successful read/update (incl. idempotent no-op create) |
| `201` | First-time resource creation (signature confirm if none existed) |
| `204` | Successful delete with no body (e.g. `DELETE /users/:id/signature`, §8.8.12) |
| `400` | Malformed request — bad UUID, too many batch ids, bad content type; provisioning body `tenant_id` ≠ `x-tenant-id` (`tenant_mismatch`); **binding-layer** `VALIDATION_FAILED` (struct-tag rules in `dto.go` such as length limits, unknown JSON keys — §17) |
| `401` | Missing/invalid identity headers (rejected by `RequireAuth` upstream) |
| `403` | Caller authenticated but lacks role to write another user's record |
| `404` | User (or signature) not found within the caller's tenant |
| `409` | Concurrent update conflict (optimistic-version mismatch, §9.1); email/username already used (`user_already_exists`); signature upload while the previous one is being erased (`signature_erasure_pending`); a separate future OOO window while an absence is in progress (`ooo_window_conflict`, §8.8.5); an Idempotency-Key request still in flight (`duplicate_request`) |
| `413` | Signature larger than 1 MB (`invalid_size`) |
| `415` | `/api/v1` request without `Content-Type: application/json` |
| `422` | Semantically invalid — **service-rule** `VALIDATION_FAILED` (timezone, locale pattern, phone, display name, credentials, OOO window inverted, incomplete or longer than 180 days — §17); unknown model, invalid delegate; Idempotency-Key reused with a different body (`idempotency_key_reuse`) |
| `429` | Rate limited (signature upload presign abuse; also `POST /users:batch`, §10) |
| `503` | `DEPENDENCY_UNAVAILABLE` — DB/cache dependency unavailable, including a refused DB connection (`/readyz` also reflects this). Known limitation: the first requests after a DB outage that reuse stale pooled connections (up to the pool size per pod: 10 local, 15 Helm) can still return `500` (§17) |

**Validation layers.** Binding (struct tags) fails first with `400 VALIDATION_FAILED`; only a body that binds is checked by the service rules, which answer `422 VALIDATION_FAILED` with every failing field. **OOO window cap:** at most 180 days, hard-coded (`oooMaxDays = 180`, `internal/core/service/validator.go`), not configurable.

The full machine-readable error taxonomy is in §17. The OpenAPI 3 contract is generated into `docs/swagger/swagger.yaml` (§3) and is the source of truth for request/response schemas; this section is the human-readable summary.

---

## 6. Caching Design

Cache: AWS ElastiCache Valkey via `go-redis/v9` (HLD §3.3). The User Profile read pattern is overwhelmingly read-heavy (`t3.medium`, "Read-heavy" — HLD §14). The cache exists to keep the hot `POST /users:batch` and `GET /llm-context` paths off Postgres.

### 6.1 Keys, values, TTLs

| Key | Value | TTL | Invalidated by |
|---|---|---|---|
| `up:user:{tenant}:{user}` | JSON of the user projection (no signature), **with** availability when written by `GetUser`/`GetAvailability` (`Refresh`), **without** it when back-filled by `POST /users:batch` (`Fill`) | 300 s ± 30 s jitter | local write to user/availability (incl. provisioning, soft-delete, delegate sweeps) |
| `up:llmctx:{tenant}:{user}` | JSON of the llm-context projection | 300 s ± 30 s jitter | local write to llm-prefs/profile |
| `up:llmprefs:{tenant}:{user}` *(rev 0.31)* | JSON of the raw (pre-aggregation) LLM preferences row | 300 s ± 30 s jitter | local write to llm-prefs (`preferences_service.go`, `provisioning_service.go`) |
| `up:sig:{tenant}:{user}` | `SignatureRef{object_key, hash, version_id, updated_at}` *(rev 0.31: also carries `version_id`/`updated_at`, not just `{object_key, hash}`)* | **Correction (rev 0.31): 300 s ± 30 s jitter, the same `CacheBaseTTL` as every other key** — not 600 s as previously documented (`internal/core/service/user_service.go`, `cacheTTL(CacheBaseTTL)`). | signature PUT/DELETE |
| `up:notif:{tenant}:{user}` | JSON array of notification prefs | 300 s ± 30 s jitter | local write to notification prefs |

All keys are tenant-prefixed so a cache entry can never be served to the wrong tenant even if a `user` UUID somehow collided across tenants. TTLs are deliberately short (≤ 10 min) so that even a missed invalidation self-heals quickly; correctness does not depend on invalidation being perfect, only timely.

**Accepted bounded staleness risk (cross-service pre-flight reads).** `Invalidate` writes the tombstone **after** the DB commit in a best-effort, non-transactional call. If Valkey is unavailable at that moment, or if a reader's `Fill`/`Refresh` races the tombstone write in the window between commit and the `Invalidate` call, the stale pre-commit snapshot can be served for up to the full key TTL (≤ 330 s). The Delegation Service's pre-flight `GET /users/:id/availability` call is the primary consumer exposed to this window: in the worst case it may see `available` for a user who has just been set to `ooo` via `PUT /internal/users/:id/availability`. This is an accepted operational risk because: (1) the `ooo_window_conflict` check in `SetAvailability` and the `FOR NO KEY UPDATE` lock on the user row prevent double-activation at the DB level; (2) a stale `available` read enables delegation creation at most for the cache TTL window, after which the next read reflects the committed state; (3) the same tombstone mechanism protects all other cached fields on the same TTL schedule. Callers who require strictly fresh availability (e.g. for safety-critical routing) should add `Cache-Control: no-cache` to their request — the service honours it by reading from Postgres directly.

**Cache operations (`port.Cache`, as built rev 0.63/0.66).**

| Operation | Valkey semantics | Used for |
|---|---|---|
| `Get` / `MGet` | plain read; a tombstone is reported as a miss | every read-through |
| `Fill` | `SET NX` — skipped when a live entry **or** a tombstone exists; a blocked fill is not an error | read-through back-fill (batch, llm-context, llm/notif prefs, signature ref) |
| `Refresh` | Lua script: `SET … PX` **unless** the key holds the tombstone | `GetUser` / `GetAvailability` back-fill of the full projection — upgrades the batch path's availability-less `up:user` entry, which `Fill` could never replace, while still yielding to an invalidation |
| `Invalidate` | pipelined `SET key "\x00up:invalidated" EX 60` per key | every post-commit invalidation |
| `Delete` | `DEL` | only lock release and evicting an entry that fails to decode — never for entity invalidation |
| `RateLimitIncr` | Lua `INCR` + first-write `PEXPIRE` | presign rate limit (§10.5) |

### 6.2 Batch read algorithm (endpoint 2)

```
ids := parse(body.ids)                    // ≤ 200, validated UUIDs (from POST JSON body)
keys := [up:user:{tenant}:{id} for id in ids]
hits, misses := valkey.MGET(keys)         // single round-trip; a tombstone is a miss
if MGET errored: misses = ids             // Valkey down/slow: read every id from Postgres (rev 0.66)
if misses not empty:
    rows := pg.Query("SELECT ... WHERE id = ANY($1)", misses)   // RLS scopes tenant
    valkey.Fill(each row, TTL=300s±jitter)                      // SET NX back-fill (no availability); never overwrites a tombstone, see §6.3
merge hits + rows, preserving request order
report ids absent from both as "missing"
```

Jitter of ±30 s is added to the TTL on back-fill to avoid synchronised expiry of a large batch (cache stampede) when a dashboard for many users loads at once.

### 6.3 Invalidation

Two triggers:

1. **Local writes (all public and internal mutations)** — every successful `PATCH`/`PUT`/`DELETE`, including the Event Consumer's `PATCH /internal/users/:id` for Keycloak-derived email changes, invalidates the affected keys *after* the DB transaction commits (invalidate, not update, to avoid serving a stale write-through value if the process dies mid-update). The order is: commit tx → emit outbox event (already in tx) → `Invalidate` cache keys. **Correction (rev 0.63): invalidation writes a tombstone, not `DEL`.** With a plain `DEL`, a reader that loaded the row *before* the commit could back-fill its stale snapshot *after* the `DEL`, and that entry was served for a full TTL — including a GDPR-erased profile after soft-delete. `Invalidate` now overwrites each key with a tombstone (`"\x00up:invalidated"`, **60 s** TTL — raised from 15 s in rev 0.66, because `GetLLMContext`'s three sequential reads, each under a 5 s statement timeout plus unbounded pool-acquire waits, could outlast 15 s; `Get`/`MGET` treat it as a miss), and every back-fill is `Fill` = `SET NX` (or `Refresh`, which replaces a live entry but not a tombstone), so neither can write while the tombstone exists. A tombstone outlives any realistic in-flight read, so the race is closed. The price is that a just-written key is served from Postgres for up to 60 s. `Delete` is kept for corrupt-entry eviction and lock release only. Because email changes arrive on the synchronous HTTP path (endpoint 16), not via SQS, they are covered by this same local-write invalidation. **Correction (rev 0.31):** the SQS consumer is not idle — as of rev 0.26 it has one active subscription (`TenantOffboarded`, §7.1) — but that subscription still performs no *cache* invalidation of its own: `ProvisioningService.ScrubTenant` reuses the per-user `SoftDelete` path (§8.7a), which already invalidates each affected user's cache keys as an ordinary local write, so no separate invalidation logic exists for the consumer path.
2. **Downstream caches are independent** — AuthZ Enrichment maintains its *own* cache and is invalidated via its `iam.user.events` subscription (HLD §9.4: `UserUpdated` → AuthZ if email change); User Profile does not touch AuthZ's cache directly.

**User Profile is not on the authorization hot path (cross-check with `authenticated-request-authorization-workflow.md`).** AuthZ Enrichment's cache-miss rebuild reads **Org & Membership's I-8** (the authoritative membership/entitlement projection) — *not* this service. User Profile holds no data that appears in the injected `x-*` identity headers (`x-tenant-id`/`x-user-id`/`x-departments`/`x-tenant-roles`/`x-plan`/`x-feature-flags` are all O&M/token-derived), exposes **no authz-rebuild endpoint** (its internal reads are `llm-context` #13 and `signature` #14 only), and is **never** consulted synchronously to make an authorization decision or to check subject liveness (that is I-8's 404). This service's *only* role in the authz path is **producing the `UserUpdated` event** that AuthZ Enrichment consumes to invalidate its own cache on an email change — an asynchronous, best-effort freshness signal, not a synchronous dependency. Any workflow that lists "Org & Membership / User Profile" as the AuthZ rebuild source is imprecise: it is Org & Membership (I-8) alone.

Because invalidation is best-effort tombstone + short TTL, a crash between commit and `Invalidate` leaves a stale entry for at most one TTL. This is acceptable for display/preference data; it is **not** used for any authorization decision (those go through AuthZ Enrichment).

### 6.4 Cache failure mode

If Valkey is unavailable, all reads fall through to Postgres (degraded latency, not an outage) and `/readyz` reports cache as degraded but the pod stays in service as long as Postgres is healthy. Writes proceed normally (the post-commit tombstone write simply fails and is logged; the short TTL covers correctness). The cache client uses a 50 ms operation timeout so a slow Valkey never dominates the read SLO budget (20 ms single read / 30 ms batch — §11.1) — a timeout is treated as a miss and falls through to Postgres, hitting the DB-fallback target of < 50 ms.

---

## 7. Event Architecture

### 7.1 Inbound — SQS consumer

**Per HLD §9.1, User Profile does not appear as a consumer in the SNS/SQS topology table** — provisioning is not event-driven here. Provisioning arrives as **synchronous internal API calls from the Event Consumer** (HLD §5.3: "Translates events into API calls to User Profile and Org & Membership"). So:

- **Primary provisioning path is HTTP**, not SQS: Event Consumer calls `POST /api/v1/internal/users` and `PATCH /api/v1/internal/users/:id` (endpoints 15/16) after it has received, HMAC-verified, deduped, and queued the raw Keycloak webhook. This keeps User Profile out of the Keycloak webhook trust boundary (only Event Consumer verifies HMAC). **Ordering (review L2):** the Event Consumer's source is unordered, so it forwards the source webhook's CloudEvents `time` as `event_time` on the endpoint-16 PATCH; User Profile applies a recency guard (`event_time > users.last_idp_sync_at`, §8.8.16) so out-of-order attribute webhooks cannot regress `email`/`display_name`. UP correctness therefore does **not** depend on EC delivering per-user changes in order (though EC may serialize per user as defence in depth).
- **The User Profile SQS consumers have two subscriptions** (as built, rev 0.55–0.57):
  - **`TenantOffboarded` on `iam.tenant.events`** (§16 C14) → `ProvisioningService.ScrubTenant`, the tenant-wide GDPR PII scrub (§8.7a). Queue **`tenant-lifecycle-user-profile-q`** (DLQ `tenant-lifecycle-user-profile-q-dlq`, RedrivePolicy `maxReceiveCount=5`) — **correction (rev 0.30):** not `tenant-user-profile-q`; the `lifecycle` segment is deliberate, mirroring `iam-group-mapping`. SNS filter policy `EventType = TenantOffboarded`. Env `SQS_QUEUE_URL`; consumer name `user_event_consumer`.
  - **`DelegationEnded` on `iam.delegation.events`** (Gap 7 Option C) → `AvailabilityService.ClearDelegatePointer`, the durable self-heal for a stale `delegate_user_id` when iam-delegation's synchronous DEL-6 call failed. Queue **`delegation-ended-user-profile-q`** (+ `-dlq`, `maxReceiveCount=5`); the SNS subscription is provisioned by iam-delegation (topic owner). Env `DELEGATION_EVENTS_QUEUE_URL`; consumer name `delegation_events_consumer`. It inherits every other `SQS_*` setting from `config.LoadSQS()` (only the queue URL differs).
  - **Pipeline (both):** `events.NewSQSConsumerWithClient` with `events.WithConsumerCodec(events.GlueDecodeCodec{})` (strips the Glue header from producers that publish with one) and `events.WithDLQForwarding(dlq)` → `inbox.Handler` over an `inbox.Store` for the consumer name (`processed_events`, §4.2: check → handle → record after success) → dispatch. Any other event type on a queue is acknowledged through `ackUnknown` (logged, counted in `iam_user_profile_unknown_event_acknowledged_total{consumer,event_type}`) and recorded, so it never wedges the queue. A message that can never succeed — invalid envelope `tenant_id`, an undecodable or contract-violating payload — is **dead-lettered** by the handler (`rejectPermanent` → `DLQPublisher.SendToDLQ` with the original body/attributes; reasons `invalid_tenant_id`, `consumed_schema_violation`, `tenant_id_mismatch`), not acked (rev 0.59; acking dropped a tenant scrub or a pointer clear with only a log line); the inbox does not record a dead-lettered message, so a redrive after the fix runs it. A handler error leaves the message for redelivery. **`TenantOffboarded` validation:** the payload must carry `tenant_id`, `realm`, `export_s3_key`, `offboarded_at` (RFC 3339) — the consumed contract `tenant_offboarded.json` — and its `tenant_id` must equal the envelope's, before any tenant-wide soft-delete. **`DelegationEnded`:** the ended delegation's delegate is read from `delegate_user_id` and passed to `ClearDelegatePointer`, which clears only while the pointer still names that delegate, so a late event for an old delegation cannot wipe a newer one; without it the clear is unconditional (older producers). A malformed value is dead-lettered (`consumed_schema_violation`).
  - **Dead-lettering:** a malformed envelope (or one whose id is not a UUID — the inbox cannot dedup it and returns an error), a Glue decode failure, or a message still failing at **`SQS_MAX_RECEIVE_COUNT=4`** is forwarded by platform-events to the DLQ resolved from the queue's own RedrivePolicy (`events.NewSQSDLQPublisherWithClient`), and counted once in `platform_dlq_messages_total{operation="consume"}` (`IAMUserProfileInboundDeadLettered`, §11.2). 4 is strictly below the RedrivePolicy's 5, so the library forwards before SQS moves the message itself. **Startup preflight:** `consumer.RequireDLQ` resolves each configured queue's DLQ — a queue with no usable RedrivePolicy aborts startup; a transient resolution error is only logged. An empty queue URL starts an idle consumer.
  - A future `billing.events` locale/currency projection would add a third queue **`billing-user-profile-q`** the same way; nothing else is subscribed today.
- **Why UP consumes this event (cross-service PII completeness).** Tenant offboarding (§8.10.7 / `tenant-offboarding-workflow.md`) must scrub the tenant's PII everywhere it lives. Realm Provisioner deletes the Keycloak realm and Org & Membership scrubs its own tenant-scoped rows, but **User Profile holds per-user PII in its own database** (`display_name`, `phone`, `job_title`, `credentials`, the signature S3 object, availability) that neither of those reaches. Each service scrubs the data **it** owns on the same terminal `TenantOffboarded` event; UP owning its own erasure is both the GDPR-correct boundary and consistent with the durable signature-erasure the per-user path already performs (K2).

> Design rationale: routing provisioning through the Event Consumer's HTTP calls (rather than having User Profile subscribe to `iam.keycloak.events` directly) matches HLD §5.3 and §4.3's async path description, and avoids two services both parsing raw Keycloak events.

### 7.2 Serialization format

Event payloads are serialized as **JSON** (UTF-8). This is the format registered in the Glue Schema Registry, referenced in `api/asyncapi.yaml`, and used on the wire in SNS/SQS.

**Rationale:** IAM events are low-frequency (provisioning, profile changes, soft-deletes) — payload size and parse speed differences between JSON and binary formats are immaterial at this scale. JSON is natively readable in CloudWatch Logs, SQS dead-letter queues, and incident post-mortems without a decoder tool, which matters for security-adjacent events. AWS Glue Schema Registry has first-class JSON Schema support that works cleanly with the existing AsyncAPI spec. The overhead of a binary toolchain (`protoc`, generated stubs, `.proto` distribution) is not justified for four internal Go consumers.

**Future — gRPC:** When gRPC transport is added to this service, event serialization **must migrate from JSON to Protobuf** (§16 D1). gRPC is built on Protobuf; at that point `.proto` files become the natural source of truth for both service definitions and event message types, the toolchain cost is already paid, and maintaining two schema languages (JSON Schema + Protobuf) adds no value. The migration path is: define event payloads as Protobuf messages in `api/proto/`, update `api/asyncapi.yaml` to reference `application/vnd.google.protobuf` schema format, and update the Glue registry data format to Protobuf. The `GlueCodec` encode/decode interface in §7.3 stays identical — only the wire format changes.

### 7.3 AsyncAPI contract

The event contract for `iam.user.events` is specified in **`api/asyncapi.yaml`** (AsyncAPI 3.0) — the single source of truth for channel name, message envelope structure, per-event JSON payload schemas, SQS consumer bindings, and schema version metadata. It is hand-authored rather than generated, since there is no annotation-driven equivalent of `swag` for AsyncAPI documents (§3 covers why the REST surface's `docs/swagger/swagger.yaml` doesn't have the same gap).

**The canonical spec is referenced here, not reproduced.** Embedding or paraphrasing its contents in this document would duplicate it and invite drift — the same anti-duplication rationale rev 0.29 applied to the REST/OpenAPI spec (§3). Consult the file directly for the exact channel/operation/message/schema definitions, the `EventEnvelopeBase` field list, the `messageTraits.glueWireFormat` header spec, and the `info.x-*` governance blocks; §7.3.1 below covers Glue registry specifics, and §7.4/§7.5 cover published-event semantics and idempotency.

> **📄 [`api/asyncapi.yaml`](../../api/asyncapi.yaml)** — AsyncAPI 3.0, hand-authored, CI-validated.
>
> Relative to this file (`docs/lld/iam-lld-user-profile.md`) the path is **`../../api/asyncapi.yaml`**; from the repository root it is **`api/asyncapi.yaml`**.

**CI gate (platform-schemagov v0.4.0).** Schema governance is delegated to the shared **`platform-schemagov`** tool — the `schema-gov` CLI, pinned at **v0.4.0** and installed from source with `pip install git+…/platform-schemagov.git@v0.4.0` in each workflow (the GHCR image is no longer pulled — its package access for Actions was not granted; no inline validation logic in the workflow). On every PR `schema-gov validate --asyncapi api/asyncapi.yaml` runs in the schema-registry workflow alongside the OpenAPI/Swagger check (§13); the spec must pass (JSON Schema Draft-07 structural validity + AsyncAPI 3.0 `x-lifecycle`) before merge. The same image provides the rest of the pipeline: `diff` (breaking-change detection), `enforce-lifecycle` (deprecated/retired gate), `register` (idempotent Glue registration — the only safe path), `usage-check`, `metrics`, `extract`, `changelog`, and (new in v0.3.0) `prune` (orphaned-schema cleanup — see §7.3.1).

#### 7.3.1 AWS Glue Schema Registry

**`api/asyncapi.yaml` is the design-time contract; AWS Glue Schema Registry (ap-south-1) is the runtime enforcement point.**

Each event type's JSON Schema is registered as a separate schema version in a single Glue registry — the shared IAM registry `iam-events` (`api/asyncapi.yaml`, local floci); the name is injected as the `GLUE_REGISTRY_NAME` env var / the `GLUE_REGISTRY_NAME` repository variable the workflows register into. Only the name is injected (§12); there is no `GLUE_REGISTRY_ARN` — the ARN appears only in the IAM policy (§13). The `schemaFormat` in `api/asyncapi.yaml` references the Glue registry entry. **Registration is performed by `schema-gov register` (platform-schemagov v0.4.0) in the schema-registry CI workflow — never hand-rolled `aws glue` calls** (the tool owns idempotent register/update with retry/backoff). **Orphaned-schema cleanup (since v0.3.0):** the `schema-prune.yml` workflow runs `schema-gov prune` to detect schemas that exist in Glue but not in the repo; it is **dry-run by default**, and `--execute` first archives each version definition to `docs/schema-archive/{name}/v{n}.json` then deletes it from Glue, rate-limited by `--max` (default 10) with `--mode archive|delete`. A quarterly `schema-health-quarterly.yml` workflow re-runs `schema-gov validate` (lifecycle lint) against the same pinned image.

**Registry layout:**

| Glue registry | Glue schema name | Glue data format | Version |
|---|---|---|---|
| `iam.user.events` | `UserProvisioned` | JSON | 1 |
| `iam.user.events` | `UserUpdated` | JSON | 1 |
| `iam.user.events` | `UserStatusChanged` *(rev 0.65)* | JSON | 1 |
| `iam.user.events` | `UserAvailabilityChanged` | JSON | 1 |
| `iam.user.events` | `UserDeleted` | JSON | 1 |

**Update (rev 0.46): the dot-notation/PascalCase distinction this correction (rev 0.37) documented no longer exists.** `domain.GlueSchemaName` was removed — the event type constant (`internal/core/domain/events.go`) is PascalCase and IS the Glue schema name, passed to `SchemaId.SchemaName` directly with no translation. There is now exactly one naming form in play: PascalCase, used identically for the Glue schema name, the AsyncAPI message definition, the `EventType` SNS attribute name *and* value, and the envelope `type` field. See rev 0.46 above for the full migration; historical text below (rev 0.37's original correction) is retained for context on the prior dot-notation/PascalCase split, per this document's append-only convention: **"Glue schema names are PascalCase, not dot-notation.** `api/asyncapi.yaml`'s own `info.description` used to claim otherwise ("one per event type, named by dot-notation event type string") — that was itself wrong and has been corrected in the file alongside this LLD fix. The actual runtime path is unambiguous: `internal/adapter/outbound/eventbus/codec.go`'s `fetchVersionID` calls `domain.GlueSchemaName(eventType)` (an explicit `switch` mapping `user.provisioned` → `UserProvisioned`, etc., §7.3) and passes the **PascalCase result** as `SchemaId.SchemaName` in the AWS `glue.GetSchemaVersionInput` call — that PascalCase string is what Glue actually looks up. Two naming forms are in play, not three: PascalCase for both the Glue schema name and the AsyncAPI message definition / `EventType` SNS attribute *name* (they're the same string); dot-notation only for the wire-level `type`/`EventType` attribute *value* and the envelope `type` field. `api-and-events.md` already had this right ("Schema names in the registry are PascalCase per LLD §7.3.1")."

**Serialization:** JSON (§7.2). **Correction (rev 0.30): Glue encoding happens at SNS-publish time, not before `outbox.Enqueue`** — this section previously said the opposite, contradicting this document's own §3.3.2/§3.3.3 correction (rev 0.27) for the same `platform-events` v1.4.0 change. `Publisher.Enqueue` (`internal/adapter/outbound/eventbus/publisher.go`) only marshals the plain JSON payload, validates it via `ValidatingCodec.Encode` (aka `SchemaValidator`, rev 0.45 — the returned bytes are discarded, only the validation side effect is used) against its registered JSON Schema, and calls `outbox.Enqueue` — no Glue codec is involved at that point, and `outbox_events.payload` always holds plain JSON. Encoding against the registered schema version happens later, when the outbox runner hands the record to `events.NewSNSPublisher`'s configured `events.WithCodec(snsCodec)` hook (built by `cmd/server/wiring.go`'s `buildGlueCodec`, rev 0.45), immediately before the SNS `PutMessage` call. Encoding embeds the schema version ID as a header prefix in the payload bytes, so consumers can retrieve the exact schema version used for each message without side-channel lookup.

**Version resolution (rev 0.53):** `GlueCodec` resolves each produced schema's version UUID once at startup **by definition** — `glue:GetSchemaByDefinition` with the embedded `eventschema.ByEventType` file, sent in exactly the compact string `schema-gov register` uploads — and requires `AVAILABLE`. The header UUID therefore always identifies the version that describes the payload this build produces (never merely the registry's latest), fixed for the process lifetime: no refresher, no per-event Glue call. A definition not yet registered makes startup fail until `schema-registry.yml` registers it.

**Decode on consume (consumer side):** a consumer strips the 18-byte header (a platform-events consumer codec such as `events.WithConsumerCodec` with a header-stripping decoder — no registry lookup is needed, since the header is self-describing) and treats `dataschema` as the publishing build's version. Sibling IAM consumers validate the decoded payload against their **own** embedded consumed-event schema, not by fetching this service's Glue schema; what a consumer does with an invalid payload (DLQ vs ack) is that consumer's own policy.

**Schema evolution rules:**
- Additive changes (new optional fields) → register a new schema version in Glue and increment `schema_version` in the envelope; update `api/asyncapi.yaml` in the same PR.
- Breaking changes (remove/rename fields, change types) → create a new Glue schema name and a new AsyncAPI message definition; bump the major version.
- `api/asyncapi.yaml` must be updated in the same commit as any Glue registry version bump — the CI gate (`schema-gov validate` / `diff`, and `schema-gov extract --check` keeping `internal/eventschema/*.json` derived from the spec) enforces consistency.

**Wiring (rev 0.45, corrected to match `internal/adapter/outbound/eventbus/codec.go`, `validating_codec.go`, and `publisher.go` — enqueue time uses the `ValidatingCodec`, never the real `GlueCodec`; Glue encoding happens only at publish time):**

```go
// GlueCodec implements platform-events' events.Codec directly.
// schemaName is the PascalCase event type (e.g. "UserAvailabilityChanged") —
// used verbatim as the Glue schema name, no translation.
// Returns the encoded bytes AND the resolved schema-version ID (placed into
// the envelope's dataschema field by the SNS publisher after encoding).
func (g *GlueCodec) Encode(ctx context.Context, schemaName string, payload json.RawMessage) ([]byte, string, error) {
    return g.client.EncodeWithSchemaVersion(ctx, g.registryName, schemaName, payload)
}

// Enqueue time (eventbus/publisher.go) — plain JSON, enqueueCodec is always
// ValidatingCodec→NoopCodec (schema check only, encoded bytes discarded):
return pgcommon.RunInTx(ctx, pool, pgcommon.TxOptions{}, func(ctx context.Context, tx pgcommon.Tx) error {
    if err := repo.SaveAvailability(ctx, tx, a); err != nil { return err }
    payload, _ := json.Marshal(availabilityChangedPayload)
    if _, _, err := enqueueCodec.Encode(ctx, "UserAvailabilityChanged", payload); err != nil { return err }
    env := events.NewEnvelope(
        "UserAvailabilityChanged", "iam-user-profile",
        json.RawMessage(payload),
        events.WithTenantID(rc.TenantID),
        events.WithTraceID(rc.TraceID),
    )
    // rev 0.59: ordered per user — key user/<tenant>/<user> (eventbus.orderingKey, §7.5)
    return outbox.EnqueueOrdered(ctx, tx, env, "user/"+tenantID.String()+"/"+userID.String())
})

// Publish time (cmd/server/wiring.go's buildSNSPublisher) — Glue encoding
// happens here, via the separate snsCodec (real GlueCodec), not above:
publisher := events.NewSNSPublisher(snsConfig, events.WithCodec(snsCodec))
```

**Cost:** AWS Glue Schema Registry is **free** in all regions including ap-south-1 (no additional charge beyond the Data Catalog free tier of 1 million metadata objects/month). There is no per-encode/decode fee.

### 7.3 Outbound — `iam.user.events` via outbox

User Profile publishes to a **single** SNS topic, so it uses a plain `events.NewSNSPublisher` with no RoutingPublisher (HLD §9.2: "Services that publish to only one topic — User Profile → `iam.user.events` ... use a plain `events.NewSNSPublisher`").

Every state change writes its event to `outbox_events` in the **same transaction** as the business write (HLD §9.2). The `outbox.Runner` polls at 500 ms and publishes to `iam.user.events`. Event type names are **PascalCase** (HLD §9.2) because they become the `EventType` SNS message attribute used in subscribers' SQS filter policies. Payloads are JSON-serialized and schema-validated at enqueue time (`outbox_events.payload` is always plain JSON); Glue wire-format encoding happens only at SNS-publish time (§7.3.1).

**SNS/SQS fan-out (HLD §9.1).** The `iam.user.events` SNS topic fans out to the following per-consumer SQS queues. Each queue is created and owned by its consuming service; each has a dead-letter queue (`maxReceiveCount=5`):

| Consumer | SQS queue | DLQ |
|---|---|---|
| Audit Log | `user-audit-q` | `user-audit-q-dlq` |
| AuthZ Enrichment | `user-authz-q` | `user-authz-q-dlq` |
| Workflow Service | `user-wf-q` | `user-wf-q-dlq` |
| Delegation Service *(rev 0.65)* | `delegation-cascade-q` | `delegation-cascade-q-dlq` |

As mirrored locally by `scripts/init-floci.sh`: `user-audit-q` has no filter (all event types); `user-authz-q` filters `EventType ∈ {UserUpdated, UserAvailabilityChanged, UserDeleted}`; `user-wf-q` `{UserAvailabilityChanged, UserDeleted}`; `delegation-cascade-q` **`{UserStatusChanged}`** (DLG-AL-GAP-003 — cutover complete).

These queue names are the authoritative HLD §9.1 identifiers; they are referenced in the `EventType` SNS message attribute filter policies each consumer configures on its own queue subscription. User Profile does not create or manage these queues — it only publishes to the SNS topic.

### 7.4 Published events (HLD §9.4)

The canonical payload schemas live in `api/asyncapi.yaml` (§7.3) and are registered in Glue Schema Registry (§7.3.1). Serialization is JSON (§7.2). The table below is a summary reference.

| Event Type | Emitted when | Payload (key fields) | Consumers (per HLD §9.4) |
|---|---|---|---|
| `UserProvisioned` | First-time row created via `POST /internal/users` | `user_id, tenant_id, email, source, created_at` | Audit |
| `UserUpdated` | Profile/email/signature/preferences changed | `user_id, tenant_id, changed_fields[], email?(if changed), status?(if changed, rev 0.44)` | Audit; **AuthZ Enrichment** *only if email changed*. *(Delegation cutover complete: `delegation-cascade-q` no longer subscribes to `UserUpdated`.)* |
| `UserStatusChanged` *(rev 0.65)* | Every change to `users.status`, in the same transaction: `PatchIdentity` (active ↔ disabled, alongside `UserUpdated`) and soft-delete (→ deleted, alongside `UserDeleted`, including a `TenantOffboarded` scrub). Provisioning never changes status. | `user_id, tenant_id, previous_status, new_status` | Audit; **Delegation Service** (`delegation-cascade-q`, filter `EventType ∈ {UserStatusChanged}` — §7.3) — acts on `new_status=disabled` only, ending delegations where the disabled user is the delegate (Bug 2 / DLG-D26); other transitions are acked as no-ops |
| `UserAvailabilityChanged` | Availability/OOO set via `PUT /availability` (#5/#18), a delegate-pointer clear (#19, `DelegationEnded`), the inbound-delegate sweeps, and the OOO expiry/activation sweeps | `user_id, tenant_id, status, ooo_from, ooo_until, delegate_user_id` | **Workflow Service** (OOO may trigger reassignment), AuthZ |
| `UserDeleted` | Soft-delete + PII scrub | `user_id, tenant_id, deleted_at` | Audit, AuthZ Enrichment, Workflow Service (safety-net §8.9) |

Notes:

- `UserUpdated` carries a `changed_fields` array so AuthZ can cheaply decide whether the change is relevant (it only cares about email). The HLD's "`UserUpdated → AuthZ (if email change)`" is implemented by the consumer's filter on `changed_fields`, not by emitting a different event type (which would break filter policies). This array is constrained to `minItems: 1` in the AsyncAPI schema. **Addition (rev 0.44, Bug 2):** `status` is now populated (conditionally, mirroring `email`'s pattern) whenever `changed_fields` contains `status` — `changed_fields` alone can only say status changed, never what it changed *to*, which left the Delegation Service (a new `iam.user.events` consumer as of this revision) with no way to react specifically to a delegate being disabled. Additive/optional field on an `additionalProperties: true` schema — no version bump, no breaking change for existing consumers.
- `UserAvailabilityChanged` is the OOO signal Workflow Service reads (HLD §9.4) for the "Bob is OOO" reassignment hint, distinct from the authoritative `DelegationStarted` event that the Delegation Service emits (§2.3).
- `UserDeleted` is emitted by this service when the soft-delete completes; the actual reconciliation gating (active-workflow check) happens upstream in the §8.9 flow before `DELETE /internal/users/:id` is called.

### 7.5 Idempotency and ordering

Publishing is at-least-once (outbox + SNS); every consumer is idempotent via `processed_events` keyed on `Envelope.ID` (UUID v7, HLD §9.3) — this service's own two consumers through platform-events' `inbox` (§4.2, §7.1). **Per-user publish order (rev 0.59):** every event is enqueued with `outbox.EnqueueOrdered` under the key `user/<tenant>/<user>` (`eventbus.orderingKey`), so the runner publishes one user's events one at a time in enqueue order across replicas (`OUTBOX_PUBLISH_CONCURRENCY` no longer reorders an `ooo` → `available` pair); each caller enqueues after its write to that user's row in the same transaction, which holds the row lock the ordering contract needs. A head record that keeps failing holds its key until dead-lettered (`platform_outbox_ordering_blocked_events`). Delivery through SNS→SQS is still unordered, so payloads remain self-contained snapshots (full current value of the changed fields) rather than deltas — a consumer applying them out of order converges to the correct latest state on the next event, and the short cache TTLs bound any transient divergence.

Consumers that reject Glue-decode failures (invalid schema) must route those messages to their DLQ rather than retrying indefinitely — a schema mismatch that persists after retry is a deployment/registry misconfiguration, not a transient error. This service's own consumers do exactly that: platform-events forwards a `decode_error` straight to the DLQ (`WithDLQForwarding`, §7.1).

---

## 8. Key Request Flows

This section has three parts: **§8.1–§8.7 are narrative walkthroughs** of the highest-value user-facing scenarios — prose plus cross-service context. **§8.8 is the exhaustive per-endpoint sequence-diagram catalogue** covering §5.3 endpoints 1–18 (#19, the conditional delegate-pointer clear, is described with #18 in §8.8.18). **§8.9 covers the OOO expiry in-process sweep** (no API endpoint, not a CronJob — rev 0.31). Where a narrative flow has a corresponding diagram, it is cross-linked. Mapping:

| Narrative flow | Diagram |
|---|---|
| §8.1 Local provisioning / §8.2 Federated JIT | §8.8.15 (`POST /internal/users`) |
| §8.3 Dashboard header load | §8.8.1 (`GET /users/:id`) |
| §8.4 LLM context | §8.8.13 (`GET /internal/users/:id/llm-context`) |
| §8.5 Approver signature | §8.8.14 (`GET /internal/users/:id/signature`) |
| §8.6 Set OOO with delegate | §8.8.18 (`PUT /internal/users/:id/availability` — Delegation Service coordinator) |
| §8.7 GDPR soft-delete | §8.8.17 (`DELETE /internal/users/:id`) |
| §8.9 OOO expiry auto-reset | in-process sweep (no API endpoint, not a CronJob) |

### 8.1 Local-account user provisioning (HLD §8.2.2)

```
Keycloak (REGISTER/VERIFY_EMAIL/UPDATE_PASSWORD webhooks)
  → Event Consumer (HMAC verify, dedupe, queue)
  → POST /api/v1/internal/users {id=sub, tenant_id, email, username, source:"local"}
  → User Profile: RunInTx{ UserRepository.Insert (ON CONFLICT DO NOTHING);
                           if inserted: primary user_emails row + default llm_prefs + default availability;
                                        outbox.Enqueue("UserProvisioned")
                           else (a lazy stub won the race): LockLive + enrich, outbox.Enqueue("UserUpdated") }
  → 200; post-commit Invalidate(up:user) (tombstone, §6.3)
  → outbox runner publishes UserProvisioned → Audit
```

Org & Membership separately applies the queued department/role mappings (HLD §8.2.2 step 7) — that is not this service's concern.

### 8.2 Federated JIT provisioning (HLD §8.2.4)

Identical to §8.1 but triggered by `IDENTITY_PROVIDER_FIRST_LOGIN`; `source="federated"` and `saml_attributes` are included. On **subsequent** federated logins, Event Consumer calls `PATCH /internal/users/:id` (endpoint #16) to refresh SAML-derived attributes. Email always follows the IdP. For `display_name` and `job_title` the service applies **per-field override logic** (§16 B5, §4.2):

- If `display_name_overridden = false` → overwrite `display_name` from the SAML attribute ("IdP wins").
- If `display_name_overridden = true` → skip `display_name`; preserve the user's explicit choice.
- Same logic for `job_title` / `job_title_overridden`.

The override flag is set to `true` implicitly when that field is PATCHed via endpoint #3 on a `source='federated'` user, unless the same request sends the flag explicitly (the explicit value wins). The user themself (self PATCH via endpoint #3) or a `tenant_admin`/`owner` can set or reset a flag (`display_name_overridden` / `job_title_overridden`); another non-admin user gets `403` (`user_handler.go` PatchUser). Resetting to `false` re-enables IdP sync for that field. Local (`source='local'`) users are never touched by endpoint #16 for display fields — the guard on `source` is a separate outer check. Email matching uses `user_emails` (§4.2). See §16 B5 for the resolution record.

### 8.3 Dashboard header load (HLD §10.5)

```
Browser → GET /api/v1/users/:id            (self)
  → users row from Postgres (EnsureSelfProvisioned → FindByID; lazy stub if absent, §9.1a)
  → availability via AvailabilityService.GetAvailability:
      Valkey hit on up:user:{tenant}:{id} carrying availability, else Postgres + Refresh (§6.1)
  → returns display fields + availability{status, ooo_from, ooo_until, delegate_user_id, note}
```

The dashboard separately calls `POST /users:batch` to hydrate delegator/assignee names. p99 target 30 ms (HLD §3.4 read SLO).

### 8.4 LLM personalised context (HLD §8.7)

```
RAG & Generation Service (carries x-user-id) → GET /api/v1/internal/users/:id/llm-context
  → Valkey hit on up:llmctx:{tenant}:{id}
  → {preferred_model, writing_tone, templates, context_documents,
     credentials, display_name, job_title, locale, timezone}
  → RAG & Generation Service injects the inline templates/context snippets and builds the system prompt (HLD §8.7 step 5)
```

### 8.5 Approver signature retrieval (HLD §8.8)

```
Approver clicks Approve → Tender Service → GET /api/v1/internal/users/:id/signature
  → User Profile mints presigned S3 GET (TTL S3_PRESIGN_EXPIRY_SECONDS, default 5 min),
    pinned to signature_version_id, from signature_key
  → returns {signature_url:(presigned URL), signature_image_hash}
  → Tender Service renders section PDF with embedded signature,
    stores artifact + signature_hash in S3 (HLD §8.8 steps 6–7)
```

User Profile is the source of truth for the signature (HLD §5.5) but does not render or store the artifact — it only serves a freshly-minted presigned URL and the hash.

### 8.6 Set OOO with delegate (Delegation Service as coordinator, §2.3)

```
User → POST /delegations {user_id, delegate_user_id, ooo_from, ooo_until, scope, ...}

  Step 1 — Delegation Service pre-flight (before any DB write):
    SELECT status, tenant_id FROM users WHERE id = delegate_user_id
    → delegate inactive or cross-tenant → 422 returned directly to user (fast path)

  Step 2 — Delegation Service → PUT /api/v1/internal/users/:id/availability
                               {status:"ooo", ooo_from, ooo_until, delegate_user_id}
    User Profile: re-validate delegate active + same tenant
                  (defense-in-depth; catches race where delegate was disabled after step 1)
                  → 422 propagated back to the Delegation Service → 422 returned to user; no delegation row written
    User Profile: RunInTx{ LockLive(user, FOR NO KEY UPDATE); LockLive(delegate, FOR SHARE) — must be active;
                           upsert user_availability; outbox.Enqueue("UserAvailabilityChanged") }
    User Profile: Invalidate up:user + up:llmctx cache keys (tombstone, §6.3)
    → 200 OK

  Step 3 — Delegation Service RunInTx (only if step 2 succeeded):
    INSERT delegations; outbox.Enqueue("DelegationStarted")
```

Ordering matters: User Profile is called **before** the Delegation Service commits its own delegation row. This guarantees there is never a `DelegationStarted` event in the outbox without a matching `user_availability` record — the state that drove the original design had this backwards. Workflow Service consumes `UserAvailabilityChanged` for the OOO warning surface (HLD §10.5) and `DelegationStarted` for the authoritative pending-activity reroute (HLD §9.4).

### 8.7 GDPR soft-delete (HLD §8.9, §13.3)

Reached only after the §8.9 active-workflow reconciliation has passed upstream.

```
DELETE /api/v1/internal/users/:id
  → if users.status='deleted' already (or the row is gone) → 200, no-op, NO second UserDeleted event (replay-safe)
  → RunInTx{
       LockLive(user, FOR NO KEY UPDATE) → previous_status   -- (rev 0.66) the status the delete replaces,
         -- read under the row lock: a disable committing after the pre-tx read cannot yield
         -- active→deleted after an active→disabled event
       UPDATE users SET status='deleted', deleted_at=now(),
         email='deleted+'||id||'@invalid', username=NULL, display_name='Deleted user',
         display_name_overridden=false, job_title=NULL, job_title_overridden=false,
         timezone='UTC', locale='en-US', credentials='{}', phone=NULL,
         signature_erasure_pending = (signature_key IS NOT NULL)
         WHERE id = :id AND tenant_id = :tenant AND deleted_at IS NULL;   -- 0 rows → concurrent delete won → rollback, no events
         -- users_track_signature_erasure (§4.5) stamps signature_erasure_requested_at when the flag flips true
         -- Correction (rev 0.31): signature_key/signature_image_hash are NOT
         -- nulled here — they are deliberately PRESERVED while
         -- signature_erasure_pending=true so the reconciler (below) still
         -- knows which S3 object to version-erase; ClearSignatureErasurePending
         -- nulls both fields only on confirmed erasure. Previously documented
         -- as nulled immediately, which would have left the reconciler with no
         -- key to act on. timezone/locale reset was previously undocumented.
       DELETE user_availability, user_llm_preferences, user_notification_preferences, user_emails for id;
       -- ON DELETE CASCADE does NOT fire here — users row is soft-deleted (UPDATE), not hard-deleted;
       -- child rows must be explicitly deleted in the same transaction
       -- (review J1) clear INBOUND delegate pointers: any OTHER user in this tenant whose
       -- user_availability.delegate_user_id points at the now-deleted user would otherwise dangle at a
       -- scrubbed identity ("delegating to Deleted user" in the dashboard header, HLD §10.5) — a UX
       -- bug and a PII-hygiene wrinkle (a live pointer aimed at a scrubbed row). NULL the pointer;
       -- status is left UNCHANGED (the delegator is still OOO — clearing the pointer is not the same
       -- as the delegator returning; that conflation is the separate J2/§8.9 concern):
       UPDATE user_availability SET delegate_user_id = NULL
         WHERE tenant_id = <target tenant> AND delegate_user_id = :id
         RETURNING user_id;   -- idx_user_avail_delegate; the RETURNING set = the affected delegators (review K1)
       outbox.Enqueue("UserAvailabilityChanged") once per affected delegator
         (status unchanged, delegate_user_id = null) — refreshes the dashboard header + Workflow OOO surface;
       -- (review K2) the signature_erasure_pending marker set by the scrub UPDATE above is the DURABLE
       -- erasure handoff — a best-effort DeleteObject is not sufficient: it can fail silently, and under
       -- bucket versioning + CRR it only writes a delete marker (bytes survive) and doesn't reach the replica.
       outbox.Enqueue("UserDeleted");
       outbox.Enqueue("UserStatusChanged" {previous_status, new_status:"deleted"});   -- (rev 0.65/0.66)
     }   -- (actual order: scrub UPDATE + child DELETEs, UserDeleted, UserStatusChanged, then the J1 sweep)
  → (review K1) Invalidate up:user:{tenant}:{delegator} for EACH delegator returned by the sweep above,
    in addition to all up:* keys for the deleted user — otherwise the delegators' cached projection
    keeps serving the stale delegate_user_id ("delegating to Deleted user") for up to the 300 s TTL, re-serving
    the exact symptom the sweep just fixed in the DB.
  → Invalidate all up:* cache keys for the deleted user (up:user, up:llmctx, up:llmprefs, up:sig, up:notif —
    tombstones, §6.3, so an in-flight read cannot back-fill the erased profile)
  → (review K2) signature erasure — DURABLE + version-complete + cross-region, 100% reconciler-driven:
      -- Correction (rev 0.31): there is NO inline/synchronous best-effort S3 delete
      -- in this request path. An earlier design attempted one; it was removed
      -- (internal/core/service/provisioning_service.go: "Retaining the previous
      -- best-effort DeleteObject here would race with the reconciler and mask
      -- true version-count failures — so it has been removed"). SoftDelete's
      -- UPDATE above already set signature_erasure_pending=true; that marker is
      -- the entire handoff — the request path makes zero S3 calls.
      • the `signature-erasure` reconciler CronJob (§13) enumerates all pending rows and, per row,
        deletes ALL versions of s3://<bucket>/{tenant}/{id}/signature (ListObjectVersions → DeleteObjects
        with versionIds, incl. delete markers) — NOT a bare DeleteObject (versioning would otherwise retain
        the bytes) — in BOTH the primary and the CRR replica bucket (version deletes are not replicated by S3);
      • on full success (both regions, no versions remain) → clear users.signature_erasure_pending
        (and null signature_key/signature_image_hash, per the corrected UPDATE above);
      • on any failure → leave the marker set; the reconciler retries to convergence on its next run and
        pages via iam_user_profile_signature_erasure_failed_total (§11.2). A backstop S3 lifecycle rule expiring
        noncurrent versions of the signature prefix (both buckets) bounds worst-case residual (§13.1).
```

The `users.id` (= Keycloak `sub`) is retained for audit FK integrity (HLD §8.9 step 9, §13.3); only PII is scrubbed. Audit Log entries are never deleted (security records override GDPR — HLD §13.3).

**Rev 0.59 hardening.** (a) The scrub UPDATE is guarded by `deleted_at IS NULL`; a concurrent second delete (HTTP DELETE racing a `TenantOffboarded` scrub, or a redelivered scrub) matches no row, rolls back and emits no second `UserDeleted`. (b) Writes to a soft-deleted user are `404` everywhere — profile PATCH, availability, preferences, `ClearDelegatePointer` (no write) — including when `GetUser` serves the deleted row from the cache, so no GDPR-erased child row is recreated. (c) The reconciler clears with `ClearSignatureErasurePending(tenant, user, erasedKey)`, which applies only while the row is still pending on the key it listed and erased. (d) `DeleteObjects` succeeds as a call even when individual versions fail; those per-object `Errors` now fail the erasure (`delete_primary`/`delete_replica`), so the marker stays set and the next run retries — a partial erasure used to be cleared as done. (e) A new signature upload is refused with `409 signature_erasure_pending` while the marker is set (same per-user key).

The scrub UPDATE does **not** carry an `expected_version`/`If-Match` guard (§9.1) — deletion is an unconditional terminal transition that must win over any in-flight edit, so it deliberately bypasses optimistic concurrency. The `status='deleted'` short-circuit at the top of the handler and the `deleted_at IS NULL` guard on the scrub make concurrent or replayed deletes safe: the first wins and emits `UserDeleted` + `UserStatusChanged`; the rest see `deleted` (or match no row and roll back) and no-op. The §4.5 trigger still bumps `record_version` on the (single) real scrub write, which is correct.

### 8.7a Tenant offboarding — tenant-wide GDPR scrub (HLD §8.10.7, §13.3; §16 C14)

The §8.7 flow scrubs **one** user (the per-user GDPR delete driven by the Event Consumer). **Tenant offboarding** is the multi-user counterpart: when a paid tenant reaches the terminal `offboarded` state, *every* User Profile row for that tenant must be scrubbed — otherwise the tenant's per-user PII (`display_name`, `phone`, `job_title`, `credentials`, the signature S3 object, availability) would survive in this service's database after the Keycloak realm and Org & Membership's rows are gone (`tenant-offboarding-workflow.md`, O&M §15.5). Neither Realm Provisioner nor Org & Membership can reach this data — it lives in the User Profile database — so **User Profile scrubs it itself**, driven by the same terminal event.

**Trigger.** User Profile consumes **`TenantOffboarded`** (produced by the Realm Provisioner after the realm export+delete is verified) on `tenant-lifecycle-user-profile-q` (§7.1). This is a **consume-side reaction**, idempotent via `processed_events` (envelope `id`); redelivery is a safe no-op (the scrub re-selects only not-yet-scrubbed rows).

```
consume TenantOffboarded {tenant_id}
  → inbox.Handler: processed_events dedup on envelope id (skip if already recorded;
    the id is recorded only after the scrub returns nil — §4.2, §7.1)
  → ListActiveUserIDs(tenant_id) — every not-already-'deleted' user id, RLS-scoped to tenant_id
    (rev 0.54: one query, not a LIMIT 1000 loop); for each id, ProvisioningService.ScrubTenant calls
    the per-user SoftDelete (§8.7) — one user's failure is logged and the loop continues:
       apply the identical §8.7 per-row scrub in one RunInTx — **(rev 0.31: corrected to match §8.7's corrected UPDATE — signature_key/signature_image_hash are preserved, not nulled, while erasure is pending; timezone/locale reset was missing)** —
         UPDATE users SET status='deleted', deleted_at=now(), email='deleted+'||id||'@invalid',
           username=NULL, display_name='Deleted user', display_name_overridden=false,
           job_title=NULL, job_title_overridden=false, timezone='UTC', locale='en-US',
           credentials='{}', phone=NULL, signature_erasure_pending=(signature_key IS NOT NULL);
           -- id retained for audit FK integrity; signature_key/signature_image_hash preserved
           -- while erasure is pending, nulled only by ClearSignatureErasurePending on confirmed erasure
         DELETE user_availability, user_llm_preferences, user_notification_preferences, user_emails for id;
         enqueue UserDeleted {user_id} + UserStatusChanged {previous_status → deleted} (transactional outbox)
         J1 sweep: ClearInboundDelegates(id) → enqueue UserAvailabilityChanged per still-live delegator cleared
       → Invalidate all up:* cache keys for the scrubbed user (and for each cleared delegator)
  → any SoftDelete failure → the delivery is not marked processed, so redelivery retries the shortfall
  → the `signature-erasure` reconciler (§13, K2) converges each row's signature_erasure_pending
    (all versions, both regions) exactly as in the per-user path
```

**Same path as §8.7, deliberately (rev 0.54 — corrects the rev 0.26 text, which described a divergent bulk scrub that was never built):** `ScrubTenant` replays the per-user `SoftDelete` rather than a second bulk-SQL implementation, so a tenant-wide purge carries exactly the same tested guarantees as an individual delete. Consequences:
- **Per-user `UserDeleted` fan-out IS emitted.** One `UserDeleted` per scrubbed user, via the transactional outbox, exactly as `DELETE /internal/users/:id` emits it. `TenantOffboarded` remains the authoritative tenant-lifecycle signal; the per-user events keep downstream projections (Audit, AuthZ, Workflow) consistent without each consumer having to special-case tenant offboarding.
- **The J1 inbound-delegate sweep also runs.** It is not needed for correctness (delegation pointers are tenant-scoped and the whole tenant is being scrubbed), but it comes with `SoftDelete`. When a user is scrubbed while a not-yet-scrubbed delegator still points at them, the sweep clears that pointer and emits one `UserAvailabilityChanged` for the delegator. Delegators scrubbed *earlier* contribute nothing — their `user_availability` row was already deleted.
- **Event volume.** Offboarding a tenant with *N* active users emits exactly *N* `UserDeleted`, *N* `UserStatusChanged` (rev 0.65) plus 0…*N* `UserAvailabilityChanged` — **≤ 3*N* events** onto `iam.user.events`, as fast as the outbox drains. `user-audit-q` (unfiltered) receives all of them; `user-authz-q` and `user-wf-q` receive `UserDeleted`/`UserAvailabilityChanged` via their filter policies; `delegation-cascade-q` receives the `UserStatusChanged` events (acked as no-ops for `new_status=deleted`). Downstream consumers must size for this burst — a single large tenant can exceed the platform's daily baseline. Pinned by `test/unit/provisioning_service/scrub_tenant_test.go` (`TestScrubTenant_EmitsUserDeletedPerUser`, `TestScrubTenant_J1SweepEmitsAvailabilityChangedForLiveDelegator`).
- Signature erasure runs per row (the K2 marker + reconciler), so GDPR erasure is not weakened.
- **Idempotent and resumable.** A crash mid-batch leaves the remaining rows un-scrubbed; the offboarding sweep/`processed_events` semantics mean the event is retried (or redelivered) and the loop resumes on the still-live rows — matching the saga's resumability guarantee (`tenant-offboarding-workflow.md`).

New invariant **UP-scrub tenant rule (§15):** on `TenantOffboarded`, User Profile scrubs every `users` row for the tenant to the same PII-erased terminal state as a per-user GDPR delete (including durable signature erasure), retaining `id` for audit FK integrity; it is the sole service that erases User-Profile-owned PII, and it does so idempotently on the terminal event rather than via a synchronous call from O&M or a per-user fan-out from the Event Consumer. (It *emits* a per-user `UserDeleted` for each row it scrubs — rev 0.54; what it does not do is depend on an inbound per-user trigger.)

### 8.8 API sequence diagrams (per §5.3 endpoint)

A sequence diagram per §5.3 endpoint. To avoid repetition, every request first passes the shared **Request Preamble** (§8.8.0); the per-endpoint diagrams start *after* it, at the User Profile handler, assuming the `x-*` identity headers and the RLS `app.tenant_id` GUC are already established. The preamble shows AuthZ Enrichment injecting only the identity headers this service consumes (`x-tenant-id` / `x-user-id` / `x-tenant-roles`); the gateway also injects `x-plan` / `x-feature-flags` per HLD §8.3, which User Profile does not read. Every `PG` interaction is implicitly tenant-scoped by RLS (§4.3).

**Public vs internal callers in the preamble.** Endpoints 1–12 are end-user requests and the preamble applies as drawn (end-user JWT → `jwt_authn` → enrichment). The internal endpoints **8.8.13–8.8.18** are service-to-service calls on the mesh (RAG & Generation Service, Tender, Event Consumer, the Delegation Service): they do not carry an end-user JWT and so skip the `jwt_authn`/enrichment steps — identity is conveyed by mTLS plus the `x-*` headers the calling service sets (for write calls 15–17 the reserved `iam-system` principal, §4.3; for call 18 the Delegation Service's service account), and reachability is gated by NetworkPolicy (§5.1). The per-endpoint diagrams for 13–18 therefore begin directly at the User Profile handler with those headers already present, not via the public `jwt_authn` path.

#### 8.8.0 Request preamble (shared by every endpoint)

```mermaid
sequenceDiagram
    autonumber
    actor C as Caller
    participant E as Envoy Gateway
    participant AZ as AuthZ Enrichment
    participant UP as User Profile
    C->>E: HTTP request (Bearer JWT)
    E->>E: jwt_authn validate signature, iss, exp
    E->>AZ: ext_authz (gRPC)
    AZ-->>E: Allow plus x-tenant-id, x-user-id, x-tenant-roles
    E->>UP: forward request plus x-* headers (mTLS)
    Note over UP: RequireAuth, ContextMiddleware, GUC-bridge<br/>set app.tenant_id (txn-local)
    alt headers missing or invalid
        UP-->>C: 401 unauthorized
    end
```

#### 8.8.1 `GET /api/v1/users/:id` — full profile + availability

> **Rev 0.59:** the lazy self-provision branch runs only for a real caller id — `iam-system` callers carry the nil UUID as `x-user-id`, and `GET /users/00000000-…` from one is no longer "self".

**Correction (rev 0.34): this endpoint never touches Valkey.** The diagram below previously showed a cache-first read (`GET`/`SET up:user`), which does not exist on this path — `GetUserForDirectory` (other-user reads) and `EnsureSelfProvisioned` (self reads) both call Postgres directly with no cache interaction for the profile at all. This matches §6's own intro ("the cache exists to keep the hot `POST /users:batch` and `GET /llm-context` paths off Postgres") — `GET /users/:id` was never one of those two hot paths. **Update (rev 0.66/0.68):** the *profile* is still read from Postgres on both branches, but the **self** branch reads its availability through `AvailabilityService.GetAvailability`, which serves `up:user` when the entry carries availability and otherwise reads Postgres and `Refresh`es the key (§6.1, §8.8.4). The other-user branch (`GetUserForDirectory`) reads availability from Postgres with no cache interaction. `up:user` is therefore written by `BatchGetUsers` (`Fill`, availability-less) and by `GetUser`/`GetAvailability` (`Refresh`, full projection), and invalidated (tombstoned) by write paths.

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant PG as Postgres
    UP->>UP: authz self or same-tenant member
    alt caller is self
        Note over UP,PG: 9.1a lazy self-provision (EnsureSelfProvisioned)
        UP->>PG: SELECT WHERE id eq $1
        alt row exists
            PG-->>UP: row
        else no row
            UP->>PG: Insert provisional ON CONFLICT DO NOTHING plus seed plus outbox UserProvisioned (inserter only)
            PG-->>UP: provisional row
        end
        UP->>UP: GetAvailability via up:user cache, else Postgres plus Refresh (skipped if status=deleted)
    else caller reads another user (GetUserForDirectory)
        UP->>PG: SELECT WHERE id eq $1
        alt row exists
            PG-->>UP: row (soft-deleted rows returned scrubbed, not 404)
            UP->>PG: SELECT availability (skipped if status=deleted)
        else no row
            UP-->>UP: 404 user_not_found
        end
    end
    UP-->>UP: 200 profile, availability, record_version
```

#### 8.8.2 `POST /api/v1/users:batch` — hot endpoint

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant V as Valkey
    participant PG as Postgres
    UP->>UP: parse body.ids, validate UUIDs (max 200, else 400)
    UP->>V: MGET up:user keys for each id
    V-->>UP: hits plus list of misses (tombstones count as misses)
    Note over UP,V: MGET error: every id is treated as a miss (rev 0.66)
    opt misses not empty
        UP->>PG: SELECT WHERE id = ANY(misses)
        PG-->>UP: rows found (foreign-tenant ids return nothing)
        UP->>V: Fill (SET NX) each row, 300s plus jitter, no availability
    end
    UP-->>UP: 200 users in request order, missing list
    Note over UP: deleted users returned scrubbed, absent or foreign ids go to missing
```

#### 8.8.3 `PATCH /api/v1/users/:id` — update display fields

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant PG as Postgres
    participant OB as Outbox to SNS
    UP->>UP: authz self, or tenant_admin or owner
    UP->>UP: validate (tz, locale, length caps), then read expected_version
    Note over UP: if source=federated and display_name or job_title in body,<br/>set corresponding _overridden=true in UPDATE (sec 8.2, sec 16 B5)
    UP->>PG: RunInTx UPDATE users WHERE id eq $1 AND record_version eq (expected_version, else snapshot version)
    alt 0 rows (version mismatch)
        UP-->>UP: pinned expected_version: 409 version_conflict, unpinned: re-read and re-apply (up to 3 attempts, sec 9.1)
    else updated
        Note over PG: 4.5 trigger bumps record_version and updated_at
        UP->>OB: outbox.Enqueue UserUpdated plus changed_fields (same tx)
        PG-->>UP: commit
        UP->>UP: Invalidate up:user and up:llmctx keys (tombstones, sec 6.3)
        UP-->>UP: 200 profile, record_version
    end
    Note over OB: background runner publishes to iam.user.events
```

#### 8.8.4 `GET /api/v1/users/:id/availability`

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant V as Valkey
    participant PG as Postgres
    UP->>UP: authz self or same-tenant member
    UP->>V: GET up:user key
    alt hit carrying availability
        V-->>UP: availability subset (cached deleted user: 404)
    else miss, tombstone, or batch entry without availability
        UP->>PG: SELECT users (404 if missing or deleted), SELECT availability WHERE user_id eq $1
        PG-->>UP: rows
        UP->>V: Refresh up:user with user plus availability (replaces a batch entry, never a tombstone)
    end
    UP-->>UP: 200 status, ooo_from, ooo_until, delegate_user_id, note
```

#### 8.8.5 `PUT /api/v1/users/:id/availability` — set OOO + delegate

> **Rev 0.59:** a target that is soft-deleted is `404` (its `user_availability` row was hard-deleted by the GDPR scrub and must not be recreated). A non-`ooo` status with a window that has **already started** (`ooo_from <= now()`) stores the window as NULL — kept, the activation sweep (§8.9a) would flip the user straight back to `ooo` (e.g. a client that GETs, sets `available` to return early and PUTs the rest unchanged); a future window with a non-`ooo` status is a scheduled absence and is kept. A database failure while validating the delegate is `503 dependency_unavailable`, not `422 invalid_delegate`.

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant PG as Postgres
    participant OB as Outbox to SNS
    UP->>UP: authz self, or tenant_admin or owner
    UP->>UP: validate OOO window (ooo_until not before ooo_from, a future window with non-ooo status must be complete)
    UP->>PG: RunInTx LockLive user FOR NO KEY UPDATE (404 if deleted)
    opt delegate_user_id present
        UP->>PG: LockLive delegate FOR SHARE, status must be active
        PG-->>UP: status (else 422 invalid_delegate)
    end
    opt status ooo with a future ooo_from
        UP->>PG: SELECT current availability
        Note over UP: no absence in progress: keep current status (expired ooo counts as available)<br/>absence in progress: overlapping window extends it, later separate window is 409 ooo_window_conflict
    end
    UP->>PG: UPSERT user_availability plus outbox UserAvailabilityChanged (same tx)
    PG-->>UP: commit
    UP->>UP: Invalidate up:user AND up:llmctx keys (rev 0.34: llmctx embeds AvailabilityStatus — must not serve stale 'available' after a status change)
    UP-->>UP: 200 availability
    Note over UP,OB: user/admin direct availability set, for OOO-with-delegate Delegation Service calls endpoint 18 (sec 2.3, sec 8.6)
```

**As built (rev 0.66) — locking and future windows.** The whole write runs under `LockLive` on the user's live row (`FOR NO KEY UPDATE`), so it serialises with a concurrent GDPR delete (which would otherwise see its erased availability row recreated) and with every other per-user write; the delegate is locked `FOR SHARE` and must be `active`, so a concurrent disable/delete of the delegate waits and its inbound-delegate sweep then clears the pointer set here. A non-`ooo` status with a *future* window must carry a **complete** window (`ooo_from` and `ooo_until`, else `422 invalid_ooo_window`) — a half window would make the activation sweep violate `chk_ooo_window`. Scheduling a future `ooo` window (`scheduleFutureOOO`): if no absence is in progress (an `ooo` row whose `ooo_until` has passed counts as available), the current status is kept and the window stored; if one **is** in progress, an overlapping/adjacent window **extends** it (status stays `ooo`, `ooo_from` kept, `ooo_until` = the later end) and a later **separate** window returns **`409 ooo_window_conflict`** (it used to keep the user `ooo` through the gap).

**Correction (rev 0.43): the UPSERT no longer always writes the caller's requested `status` verbatim.** This diagram (and §8.6/§8.9 below) previously implied `status:"ooo"` in the request always became `status='ooo'` in the row immediately. As built, `SetAvailability` computes `effectiveStatus` first: if the request is `status:"ooo"` **and** `ooo_from` is in the future (`ooo_from > now()`; there is no clock-skew tolerance in the as-built check), the row is upserted with the caller's *current* status unchanged — `ooo_from`/`ooo_until`/`delegate_user_id`/`note` are still persisted, so the window is on record — and `status` only flips to `'ooo'` when a new in-process sweep (`AvailabilityService.ActivatePendingOOO`, wired into the existing `runOOOSweep` ticker alongside `SweepExpiredOOO`, §8.9) reaches `ooo_from`. This closes a cross-service bug: the Delegation Service creating a delegation with a future `starts_at` used to call this endpoint immediately with `status:"ooo"`, marking the delegator OOO — and routing Workflow to the delegate — before the leave actually began. A request with no `ooo_from`, or one at or before `now`, still activates immediately as before. See `iam-delegation`'s LLD revision 2.5 / `ARCHITECTURE.md` DLG-D25 for the coordinated fix on that side (it independently defers `DelegationStarted` and this call until `starts_at`, so in practice both sides now agree — but this service's own guard holds regardless of what any caller sends).

#### 8.8.6 `GET /api/v1/users/:id/llm-preferences`

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant V as Valkey
    participant PG as Postgres
    UP->>UP: authz self, or tenant_admin or owner (private)
    UP->>V: GET up:llmprefs key (rev 0.34: corrected — this is the raw-preferences cache key, distinct from up:llmctx, which caches the separate aggregated /llm-context read model, §5.4/§8.8.13)
    alt hit
        V-->>UP: llm prefs
    else miss
        UP->>PG: SELECT user_llm_preferences WHERE user_id eq $1
        PG-->>UP: row (schema defaults if none)
        UP->>V: Fill (SET NX) cache
    end
    UP-->>UP: 200 preferred_model, writing_tone, templates, context_documents
```

#### 8.8.7 `PUT /api/v1/users/:id/llm-preferences`

> **Rev 0.59:** a body that changes nothing (`{}`, or only `expected_version`) is a no-op `200` with the current preferences — no write and no event (a `UserUpdated` with no `changed_fields` violates its schema, `minItems: 1`, and used to fail the request with 500). A pinned `expected_version` that is already stale still returns 409.

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant PG as Postgres
    participant OB as Outbox to SNS
    UP->>UP: authz self only
    UP->>UP: validate preferred_model against allow-list from RAG & Generation Service (TTL-cached, else 422 unknown_model), then expected_version
    UP->>PG: RunInTx LockLive user, read current prefs, merge request fields (read-merge-write in the tx, rev 0.66), UPSERT user_llm_preferences WHERE record_version plus outbox UserUpdated
    alt version mismatch
        UP-->>UP: 409 version_conflict
    else ok
        PG-->>UP: commit
        UP->>UP: Invalidate up:llmprefs AND up:llmctx keys (rev 0.34: previously showed up:llmctx only — the raw-prefs cache this very endpoint owns was missing)
        UP-->>UP: 200 llm_preferences, record_version
    end
```

#### 8.8.8 `GET /api/v1/users/:id/notification-preferences`

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant V as Valkey
    participant PG as Postgres
    UP->>UP: authz self, or tenant_admin or owner (private)
    UP->>V: GET up:notif key
    alt hit
        V-->>UP: notification prefs
    else miss
        UP->>PG: SELECT user_notification_preferences WHERE user_id eq $1 (all event_types)
        PG-->>UP: rows
        UP->>V: Fill (SET NX) cache
    end
    UP-->>UP: 200 preferences list of event_type, channels, urgency_threshold
```

#### 8.8.9 `PUT /api/v1/users/:id/notification-preferences` — replace full set

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant PG as Postgres
    participant OB as Outbox to SNS
    UP->>UP: authz self only
    UP->>UP: validate channels and urgency_threshold (else 422)
    UP->>PG: RunInTx LockLive user (PreferencesService.WithUserLock, rev 0.66), UPSERT rows in body, DELETE rows not in body, outbox UserUpdated
    PG-->>UP: commit
    UP->>UP: Invalidate up:notif key
    UP-->>UP: 200 preferences
```

#### 8.8.10 `POST /api/v1/users/:id/signature` — request presigned upload URL

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant S3 as S3
    UP->>UP: authz self only
    UP->>UP: validate content_type in png or jpeg (SVG rejected), size up to 1MB, 409 while erasure pending
    UP->>UP: presign rate limit (Valkey counter, per-replica fallback on Valkey error, sec 10.5)
    UP->>S3: presign PUT with Content-Type, content-length-range 0 to 1MB, SSE-KMS
    S3-->>UP: presigned URL
    UP-->>UP: 200 upload_url, object_key tenant_id/user_id/signature, expires_in = S3_PRESIGN_EXPIRY_SECONDS (default 300)
    Note over UP,S3: no DB write, S3 enforces the bound conditions at upload time
```

#### 8.8.11 `PUT /api/v1/users/:id/signature` — confirm upload

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant S3 as S3
    participant PG as Postgres
    participant OB as Outbox to SNS
    UP->>UP: authz self, require object_key = tenant/user/signature, 409 while erasure pending
    UP->>S3: HeadObject plus stream bytes
    S3-->>UP: object bytes
    UP->>UP: recompute SHA-256 server-side
    alt hash mismatch (server hash != client-supplied hash)
        UP-->>UP: 422 hash_mismatch (no DB write, no S3 delete — object orphaned)
        Note over UP,S3: S3 object left in place, orphaned objects cleaned by lifecycle rule.<br/>Client must re-presign, re-upload, and re-confirm with a correct hash.
    else hash matches
        UP->>PG: RunInTx UPDATE users SET signature_key, signature_image_hash, signature_version_id (CAS on record_version, sec 9.1) plus outbox UserUpdated
        PG-->>UP: commit
        UP->>UP: Invalidate up:user and up:sig keys
        UP-->>UP: 201 (or 200 if replacing)
    end
```

#### 8.8.12 `DELETE /api/v1/users/:id/signature`

**Correction (rev 0.34): this is the same reconciler-only erasure model as §8.7's GDPR soft-delete, not an immediate DB-null + synchronous S3 delete.** `ClearSignature` (`internal/core/service/user_service.go`) is a no-op if the user has no signature; otherwise it sets `signature_erasure_pending = true` while deliberately **preserving** `signature_key`/`signature_image_hash` (they're needed so the reconciler knows which object to act on) and makes **zero S3 calls** in the request path — identical in spirit to the correction already made to §8.7. The as-built `signature_handler.go`'s own swaggo `@Description` previously claimed "S3 delete is synchronous with a 10 s timeout," directly contradicting the code three lines below it; both the handler annotation and this diagram are corrected together.

```mermaid
sequenceDiagram
    autonumber
    participant UP as User Profile
    participant PG as Postgres
    participant OB as Outbox to SNS
    UP->>UP: authz self, or tenant_admin or owner
    UP->>PG: FindByID — no-op (200/204 without further action) if signature_key already empty
    UP->>PG: RunInTx UPDATE users SET signature_erasure_pending=true (signature_key/hash PRESERVED; trigger stamps signature_erasure_requested_at) plus outbox UserUpdated{changed_fields:[signature_key,signature_image_hash]}
    PG-->>UP: commit
    UP->>UP: Invalidate up:user and up:sig keys
    UP-->>UP: 204
    Note over UP,OB: Zero S3 calls in this request path. The signature-erasure reconciler (§13, CronJob)<br/>later deletes all versions in primary + CRR replica buckets and clears<br/>signature_key/signature_image_hash/signature_erasure_pending via ClearSignatureErasurePending.
```

#### 8.8.13 `GET /api/v1/internal/users/:id/llm-context` — RAG & Generation Service

```mermaid
sequenceDiagram
    autonumber
    participant LLM as RAG & Generation Service
    participant UP as User Profile
    participant V as Valkey
    participant PG as Postgres
    LLM->>UP: GET llm-context (carries calling user x-user-id and x-tenant-id)
    UP->>V: GET up:llmctx key
    alt hit
        V-->>UP: context
    else miss
        UP->>PG: SELECT users JOIN user_llm_preferences WHERE id eq $1
        PG-->>UP: row (defaults if no prefs row, never 404 for existing user)
        UP->>V: Fill (SET NX) cache — skipped while tombstoned
    end
    UP-->>LLM: 200 {preferred_model, writing_tone, templates,<br/>context_documents, credentials, display_name, job_title, locale, timezone}
```

#### 8.8.14 `GET /api/v1/internal/users/:id/signature` — Tender Service

```mermaid
sequenceDiagram
    autonumber
    participant T as Tender Service
    participant UP as User Profile
    participant PG as Postgres
    participant S3 as S3
    T->>UP: GET signature (approval artifact, 8.8)
    UP->>PG: SELECT signature_key, signature_image_hash WHERE id eq $1
    alt no signature
        UP-->>T: 404
    else has signature
        PG-->>UP: signature_key plus hash plus signature_version_id (up:sig cache first, Fill on miss)
        UP->>S3: presign GET pinned to versionId (TTL S3_PRESIGN_EXPIRY_SECONDS, default 5 min)
        S3-->>UP: presigned URL
        UP-->>T: 200 signature_url presigned, signature_image_hash
    end
```

#### 8.8.15 `POST /api/v1/internal/users` — provisioning (Event Consumer)

```mermaid
sequenceDiagram
    autonumber
    participant EC as Event Consumer
    participant UP as User Profile
    participant PG as Postgres
    participant OB as Outbox to SNS
    Note over EC,UP: x-tenant-id is target tenant, x-user-id is iam-system principal
    EC->>UP: POST internal/users id, tenant_id, email, username, display_name, source (Idempotency-Key)
    UP->>UP: body tenant_id must equal x-tenant-id (else 400 tenant_mismatch)<br/>Idempotency-Key replay: same body returns cached 200, different body 422 idempotency_key_reuse
    UP->>PG: SELECT row (deleted: 404, fully provisioned: 200 replay, no write)
    alt no row
        UP->>PG: RunInTx Insert ON CONFLICT (id, tenant_id) DO NOTHING
        UP->>PG: if inserted: primary user_emails (is_primary=true, verified_at=now()), user_availability, user_llm_preferences, last_idp_sync_at
        UP->>OB: if inserted: outbox.Enqueue UserProvisioned (same tx)
    else provisional stub (or lost the insert race)
        UP->>PG: RunInTx LockLive FOR NO KEY UPDATE plus re-read, Upsert (enrich, clear provisional, status untouched)<br/>WHERE deleted_at IS NULL and row actually changes, UpsertPrimaryEmail, TouchLastIdpSync
        UP->>OB: outbox.Enqueue UserUpdated with changed identity fields (same tx)
    end
    PG-->>UP: commit
    UP->>UP: Invalidate up:user
    UP-->>EC: 200 (existing or newly enriched row)
```

#### 8.8.16 `PATCH /api/v1/internal/users/:id` — Keycloak-derived change (e.g. email)

**Empty `status`:** `"status": ""` is treated as **not provided** (`internal_handler.go`, `PatchIdentity`): a body containing only `{"status":""}` is `400 EMPTY_PATCH`, and alongside other fields the status is left unchanged (it used to reach the `user_status` enum and return `500`).

**Correction (rev 0.34): the write is a Go-level value-equality diff, not a single conditional SQL `UPDATE`/`CASE WHEN` evaluated at the DB.** `ProvisioningService.PatchIdentity` (`internal/core/service/provisioning_service.go`) loads the row, computes `changedFields` in Go by comparing each incoming value against the stored one (respecting `_overridden` flags), and **skips the transaction entirely** (no `UPDATE`, no event, no cache invalidation) when nothing actually changed — not just individual fields. `email`'s diff additionally gates the `user_emails` UPSERT (`emailChanged`), because an identical-value email replay would otherwise still soft-delete-and-reinsert the primary-email row and fire two spurious `sync_primary_email` mirror updates (§4.5). Also corrected: cache invalidation deletes three keys (`up:user`, `up:llmctx`, `up:sig`), not `up:user` alone — `up:sig` matters because a user transitioning to `disabled` should not keep serving a cached signature ref to the Approver workflow.

```mermaid
sequenceDiagram
    autonumber
    participant EC as Event Consumer
    participant UP as User Profile
    participant PG as Postgres
    participant OB as Outbox to SNS
    EC->>UP: PATCH internal/users/:id {email, display_name, job_title, event_time, ...} (iam-system principal)
    UP->>PG: SELECT current row
    UP->>UP: recency guard (review L2) — if event_time <= users.last_idp_sync_at → SKIP (stale/reordered webhook), 200 no-op
    UP->>UP: Go-level value-equality diff per field (email, username, display_name/job_title respecting _overridden, credentials, status) → changedFields[]
    alt changedFields empty AND no event_time
        UP-->>EC: 200 no-op (transaction never opened)
    else
        UP->>PG: RunInTx UPDATE users SET (only fields that actually changed) plus last_idp_sync_at=event_time,<br/>  UPSERT user_emails only if emailChanged (new primary, old kept as history)
        UP->>OB: outbox.Enqueue UserUpdated, changedFields (only when non-empty)
        UP->>OB: plus UserStatusChanged {previous_status, new_status} when status changed (rev 0.65)
        UP->>PG: if active to disabled: inbound-delegate sweep plus UserAvailabilityChanged per delegator
        PG-->>UP: commit
        UP->>UP: Invalidate up:user, up:llmctx, up:sig keys (plus up:user for each swept delegator)
        UP-->>EC: 200
    end
    Note over OB: AuthZ Enrichment consumes UserUpdated only when email changed
    Note over UP,PG: display_name / job_title skipped when _overridden=true (sec 8.2, sec 16 B5)
    Note over UP,PG: stale event_time (<= last_idp_sync_at) skipped — no email/name regression (review L2)
```

**Recency guard — out-of-order IdP webhooks can't regress attributes (review L2).** Endpoint 16 applies `email`/`display_name`/`job_title` from Keycloak, and its SQS-sourced upstream (the Event Consumer) is **unordered** — concurrent processing or a retry can deliver two distinct change webhooks for the same user out of order, so a stale change arriving last would otherwise regress `users.email` (and the `user_emails` primary) to an outdated value. `processed_events`-style dedup covers exact **replays**, not **reordering**. So the PATCH carries the source webhook's CloudEvents `time` as `event_time`, and endpoint 16 applies the change **only if `event_time > users.last_idp_sync_at`** (or `last_idp_sync_at IS NULL`), advancing `last_idp_sync_at = event_time` in the same `UPDATE`; a stale/reordered event is a **200 no-op** (skipped, no `UserUpdated` emitted, `iam_user_profile_stale_idp_sync_skipped_total` incremented, §11.2). This makes the attribute projection **order-independent** (newest IdP change wins), the same last-writer-wins-by-producer-time discipline as the Org & Membership EVT-14 guard. It is a **consume-side** guard needing only the `time` the webhook envelope already carries; the Event Consumer may *additionally* serialize per-user for defence in depth, but correctness no longer depends on EC ordering. (This applies only to the IdP-driven attribute sync; user-initiated `PATCH /users/:id` (endpoint 3) continues to use `record_version` optimistic locking, §9.1.)

**Disable → clear inbound delegate pointers (review J1/K1).** When this internal PATCH transitions a user to `status='disabled'`, the handler runs the **same inbound-pointer sweep** as the GDPR delete (§8.7): in the same `RunInTx`, `UPDATE user_availability SET delegate_user_id = NULL WHERE tenant_id = <target> AND delegate_user_id = :id RETURNING user_id, status, ooo_from, ooo_until, note`, then `outbox.Enqueue("UserAvailabilityChanged")` per affected delegator (status unchanged), **and post-commit `Invalidate up:user:{tenant}:{delegator}` for each delegator in the `RETURNING` set** (review K1) — otherwise their cached projection re-serves the stale delegate pointer for up to the 300 s TTL, defeating the sweep. A `disabled` user holds no session and cannot act on rerouted work, so leaving them as another user's displayed delegate is misleading — and it is consistent with the Delegation Service, whose `delegations` require an **active** delegate (DEL-1), so the Delegation Service ends the authoritative grant when the delegate is disabled. The delegator's own `status` is left untouched (they remain OOO). Re-enabling the delegate does **not** silently resurrect the pointer (it doesn't resurrect the Delegation Service's ended grant either); the delegator re-selects a delegate if still needed. An `enable` transition (`disabled → active`) runs no sweep.

**Bug fix (rev 0.44, Bug 2): "status unchanged" above was documented correctly but implemented incorrectly.** As built (before this revision), `sweepInboundDelegatesTx` built the per-delegator `UserAvailabilityChanged` event from a **synthetic** `domain.Availability{Status: available}` rather than reading the row `ClearInboundDelegates`'s `UPDATE ... RETURNING` had just returned — so an OOO delegator whose delegate was disabled was reported as `available` with no `ooo_from`/`ooo_until`, directly contradicting this section's own documented invariant. Fixed by widening `ClearInboundDelegates`'s `RETURNING` clause (shown above) and changing `port.AvailabilityRepository.ClearInboundDelegates`'s return type from `[]uuid.UUID` to `[]*domain.Availability`, so the event is now built from the actual row. Also affects §8.7's `DELETE` path below (same shared `sweepInboundDelegatesTx` helper). See the Delegation Service's LLD (revision 2.6, DLG-D26) for the Bug 2 fix on that side, which depends on the new `UserUpdatedPayload.status` field documented in §10.

**Terminal-state guard — deleted is not reversible via this endpoint (rev 0.49).** Immediately after loading the row, `PatchIdentity` checks `user.Status == 'deleted'` and returns `ErrUserNotFound` (404) before the recency guard or the value-diff run. `FindByID` returns soft-deleted rows by design (§5.4), so without this check a reordered/replayed webhook — e.g. a stale `{"status":"active"}` PATCH delivered after the delete — would flip `status` away from `'deleted'` while `deleted_at` stayed set, leaving a partially-undead row: still scrubbed (email/username/job_title still nulled from the soft-delete), but no longer reporting as deleted. This mirrors `Provision`'s existing resurrection guard (§8.8.15) and `UserService.GetUser`'s conversion of `status='deleted'` to `ErrUserNotFound` for the other mutation endpoints (§5.4). Defense-in-depth at the DB layer: `Update`'s `WHERE` clause now also requires `deleted_at IS NULL` (previously it only rejected writes whose *target* status value was `'deleted'`, not writes against a row already in that state) — this closes the `FindByID`→`Update` TOCTOU window where a concurrent `SoftDelete` lands in between; `Update` already returns `ErrUserNotFound` on 0-rows-affected for the pre-existing "row disappeared" case, so no new error path was introduced.

#### 8.8.17 `DELETE /api/v1/internal/users/:id` — soft-delete + PII scrub (GDPR)

```mermaid
sequenceDiagram
    autonumber
    participant EC as Event Consumer or lifecycle
    participant UP as User Profile
    participant PG as Postgres
    participant S3 as S3
    participant OB as Outbox to SNS
    Note over EC,UP: reached only after HLD sec 8.9 active-workflow reconciliation
    EC->>UP: DELETE internal/users/:id (iam-system principal)
    alt already status deleted (or concurrent delete won)
        UP-->>EC: 200 no-op (no second UserDeleted)
    else
        UP->>PG: RunInTx LockLive FOR NO KEY UPDATE (previous_status), scrub PII WHERE deleted_at IS NULL<br/>(signature_erasure_pending=(signature_key IS NOT NULL), review K2), DELETE availability + llm_prefs + notif_prefs + user_emails,<br/>outbox UserDeleted + UserStatusChanged(previous_status to deleted),<br/>clear inbound delegate pointers (UPDATE user_availability SET delegate_user_id=NULL … RETURNING, review J1/K1) + UserAvailabilityChanged×N
        PG-->>UP: commit (id retained for audit FK)
        UP->>UP: Invalidate all up:* keys for :id AND up:user:{tenant}:{delegator} for each RETURNING delegator (K1)
        UP-->>EC: 200
    end
    Note over UP,S3: zero S3 calls in this request path — the signature-erasure reconciler (sec 13) deletes ALL versions<br/>in PRIMARY + CRR replica and clears the marker, retrying to convergence and paging via<br/>iam_user_profile_signature_erasure_failed_total (sec 11.2), lifecycle rule backstops noncurrent versions
```

#### 8.8.18 `PUT /api/v1/internal/users/:id/availability` — Delegation Service coordinator (§2.3, §8.6)

```mermaid
sequenceDiagram
    autonumber
    participant U  as User
    participant DEL as Delegation Service
    participant UP as User Profile
    participant PG as Postgres
    participant OB as Outbox to SNS
    U->>DEL: POST /delegations {delegate_user_id, ooo_from, ooo_until, scope, ...}
    DEL->>DEL: pre-flight: validate delegate active + same tenant<br/>(SELECT users WHERE id=delegate, no DB write yet)
    alt delegate invalid or cross-tenant
        DEL-->>U: 422 immediately (no state written)
    else delegate valid
        Note over DEL,UP: iam-system principal, target tenant x-tenant-id
        DEL->>UP: PUT internal/users/:id/availability {status:"ooo", ooo_from, ooo_until, delegate_user_id}
        UP->>UP: re-validate delegate active + same tenant<br/>(defense-in-depth — catches race since DEL pre-flight)
        alt re-validation fails (race)
            UP-->>DEL: 422
            DEL-->>U: 422 (no delegation row written)
        else
            UP->>PG: RunInTx LockLive user + delegate (FOR SHARE), UPSERT user_availability plus outbox UserAvailabilityChanged
            PG-->>UP: commit
            UP->>UP: Invalidate up:user and up:llmctx keys
            UP-->>DEL: 200 availability
            DEL->>PG: RunInTx INSERT delegations plus outbox DelegationStarted
            PG-->>DEL: commit
            DEL-->>U: 201 delegation
        end
    end
    Note over UP,OB: Workflow Service consumes UserAvailabilityChanged for OOO warning surface (HLD sec 10.5)<br/>DelegationStarted drives authoritative pending-activity reroute (HLD sec 9.4)
```

**Ending a delegation via #18 (review J2).** The diagram above is the **create** path. When the Delegation Service later **ends** the delegation (expiry, admin cancel, or delegate-removed §8.8), it clears only the delegate pointer — via #18 with **`{delegate_user_id: null}`** or, as built, via **#19 `DELETE /internal/users/:id/availability/delegate?delegate_user_id=<ended delegate>`** (`ClearDelegatePointer`: `LockLive`, CAS on `record_version` with the §9.1 retry, conditional on the named delegate, no-op with no event when already empty or the user is deleted) — and `UserAvailabilityChanged` is emitted, leaving `status` and `ooo_until` as they are. The `DelegationEnded` consumer (§7.1) is the durable fallback for the same clear. #18 deliberately does **not** accept "end the OOO" as a Delegation Service action: whether the user is back is User Profile's to decide (the §8.9 Path B `ooo_until` sweep, or the user's own endpoint #5). This keeps a single owner for the availability *status* (User Profile) and prevents an early delegation end from wrongly flipping a still-away user to `available` (§8.9 Path A).

### 8.9 OOO expiry auto-reset (in-process sweep)

**Correction (rev 0.31): this is not a Kubernetes CronJob.** `runOOOSweep` (`cmd/server/main.go`) is a background goroutine started alongside the server's other long-running workers, driven by an in-process `time.Ticker` at `OOO_SWEEP_INTERVAL_SECONDS` (default 60 s, §12, exponential backoff up to 10 min on repeated errors). There is no separate CronJob resource, no external process, and no RPC call between components — the diagram below previously showed a `CronJob (k8s)` participant calling back into the service per row (`CJ->>UP: internal resetAvailability(...)`); in reality one process (`AvailabilityService.SweepExpiredOOO`) does the SELECT and the atomic per-row updates directly, in-process. The repo's only actual CronJob resource is the unrelated K2 signature-erasure reconciler (`deploy/helm/templates/signature-erasure-cronjob.yaml`, §13).

When a user sets OOO with an `ooo_until` timestamp, two mechanisms work together to ensure the status is cleared automatically:

**Path A — Delegation-driven OOO (Delegation Service coordinator)**

When the delegation was created by the Delegation Service (§8.6, §8.8.18), the Delegation Service owns the *delegate-pointer* side of the end — but **not** the user's availability status (review J2). On **any** delegation end (natural expiry, admin cancel, or delegate-removed §8.8), the Delegation Service calls endpoint #18 with **`{delegate_user_id: null}` only** — clearing the now-defunct delegate pointer while leaving `status` and `ooo_until` untouched — and it does **not** send `status: available`. The reason: *a delegation ending is not the same event as the delegator returning.* An **early** termination — the delegate is removed from the tenant (Delegation Service §8.8), or an admin cancels the grant — while the user is still inside their OOO window must leave the user `ooo` (they are still away, just without a delegate), not silently mark them available and assignable. The user's transition back to `available` is owned entirely by User Profile: either **Path B** below (the `ooo_until` sweep resets the whole row when the window elapses) or the user's own explicit `PUT /availability {status:available}` (endpoint #5). In the normal §8.6 case where the delegation's `ends_at` equals the OOO `ooo_until`, Path B resets the row at exactly that instant regardless of the Delegation Service, so no `available` assertion from the Delegation Service is needed there either — the two paths converge. Endpoint #18 clearing only the pointer still emits `UserAvailabilityChanged`, so the dashboard header and Workflow OOO surface refresh to drop the delegate while keeping the OOO warning.

**Path B — User-self-set OOO (with `ooo_until`)**

When a user or admin sets OOO directly via `PUT /api/v1/users/:id/availability` (endpoint #5, §8.8.5), no external coordinator clears it. The in-process sweep (above) runs every minute by default and resets expired rows itself.

**Sweep logic:**

`SweepExpiredOOO` first identifies candidates with a bare `SELECT` (no UPDATE), then performs the atomic per-row reset itself, in the same process:

```sql
-- Step 1: identify expired rows across every tenant (sysPool, BYPASSRLS — §4.4; read-only)
SELECT user_id, tenant_id
FROM   user_availability
WHERE  status = 'ooo' AND ooo_until IS NOT NULL AND ooo_until < now();

-- Step 2: for each candidate, its own RunInTx (ResetExpiredOOOAtomic)
UPDATE user_availability
SET    status = 'available', ooo_from = NULL, ooo_until = NULL, delegate_user_id = NULL, note = ''
WHERE  user_id = $1 AND tenant_id = $2
  AND  status = 'ooo'                                   -- idempotent: no-op if already reset
  AND  ooo_until IS NOT NULL AND ooo_until < now()      -- idempotent: no-op if ooo_until was pushed forward
RETURNING user_id, tenant_id;
-- outbox.Enqueue UserAvailabilityChanged committed in the same transaction
```

The UPDATE and `outbox.Enqueue` commit in the same `RunInTx` (transactional outbox — no dual-write risk). The `WHERE` re-check inside the handler makes the sweep idempotent: if the Delegation Service already cleared the row via endpoint #18 (Path A) between the SELECT and the handler call, the UPDATE matches zero rows and no event is enqueued.

The candidate scan is served by `user_availability_ooo_sweep_idx` (`(ooo_until) WHERE status = 'ooo' AND ooo_until IS NOT NULL`, §4.2), so it touches only OOO rows and is near-instant even at scale.

**Timing and lag:** The sweep ticker fires every `OOO_SWEEP_INTERVAL_SECONDS` (default 60 s, §12). A user whose `ooo_until` just passed may see up to 60 s of stale `ooo` status. This is acceptable for a presentation-layer flag; the authoritative delegation record at the Delegation Service already has hard time bounds.

**Sequence diagram:**

```mermaid
sequenceDiagram
    autonumber
    participant SW as User Profile (in-process ticker, runOOOSweep)
    participant PG as Postgres
    participant VK as Valkey
    participant OB as Outbox to SNS

    SW->>PG: SELECT user_id, tenant_id FROM user_availability (sysPool)<br/>WHERE status='ooo' AND ooo_until IS NOT NULL AND ooo_until < now()
    PG-->>SW: candidate rows (may be empty)
    loop for each expired row, in-process (no RPC boundary)
        SW->>PG: RunInTx UPDATE user_availability SET status='available', ooo_*=NULL<br/>WHERE user_id=$1 AND tenant_id=$2 AND status='ooo' AND ooo_until < now()<br/>+ outbox.Enqueue UserAvailabilityChanged {status:'available', ooo_from:null, ooo_until:null}
        Note over SW,PG: UPDATE and outbox row commit atomically (transactional outbox).<br/>WHERE re-checks ooo_until so a concurrent reset (Path A) makes this a no-op.
        PG-->>SW: commit
    end
    Note over SW,VK: Correction (rev 0.31): cache invalidation runs post-commit for ALL reset rows,<br/>and deletes BOTH up:user:{tenant}:{id} AND up:llmctx:{tenant}:{id} — not up:user alone.
    SW->>VK: Invalidate up:user:{tenant}:{id}, up:llmctx:{tenant}:{id} (per reset row, tombstones)
    Note over OB: Outbox runner picks up UserAvailabilityChanged → SNS iam.user.events<br/>Workflow Service clears any OOO warning surface (HLD sec 10.5)
```

**No duplicate event with Path A:** If the Delegation Service calls endpoint #18 to clear OOO before the sweep fires, `ooo_until` is already `NULL` and `status` is already `'available'` — the sweep's `WHERE` clause matches nothing, so no second event is emitted.

### 8.9a OOO activation auto-start (in-process sweep, rev 0.43)

The counterpart to §8.9's expiry sweep: when `SetAvailability` (§8.8.5, corrected above) defers a future-dated `ooo_from`, something still has to flip `status → 'ooo'` once that time arrives. `AvailabilityService.ActivatePendingOOO` runs on the **same** ticker as `SweepExpiredOOO` (`runOOOSweep`, §8.9) — one goroutine, one tick, both sweeps run in sequence — so there is no separate CronJob or ticker for this.

**Sweep logic:** a single `UPDATE ... RETURNING` (`ActivatePendingOOOAtomic` on `postgres.AvailabilityRepository`) both activates and handles the "missed window" edge case (the service was down through the entire OOO window, so by the time the row is picked up `ooo_until` has *also* already passed) in one statement:

```sql
UPDATE user_availability
SET status = CASE WHEN ooo_until > now() THEN 'ooo' ELSE status END,
    ooo_from = CASE WHEN ooo_until IS NULL OR ooo_until <= now() THEN NULL ELSE ooo_from END,
    ooo_until = CASE WHEN ooo_until IS NULL OR ooo_until <= now() THEN NULL ELSE ooo_until END,
    delegate_user_id = CASE WHEN ooo_until IS NULL OR ooo_until <= now() THEN NULL ELSE delegate_user_id END,
    note = CASE WHEN ooo_until IS NULL OR ooo_until <= now() THEN '' ELSE note END
WHERE user_id = $1 AND tenant_id = $2
  AND status <> 'ooo' AND ooo_from IS NOT NULL AND ooo_from <= now()
RETURNING user_id, tenant_id, status, ooo_from, ooo_until, delegate_user_id, note;
```

If `ooo_until` is still in the future, the row activates normally. If `ooo_until` has *also* already elapsed — **or is NULL (a half window, rev 0.66)** — the row instead has its stale scheduling fields cleared (activating a half window would violate `chk_ooo_window`, fail on every tick and back the sweep off for every tenant; `SetAvailability` no longer accepts one, §8.8.5) (`status` left as-is, `ooo_from`/`ooo_until`/`delegate_user_id`/`note` reset) rather than being activated into a window that already ended — avoiding a row stuck "about to start OOO" forever. A new partial index, `user_availability_ooo_activation_idx` on `(ooo_from) WHERE status <> 'ooo' AND ooo_from IS NOT NULL` (in `000001_schema`; rev 0.67 folded it in), keeps the candidate `SELECT` cheap. Cache invalidation (`up:user`/`up:llmctx`) and the `UserAvailabilityChanged` event follow the same pattern as §8.9's expiry sweep. Exposed to the service layer as an optional `port.OOOActivator` capability — deliberately **not** a new required method on `AvailabilityRepository`, since several hand-rolled test fakes across the suite implement that interface and a required method would have forced changes to all of them for no behavioral gain; `ActivatePendingOOO` type-asserts and no-ops (with a `Warn` log) if the concrete repository doesn't implement it.

**Event payload (rev 0.59):** the `UPDATE ... RETURNING` returns `ooo_from`, `ooo_until`, `delegate_user_id` and `note` as well, so the activation's `UserAvailabilityChanged` carries the window and `delegate_user_id` — activation is the moment work starts routing to the delegate; the event used to carry only `user_id`/`tenant_id`/`status`.

This closes the User Profile side of a cross-service bug: a delegation created with a future `starts_at` used to make this service show the delegator as OOO immediately. See `iam-delegation`'s LLD revision 2.5 for the coordinated Delegation Service fix (DLG-D25).

---

## 9. Concurrency, Consistency, and Failure Handling

### 9.1 Optimistic concurrency

Profile and preference updates use the monotonic **`record_version`** column (§4.2, bumped by the §4.5 trigger) as the version token — not `updated_at`, because timestamp equality is unreliable under sub-millisecond concurrent writes. `PATCH`/`PUT` requests carry the version the client last read as an `expected_version` body field. **Correction (rev 0.32): not every mutable resource carries it** — the actual field appears on exactly four DTOs (`PatchUserRequest`, `PutAvailabilityRequest`, `PutLLMPrefsRequest`, `ConfirmSignatureRequest`, per `docs/swagger/swagger.yaml`/`internal/adapter/inbound/http/dto.go`), not on `PutNotifPrefsRequest` (notification preferences have no optimistic-concurrency guard at all) or on the internal `PatchIdentityRequest` (which intentionally uses the separate `event_time`/`last_idp_sync_at` recency guard instead, §8.8.16, not `record_version`). **Correction (rev 0.31): there is no `If-Match` header path** — a repo-wide check for `If-Match` outside tests returns nothing; `expected_version` (`internal/adapter/inbound/http/dto.go`) is the only implemented mechanism, previously documented as one of two alternatives. The write executes `UPDATE ... SET ... WHERE id=$1 AND record_version=$2`; zero rows affected means a concurrent writer won, and the handler returns `409 version_conflict` (§17); the client re-reads (`GET`) to obtain the current `record_version` and retries. *(As-built the 409 body does **not** embed `current_version` — the extra re-read on the rare conflict path is an accepted trade-off, not scheduled for change.)* The token is **optional** for the client, but **the write is never unguarded (rev 0.59)**: `UserRepository.Update` writes every column from a snapshot the service read before its transaction, so when no `expected_version` is pinned it compare-and-swaps on the snapshot's own `record_version`. On that conflict the service re-reads and re-applies the change (`retryOnVersionConflict`, up to 3 attempts) — so omitting the token means "apply my fields to the latest row", never "overwrite whatever committed meanwhile" (previously a profile PATCH could revert a concurrent IdP disable or a signature-erasure request). A pinned `expected_version` is an If-Match: a mismatch is returned as `409 version_conflict` and never retried, and it fails even when the PATCH would change nothing. When the guarded UPDATE affects no row, the repository tells the cases apart in the same transaction: a live row whose version moved → `version_conflict` (409 / service retry); a missing or soft-deleted row → `user_not_found` (404) — so a user deleted mid-request is a 404, not a 409 the client would retry. The same retry covers `PatchIdentity` (where the re-read re-evaluates the §8.8.16 recency guard, so the older of two concurrent webhooks is skipped), signature confirm and signature delete. Availability writes from `ClearDelegatePointer` CAS the same way. Reads (`GET /users/:id`, batch, preferences) return the current `record_version` so clients can round-trip it.

### 9.1a Provisioning lag (read-before-create)

A user can hold a valid Keycloak JWT before the asynchronous provisioning call (§8.1/§8.2) has created their `users` row — so the first dashboard load's `GET /api/v1/users/:id` (self) could otherwise 404. The service closes this gap with **lazy self-provisioning**: when a caller requests *their own* id (`x-user-id == :id`), `EnsureSelfProvisioned` first re-reads (`FindByID`); if still absent it acquires a short **Valkey `SetNX` lock** (`provision:lock:{user_id}`, 30 s TTL) to serialise concurrent first-load attempts, then inside `RunInTx` creates a minimal row from the trusted identity headers (`id`, `tenant_id`) with **`provisional = true`** (a boolean column on `users`, default `false`) and a **sentinel email** `provisional+{user_id}@invalid` — no real address exists yet (the JWT carries only `id`/`tenant_id`), and the sentinel avoids a collision on the per-tenant unique-email index during the race window. It seeds default availability + LLM-preference rows, enqueues `UserProvisioned`, and returns the row. A concurrent **loser** (lock not acquired) skips the write and **re-reads** the row the winner is committing — up to 5 reads, 100 ms apart (at most 400 ms extra, rev 0.74, `awaitProvisionedUser`), stopping at the first hit, on any other error, or when the request is cancelled; if the row never appears it still returns `404` as before. A single immediate re-read raced the winner's commit and 404ed most concurrent first loads. If the cache is unavailable the lock step **fails open** (logs a warning, proceeds without the lock); `Insert`'s `DO NOTHING` still lets only one writer create the row and emit `UserProvisioned` (the code comment still describes a duplicate event as the worst case, which predates rev 0.66). **Correction (rev 0.66):** the stub is written with `UserRepository.Insert` (**`ON CONFLICT (id, tenant_id) DO NOTHING`**), not the shared `Upsert` — endpoint 15 does not take the Valkey lock, so on a first login the two race, and an upsert of the placeholder used to overwrite a real identity the Event Consumer had just provisioned, reset availability/preferences and emit a second `UserProvisioned`. Now the row that exists wins, and only the inserter seeds defaults and emits `UserProvisioned`.

The minimal row does **not** block the authoritative provisioning data: endpoint 15 enriches the lazily-created stub in place (§5.4 (15): `LockLive` + re-read, then `Upsert`'s `ON CONFLICT (id, tenant_id) DO UPDATE`) — filling `username`/`display_name`/`job_title` from the invitation or SAML payload, replacing the sentinel with the real primary `user_emails` row (mirrored to `users.email`), clearing `provisional` and emitting `UserUpdated`. If endpoint 15 runs first, the stub's `Insert` is a no-op and the lazy path re-reads the real row. Either order converges, never a duplicate `UserProvisioned` and never a data-loss no-op. A request for *someone else's* not-yet-provisioned id returns `404` (and `missing` in batch) as normal; lazy creation applies only to self.

**Stuck-stub monitoring (review J3).** A provisional stub is expected to be enriched by endpoint 15 within seconds. If the authoritative provisioning call never arrives, the stub would otherwise persist silently with a sentinel email; the `iam_user_profile_provisional_users_stale` gauge + warn alert (§11.2, rows older than 15 min) surfaces this as a broken-provisioning signal rather than an invisible degraded user.

*(Implementation note, rev 0.66: the mechanism is back to the original "`DO NOTHING` + re-read" shape — `Insert` for the stub, `SetNX` lock only to serialise concurrent first loads of the same user. The cache dependency is fail-open, so it never hard-blocks a valid user; without the lock, `Insert` still guarantees a single `UserProvisioned`.)*

### 9.2 Transaction discipline

All writes that emit an event use `pgcommon.RunInTx` so the business row and the outbox row commit atomically (HLD §9.2 — no dual-write risk). Write-contended paths (rare here) may use `pgcommon.RunInTxWithRetry` for `40001`/`40P01` retries (HLD §9.2). Duplicate-key handling on idempotent creates uses `pgcommon.IsUniqueViolation(err)` — never raw string matching (HLD §9.3).

### 9.3 Dependency failure matrix

| Dependency | Failure | Behaviour |
|---|---|---|
| Postgres | down | `503` on writes and cache-miss reads; `/readyz` fails → pod removed from rotation |
| Valkey | down | reads fall through to PG (degraded; a failed batch `MGET` reads every id from PG, rev 0.66); writes succeed (the post-commit tombstone write fails and is logged, §6.4); the presign rate limit falls back to a per-replica counter (§10.5); `/readyz` stays 200 with `cache: degraded` (rev 0.59) |
| S3 | down | signature read/write `503`; profile reads unaffected |
| SNS (publish) | down | outbox rows accumulate `unpublished`; runner retries; DLQ alert on exhaustion (HLD §9.2) — no data lost |
| Glue Schema Registry | down | Schema version IDs are resolved **once at startup** by definition (§7.3.1, lookup bounded to 20 s); a running pod never calls Glue again, so an outage is transparent to running pods. A pod **starting** during an outage (or with an unregistered schema) fails startup and CrashLoops until Glue answers — rolling deploys stall rather than publish unencoded events |
| Event Consumer (caller) | down | provisioning delayed; existing users unaffected; events replay on recovery |

---

## 10. Security

### 10.1 Tenant isolation (defense in depth, HLD §7.2)

The service relies on all three HLD isolation layers but is directly responsible for **Layer 2**:

- Every tenant-scoped table has an indexed, required `tenant_id` and an RLS policy keyed on the `app.tenant_id` GUC (§4.3). The `tenant_id` LLD additions to `user_llm_preferences` and `user_notification_preferences` exist specifically so no table escapes Layer 2.
- The GUC is injected transaction-locally by `platform-pgcommon` from the `gincommon.RequestContext` → `pgcommon.GUCSet` bridge (HLD §7.2, §15.3). The service's DB role lacks `BYPASSRLS`.
- The service **never** accepts `tenant_id` from a request body/path for scoping a query; it always derives it from the GUC. Body `tenant_id` on internal-provisioning calls is validated to equal the header tenant.

### 10.2 Trust boundary

The service trusts `x-*` headers because mTLS in the mesh guarantees they originate from Envoy after `jwt_authn` + `ext_authz` (HLD §4.3, §8.3). It performs no token validation.

**Accepted infrastructure dependency (rev 0.60).** Header integrity is a control of the **shared Envoy Gateway configuration**, not of this repository: the gateway removes any client-supplied `x-user-id`, `x-tenant-id` and `x-tenant-roles` headers and populates them from validated JWT claims before forwarding. Without it, a client could send arbitrary identity headers (including `x-tenant-roles: iam-system`). Defence in depth for internal routes, in this service: the chart's HTTPRoute matches `/api/v1/internal` with no backend (`ingress.blockedPathPrefixes`, rev 0.59), so internal routes are not reachable through the gateway, every internal route requires the `iam-system` role (`RequireSystemRole` on the group plus a per-handler check), and in-cluster direct callers are limited to the NetworkPolicy `networkPolicy.internalCallers` allow-list (rev 0.66; default `iam-event-consumer`, `iam-delegation`, `iam-org-membership` — it replaced `podSelector: {}`, under which any pod in the namespace could claim `iam-system` for any tenant). A deployment that bypasses the shared gateway must provide the same header control. `RequireAuth` (from `gincommon.ProtectedMiddlewares`) rejects requests with missing, empty, > 256-byte, or control-character-bearing identity headers with `401` (HLD §7.2 step 1). Internal routes are additionally restricted to the allow-listed in-mesh callers by Kubernetes NetworkPolicy (§13).

**Reserved principals (rev 0.77).** Besides `iam-system`, the bridge accepts two more non-UUID `x-user-id` values: `notification-system` (Notification, rev 0.77), mapped to `00000000-0000-0000-0000-0000000000e1` and held to `notificationSystemAllowedRoutes` (#20 only), and `llm-system` (llm-workers), mapped to `00000000-0000-0000-0000-0000000000d1`. Because any admitted pod could send it, it is held to an explicit per-route allow-list (`llmSystemAllowedRoutes` — #13 only) and refused everywhere else, and its network admission is a dedicated pod-label peer (`llmWorkersCaller`), never the whole `llm-workers` namespace.

### 10.3 Signature object security

Signature images live in a private S3 bucket, server-side encrypted (SSE-KMS), keyed by tenant **UUID** (held in the GUC, no slug lookup needed): `s3://iam-signatures/{tenant_id}/{user_id}/signature` (fixed suffix, no extension — content type is in object metadata; the key is opaque to consumers). The bucket has Public Access Block on and no public policy; all access is via short-lived presigned URLs (PUT for upload and GET for artifact rendering, both `S3_PRESIGN_EXPIRY_SECONDS` — default 300 s, bounded 30–900 s at startup, rev 0.66; the GET is pinned to `signature_version_id`). **Only raster types (`image/png`, `image/jpeg`) are accepted — `image/svg+xml` is rejected** because the signature is rendered into artifacts and the UI, and SVG can carry active content (stored-XSS / SSRF). The presigned **PUT** binds `Content-Type`, a `content-length-range` of 0–1 MB, and `x-amz-server-side-encryption: aws:kms`, so the content-type/size validation done when minting the URL is enforced by S3 at upload time rather than being advisory (§5.4). On confirm, the service accepts only the exact key presign issued for this user, `{tenant_id}/{user_id}/signature` (`domain.SignatureObjectKey`, rev 0.59 — a tenant-prefix check let one user bind another's object), closing cross-user and cross-tenant key injection. `signature_image_hash` (SHA-256, recomputed server-side from the stored object) lets the Tender Service prove the rendered artifact used the intended signature (HLD §8.8 tamper detection). Bucket and KMS key are region-pinned to the active region (`ap-south-1`, HLD §13.3).

### 10.4 PII handling

Display name, email, phone, job title, and the signature image are PII. They are scrubbed on GDPR delete (§8.7), excluded from logs (structured logging redacts these fields), and retained only as long as the user is active. Audit records about a user are not PII-deletable (security override, HLD §13.3).

**Intra-tenant read minimization (review L1).** RLS blocks cross-*tenant* reads, but within a tenant the read projection is minimized by caller relationship: **`phone`** (personal contact PII with no cross-user consumer) is returned **only** to the subject user themselves or a `tenant_admin`/`tenant_owner` — a same-tenant member reading another user gets the reduced projection (§5.2). This keeps personal contact data from being enumerable tenant-wide by any member while preserving the directory/display fields the documented surfaces need.

**Signature-image erasure is durable and version-complete (review K2).** The signature image is PII held in S3, not the DB, so its erasure is not covered by the DB scrub transaction alone. GDPR delete sets `users.signature_erasure_pending` and the `signature-erasure` reconciler (§13) deletes **all versions** of the object (not a bare `DeleteObject`, which versioning turns into a recoverable delete marker) in **both** the primary and the cross-region-replica bucket, clearing the marker only on confirmed full erasure. A stuck marker pages via `iam_user_profile_signature_erasure_pending` / `iam_user_profile_signature_erasure_failed_total` (§11.2), so an erasure request cannot silently complete at the DB layer while the image survives in S3. **Erasure SLA:** the reconciler runs every 5 min (`signatureErasure.schedule: "*/5 * * * *"`), listing pending rows in **random order** (rev 0.66 — a row that fails permanently no longer starves the rest), so a signature image is fully erased (both regions, all versions) within minutes of the GDPR delete — far inside the statutory window, and observably complete (the gauge returns to 0). Pending age is measured from `signature_erasure_requested_at` (stamped by trigger when the flag flips, §4.5), not `updated_at`, which any later profile write reset. **Correction (rev 0.68):** the user-initiated signature delete (§8.8.12) uses the same marker + reconciler path, not a separate best-effort delete; the noncurrent-version lifecycle rule (§13.1) is the backstop for both.

### 10.5 Rate limiting

Signature-presign endpoints are rate-limited (per-user) to prevent presigned-URL minting abuse: 10/min/user, `429` beyond. The limiter is a **Valkey-backed fixed-window counter** (`RateLimitIncr`: Lua `INCR` + expiry on the first hit) keyed `up:rl:sig:{tenant}:{user}` — shared, because with 3–10 replicas behind round-robin a per-pod counter would let a caller get `10 × replicas` mints. **Rev 0.66:** when Valkey errors, the limiter falls back to an in-process per-replica window instead of failing open, so an outage loosens the bound to `10 × replicas` rather than removing it. Read endpoints are otherwise governed by the tenant's plan API budget at the Envoy gateway (HLD §6.6, §10.6) — not re-implemented here. **Correction (rev 0.30) — one exception:** `POST /api/v1/users:batch` (a read despite the POST verb) carries its own **in-process** limiter (`internal/adapter/inbound/http/user_handler.go`, `batchRateLimit = 20` req/s per user per replica, burst 5; `iam-system` callers, whose user id is always the nil UUID, are keyed by client address instead — rev 0.66, they used to share one bucket and throttle each other), returning `429 rate_limited` with `X-RateLimit-Limit/Remaining/Reset` headers. Unlike the signature-presign limiter this one is per-pod, not Valkey-backed — a caller hitting all replicas round-robin gets up to `20 × replicas` req/s, a deliberate looser bound since `:batch` is far cheaper per call than presign minting.

---

## 11. Observability

### 11.1 SLOs (HLD §3.4, §14)

The HLD §3.4 SLO table gives explicit per-endpoint p99 targets only for the **Org & Membership** service (read 30 ms, write 100 ms); it has no dedicated User Profile row. Since User Profile is the closest peer (also Go · Gin · pgx/v5, same HPA profile, "Read-heavy" per §14), this LLD records the following **explicit User Profile SLOs** (confirmed, see §16 B6). The 99.9% monthly availability target is per-service and applies directly (HLD §3.4).

**By endpoint type (p99)**

| Endpoint | p99 Target | Notes |
|---|---|---|
| `POST /users:batch` (hot path) | 30 ms | Multi-key Valkey MGET + DB fill for misses; governs dashboard fan-out |
| `GET /users/:id` (single read) | 20 ms | Single Valkey lookup; DB fallback stays within target at expected miss rate |
| Write endpoints (`PATCH`/`PUT`) | 100 ms | RunInTx + outbox enqueue + cache tombstone |
| Availability | 99.9% monthly | HLD §3.4 (per-service) |
| Cache hit ratio (steady state) | ≥ 90% (target ~95%) | Derived; HLD §8.3 cites ~95% for the analogous AuthZ cache. **As built:** no cache hit/miss metric or alert exists yet (§11.2); this target is not machine-checked |

**By cache vs DB scenario**

| Scenario | Expected p99 |
|---|---|
| Cache hit (Valkey `GET`/`MGET`) | < 20 ms |
| Cache miss → DB fallback | < 50 ms |

The Valkey client timeout is set to 50 ms so a slow or unavailable cache never dominates the single-read SLO budget — a timeout is treated as a miss and falls through to Postgres. See §6.4 for cache failure-mode behaviour.

**As built:** these are targets only — there are no SLO recording rules or burn-rate alerts. Threshold alerts cover them (`IAMUserProfileHighLatency` p99 > 2 s, `IAMUserProfileHighErrorRate` > 5 %, §11.2), and the 15-minute GDPR signature-erasure SLA is enforced by `IAMUserProfileSignatureErasurePending{,Stale}` (`docs/observability/README.md#slos`).

### 11.2 Metrics (Prometheus via `platform-gincommon` + `pgmetrics`)

All business metrics carry the `{domain, service, environment}` const labels (`domain="iam"`, `service="iam-user-profile"` — the same in `cmd/reconciler`), injected by platform-gincommon's constructors from `gincommon.MetricsConstLabels()`; the build version is only on `platform_build_info{version}`. Instrumentation code cannot omit or misspell those labels. The `/metrics` endpoint is served by `gincommon.MetricsHandler()` (rev 0.55; was `promhttp.HandlerFor`) so all collectors land in — and are served from — the same Prometheus registry. Tier 1/2 collectors are built from the Platform Observability Registry (`gincommon.NewSharedCounterVec`), Tier 3 through `gincommon.NewCounterVec`/`NewGauge`; registration order is `ObservabilityMiddlewares` → `metrics.Register` → `events.InitMetrics` → `pgmetrics.InitWithIdentity`, and the libraries must report zero `RegistrationWarning`s (unit-tested, together with `obsregistry.Validate` on the full scrape).

- RED metrics per route (rate, errors, duration) from `gincommon` middleware.
- `platform_http_request_timeouts_total{method, route}` counter from `gincommon` v1.2.0 `TimeoutMiddleware` — distinguishes timeout-induced `503`s from other 5xx responses in the RED dashboard.
- `pgmetrics` query histograms; slow-query log at `SlowQueryThreshold` 200 ms (HLD §7.1).
- `platform_outbox_leased_events` gauge and `platform_dlq_messages_total{operation="outbox_publish", reason="max_attempts"}` counter from `platform-events` (both carry `{domain, service, environment}`) — alert on dead-letter `increase() > 0`.
- `platform_telemetry_label_overflow_total{label="event_type"}` counter from `platform-events` — incremented whenever an `event_type` value exceeds 128 bytes and is replaced with the sentinel `"__oversized__"`, or a new distinct value beyond the per-process limit is recorded as `"__other__"`. A non-zero rate means a malformed event type string; no alert is defined on it in this repo (platform-events ships its own reference rule).
- `platform_dlq_messages_total{operation="consume"}` (inbound messages forwarded to a DLQ, §7.1), `platform_queue_depth` / `platform_dlq_depth` (sampled every `SQS_QUEUE_DEPTH_INTERVAL`, Proposed) and `platform_db_*` for both pools (`pool="default"`, `pool="system"`).
- The complete, generated inventory — every metric by tier with its registry status — is `docs/observability/metric-registry.md` (`make metrics-inventory`; CI fails when stale).

**Tier 1 — platform_\* (cross-domain, labels: `{domain="iam", service, environment}`).**
*Rev 0.55:* recorded by **platform-events** itself, not by this service — its SQS consumer records the consumer-lifecycle counters per message and its inbox records duplicates. (Rev 0.53's `handleWithMetrics`/`consumerRegistry` registered these names first, which disabled platform-events' copies; removed.) This service only holds the registry-shared `platform_duplicate_messages_total` collector.

| Metric | Labels | Description |
|---|---|---|
| `platform_messages_received_total` | `queue` | Inbound SQS messages received |
| `platform_messages_processed_total` | `queue`, `event_type` | Messages whose handler returned nil (incl. forward-compat acks and dedup skips) |
| `platform_messages_failed_total` | `queue`, `event_type`, `reason` | `reason` ∈ `handler_error`, `handler_panic`, `malformed`, `decode_error`, `dead_letter_error` |
| `platform_duplicate_messages_total` | `queue`, `event_type` | Redeliveries skipped by the inbox ledger (Proposed) |

Queue label values are the SQS queue names: `tenant-lifecycle-user-profile-q` (TenantOffboarded consumer), `delegation-ended-user-profile-q` (DelegationEnded consumer).

**Tier 2 — iam_\* (domain-shared, labels: `{domain, service, environment}`).**

| Metric | Description |
|---|---|
| `iam_rls_violations_total{violation_type}` | RLS violations from `rls_violation_log`; registry-shared (`gincommon.NewSharedCounterVec`). `violation_type` ∈ `cross_tenant_access`, `missing_or_invalid_guc`, `missing_primary_email`, `other` — recorded via `metrics.AddRLSViolations`, which maps anything else to `other`; all four pre-warmed (rev 0.55) |

**Tier 3 — iam_user_profile_\* (service-specific).**

- **As built (built with `gincommon.NewCounterVec`/`NewGauge`, `registerServiceMetrics` in `internal/adapter/outbound/metrics/business.go`):** counters `iam_user_profile_users_provisioned_total`, `iam_user_profile_users_deleted_total`, `iam_user_profile_availability_changes_total{status}`, `iam_user_profile_signatures_uploaded_total`, `iam_user_profile_signatures_deleted_total`, `iam_user_profile_stale_idp_sync_skipped_total` (review L2 — endpoint-16 attribute syncs skipped by the `event_time <= last_idp_sync_at` recency guard, §8.8.16; a sustained rate warns of mis-ordering or clock skew at the Event Consumer), `iam_user_profile_signature_erasure_failed_total{error_reason}`, `iam_user_profile_processed_events_duplicates_total{consumer}` (authoritative duplicate signal until the Proposed `platform_duplicate_messages_total` is ratified), `iam_user_profile_unknown_event_acknowledged_total{consumer,event_type}` (`event_type` capped: the first 20 distinct unknown types per process keep their name, the rest are `other` — rev 0.66); gauges `iam_user_profile_provisional_users_stale`, `iam_user_profile_signature_erasure_pending`, `iam_user_profile_signature_erasure_pending_stale`. gincommon rejects at startup any Tier 3 name outside the `iam_user_profile_` prefix, a wrong suffix, or a prohibited label; `check-metric-naming.sh` (CI) rejects any `prometheus.New*` in the package.
- **Prefix decision (review J4) — superseded (rev 0.53/0.55).** The earlier resolution kept a flat `iam_*` namespace disambiguated by the `job` label and rejected `iam_user_profile_*`. The Enterprise Platform Observability Standard reversed that: concepts unique to this service are Tier 3 `iam_user_profile_*` (renamed 2026-09-12, `docs/observability/migration.md`), IAM-wide concepts are Tier 2 `iam_*` from the shared registry, and the emitting service is the mandatory `service` const label, not `job`. **Not implemented as custom metrics** (and not currently required): cache hit/miss ratio, batch-size histogram, and a presign counter — cache behaviour is observable via the RED/latency metrics and the §6.4 fail-open path, and outbox depth via `platform_outbox_pending_events` / `platform_outbox_leased_events` / `platform_dlq_messages_total{operation="outbox_publish"}`.
- ServiceMonitor scrapes `/metrics` on the dedicated metrics port (9090) with **`honorLabels: true`** — prometheus-operator's `service` target label (the Kubernetes Service name) would otherwise overwrite the app's `service` identity label, renaming it `exported_service`. Paging via Grafana OnCall (HLD §12).
- **Alert rules (as built, rev 0.56):** the same 18 rules in `deploy/monitoring/app-alerts.yml` (flat copy) and the Helm `PrometheusRule` (`deploy/helm/templates/prometheusrule.yaml`; `promtool check rules` passes both) — availability (`IAMUserProfileDown`, `…ReplicasMissing`), HTTP errors and latency (`…HighErrorRate`, `…CriticalErrorRate`, `…HighLatency`, `…CriticalLatency`, `metric_status: proposed`), outbox (`…OutboxStuck`), `…ProvisioningSpike` (summed across pods, rev 0.66), compliance (`…SignatureErasurePending`, `…SignatureErasurePendingStale`, `…SignatureErasureFailing` — `max_over_time(…failed_total[15m]) > 0`, rev 0.66, since each Pushgateway PUT replaces the per-run count and `increase()` resolved while the same user kept failing — `…StaleIdpSyncSpike`, `…ProvisionalUsersStale`, `…RLSCrossTenantAccess`, `…RLSMissingGUC`, `metric_status: proposed` on the RLS pair) and the inbound consumers (`…ConsumerHandlerFailing`, `…InboundDeadLettered`, `…ConsumerNotProcessing`). Every rule carries a `runbook: iam-user-profile/<slug>` annotation pointing to its entry in `docs/observability/runbooks.md`. Helm `service=` selectors use the `iam-user-profile.metricsService` helper (= `APP_NAME`), never the release fullname, so `nameOverride`/`fullnameOverride` cannot silence them; `job=` (the Service name) is used only by the `up`-based and HTTP alerts.
- **Governance and CI** (`make metrics-lint`, in `make ci` and `Validate / Quality`): `check-metric-naming.sh`, `metrics-registry-lint.sh` (no Proposed Tier 1 candidate queried by a live alert while its Tier 3 predecessor exists) and platform-gincommon's `metricslint` over a real scrape plus inventory drift. The full reference — libraries, identity, tiers, who counts what, adding a metric — is `docs/observability/README.md`.
- **RLS violation alerts** — the in-process `runRLSViolationExporter` goroutine (`cmd/server/main.go`) claims new `rls_violation_log` rows every minute (`MaintenanceSweeper.ClaimRLSViolations`) and adds the claimed counts to `iam_rls_violations_total` (`metrics.AddRLSViolations`), consumed by two alert rules. **Correction (rev 0.64):** it used to count every row whose `occurred_at` fell in the last 5 minutes, so each replica re-reported the same rows and `sum()` over pods was multiplied by the replica count. Each row is now stamped `exported_at` by exactly one replica (`FOR UPDATE SKIP LOCKED`), so the per-pod counters add up to the true count. *(The `log_rls_violation()` writer + `rls_check_tenant()` policy wrapper live in the consolidated base migration `000001_schema` — VOLATILE SECURITY DEFINER, 1% sampled INSERT on the GUC-absent fail-closed path — so these counters reflect real data.)*

| Metric | Query | Severity | Meaning |
|---|---|---|---|
| `iam_rls_violations_total{violation_type="missing_or_invalid_guc"}` | rows claimed by the exporter (`exported_at` stamped, once per row across replicas) with `violation_type='missing_or_invalid_guc'`; alert on `increase(...[5m])` | **Warning** | GUC not set or malformed — infrastructure/pool misconfiguration |
| `iam_rls_violations_total{violation_type="cross_tenant_access"}` | rows claimed by the exporter with `violation_type='cross_tenant_access'`; alert on `increase(...[5m])` | **Critical** | Row blocked for wrong tenant — possible attack or service bug |

`missing_or_invalid_guc` at rate > 0 pages on-call as a warning (likely a misconfigured connection pool or a raw admin session without the GUC set). `cross_tenant_access` at any non-zero count pages immediately as critical — it means a correctly-authenticated session attempted to access another tenant's data, which is either a service-layer bug or an active attack. Remember that `rls_violation_log` captures a 1% sample (§4.3), so a single alert event represents ~100 actual violation attempts.

**Stale-provisional alert (review J3).** The lazy self-provisioning path (§9.1a) creates a `provisional=true` stub with a sentinel email (`provisional+{id}@invalid`) when a valid JWT holder loads before the authoritative provisioning call (endpoint 15) arrives; endpoint 15 then enriches it in place and clears `provisional`. If that authoritative call **never** arrives — the Event Consumer permanently dropped it, the Keycloak webhook was lost, or the invite/JIT path broke — the stub persists indefinitely with **no real primary email** (so notifications and any primary-email-dependent feature degrade silently) and is otherwise invisible. The in-process `runProvisionalStaleExporter` goroutine (5-minute tick, on the BYPASSRLS sysPool) sets the gauge `iam_user_profile_provisional_users_stale` = count of `provisional = true` rows older than 15 minutes (far beyond the seconds-scale normal enrich latency). **Alert: `IAMUserProfileProvisionalUsersStale` — `max(iam_user_profile_provisional_users_stale) > 0` for 15 m → warn** — a nonzero value means the provisioning path is broken for at least one user, not a transient race. This turns an otherwise-silent "user stuck on a sentinel email" failure into a paged signal that points at a broken Event-Consumer/webhook path. (A short-lived nonzero value during a genuine provisioning lag self-clears once endpoint 15 enriches the stub; the 15-minute floor keeps normal operation quiet.)

**Signature-erasure convergence (review K2).** The server pods' `runSignatureErasurePendingExporter` goroutine (5-minute tick) sets `iam_user_profile_signature_erasure_pending` (rows with `signature_erasure_pending`) and `iam_user_profile_signature_erasure_pending_stale` (rows whose `signature_erasure_requested_at` is older than the 15-minute SLA — a marker stuck specifically, distinct from the raw count, which is transiently nonzero between reconciler runs). The `signature-erasure` reconciler CronJob (§13) increments `iam_user_profile_signature_erasure_failed_total{error_reason}` (`list_error`, `delete_primary`, `delete_replica`, `clear_flag`) and also sets the pending gauge; a CronJob pod is never scraped, so **its metrics reach Prometheus only through the Pushgateway** — `cmd/reconciler`'s `pushMetrics` pushes `gincommon.MetricsGatherer()` to `PROMETHEUS_PUSHGATEWAY_URL` at the end of each run (job `iam-user-profile-reconciler`, grouping `cronjob="signature-erasure"`, replacing the previous run's group; rev 0.56). `PROMETHEUS_PUSHGATEWAY_URL` is **required outside dev** (rev 0.66 — the reconciler exits without it, and the prod Helm render guard refuses to render without it); in dev with the URL unset the failure counter never reaches Prometheus and only the two gauge alerts can fire. **Alerts: `IAMUserProfileSignatureErasurePending` (`> 0` for 15 m), `…PendingStale` (`> 0` for 10 m), `…Failing` (`max_over_time(…failed_total[15m]) > 0` for 5 m) → page (critical, `compliance: gdpr`)** — a GDPR-scrubbed user's signature image (PII) is not yet confirmed erased from S3 (current/noncurrent versions, primary or replica). This is a **compliance** signal, not just an ops one: a stuck pending marker means an erasure request is not fully satisfied, so it pages rather than warns. The gauge returning to 0 is the machine-checkable proof that every requested signature erasure has actually removed the bytes in both regions.

### 11.3 Tracing & logging

OTel tracing is initialised by `gincommon.InitTracingWithConfig` in both binaries with the metrics identity (`service.name = APP_NAME`; there is no `OTEL_SERVICE_NAME`). Env (platform-gincommon): `OTEL_EXPORTER_OTLP_ENDPOINT` (`none` disables export but keeps trace/request IDs — the local default in `.env-example` and docker-compose, which run no collector; Helm sets your collector), `OTEL_EXPORTER_OTLP_INSECURE`, `OTEL_TRACES_SAMPLER_RATIO` (`1.0` locally, `0.1` in Helm), `OTEL_PROPAGATOR_BAGGAGE`, `OTEL_TRACES_IGNORE_REMOTE_PARENT_SAMPLED`. `db.query` spans come from `gincommon.NewSpanTracer` on both pools; each CronJob run is one `reconciler.signature-erasure` span (`gincommon.NewTracer`). The service makes **one** outbound HTTP call: `GET {RAG_SERVICE_URL}/api/internal/models` *(rev 0.31: corrected path — no `/v1` segment; an outbound call, not a route it serves)* to the RAG & Generation Service at startup and on every `RAG_MODELS_CACHE_TTL` refresh (§4.2, §16 B3). It is a background call with no inbound request, so there are no identity headers to forward (`gincommon.PropagateHeaders` is not used). Logs are Zap-structured (`logger.NewLogger(env)`; `LOG_LEVEL` — `debug` locally, `info` in Helm — and `LOG_SAMPLING`), carry `trace_id`, `tenant_id`, `user_id`, and never log PII values or signature object keys/URLs.

### 11.4 Health

`/healthz` (liveness, always 200 if process up) and `/readyz`, which returns 503 with a per-dependency breakdown unless all are ready: the app pool (`pool.Health`, HLD §15.3), and the outbox runner's first successful poll (`outbox`). **Rev 0.59:** the BYPASSRLS sysPool (`sys_database`) and Valkey (`cache`) are reported (`ok`/`degraded`) but **do not gate readiness** — the system pool serves only background work and the cache falls back to Postgres, and failing readiness on them took every replica out of rotation at once (a Valkey failover or a system-role credential rotation became a full outage). `terminationGracePeriodSeconds: 85` budgets the shutdown (§13): 5 s preStop sleep + 30 s HTTP drain + 30 s outbox `OUTBOX_DRAIN_TIMEOUT` + 10 s SQS drain (`SQS_DRAIN_TIMEOUT`, both consumers in parallel) + 5 s pool drain (`poolDrainCtx`) + 5 s buffer, so the HTTP server, the outbox runner, in-flight SQS handlers and pool callbacks drain before the SIGTERM force-kill — a shorter grace would risk Kubernetes killing the pod mid-publish, causing duplicate or lost events (HLD §9.2). An interrupted SQS handler is simply redelivered.

---

## 12. Configuration

**As built (rev 0.58).** There is no `config.Load()`: each consumer of an env var reads it directly — `cmd/server`/`cmd/reconciler` (`envOr`/`os.Getenv`), `pgcommon.ConfigFromEnv()` (`DATABASE_URL`/`PG_*`), platform-events' `config.LoadOutbox()`/`LoadSQS()` (`OUTBOX_*`/`SQS_*`), and platform-gincommon (`APP_*`, `OBSERVABILITY_DOMAIN`, `OTEL_*`, `LOG_*`). `validateRequiredEnv` fails startup fast on missing required values — `VALKEY_URL`, `S3_BUCKET` and a DB DSN always; outside dev also `SNS_TOPIC_ARN`, `GLUE_REGISTRY_NAME`, `SYSTEM_DATABASE_URL`, `RAG_SERVICE_URL`, `SQS_QUEUE_URL` and `DELEGATION_EVENTS_QUEUE_URL` (rev 0.66); `MIGRATION_DATABASE_URL` whenever `PG_BOUNCER_MODE=true`; and in `prod`/`staging` a `rediss://` `VALKEY_URL` plus `sslmode=require|verify-ca|verify-full` on every set Postgres DSN (`DATABASE_URL`, `MIGRATION_DATABASE_URL`, `SYSTEM_DATABASE_URL`) and on `PG_SSLMODE` (rev 0.66 — a DSN without `sslmode` lets pgx fall back to plaintext under `prefer`). `checkPoolRoles` then verifies the pools' role posture (§4.4). Helm sets non-secret values from `values.yaml`'s `env:` block and secrets from `envFromSecret:` (`existingSecret` in production, or `secretValues` for dev/CI); both the Deployment and the signature-erasure CronJob get the same `env`/`envFromSecret`. AWS credentials come from IRSA — the chart passes no static AWS keys. Local values are in `.env-example` and docker-compose. "Local" below is `.env-example`.

**Identity, process, docs**

| Var | Helm | Local | Read by / notes |
|---|---|---|---|
| `APP_ENV` | `prod` | `dev` | gincommon identity `environment` (`local`/`dev`/`test`/`staging`/`prod`; anything else panics) and this service's dev checks; code default `dev`. The AsyncAPI page label reads it too (rev 0.57; was a non-standard `ENV`) |
| `APP_NAME` | `iam-user-profile` | same | gincommon `Config.ServiceName` / `TracingConfig.ServiceName` → the `service` label and OTel `service.name` in **both** binaries (the reconciler shares it, rev 0.55). No `OTEL_SERVICE_NAME` (removed, rev 0.57 — unread since `InitTracingWithConfig`) |
| `OBSERVABILITY_DOMAIN` | `iam` | `iam` | gincommon; the code also sets `Config.Domain = "iam"` explicitly |
| `BUILD_VERSION` | image tag (template) | — | `platform_build_info{version}` only; code default `dev` |
| `APP_PORT` / `METRICS_PORT` | `8080` / `9090` | same | API and `/metrics` listeners (separate ports) |
| `DOCS_ENABLED` / `DOCS_AUTH_TOKEN` | `false` / — | — | Swagger/AsyncAPI UI in `prod`; the token is not in `envFromSecret` by default — add it there when enabling docs |

**Database (platform-pgcommon + this service)**

| Var | Helm | Local | Read by / notes |
|---|---|---|---|
| `DATABASE_URL` | Secret | — (PG_* used) | App pool DSN (RLS-scoped `user_profile_app`, `NOSUPERUSER NOBYPASSRLS` — startup refuses a role that bypasses RLS); `ConfigFromEnv`. Or `PG_HOST`/`PG_PORT`/`PG_USER`/`PG_PASSWORD`/`PG_DBNAME`/`PG_SSLMODE` (`require` in Helm). In `prod`/`staging` the DSN and `PG_SSLMODE` must be `require`/`verify-ca`/`verify-full` (rev 0.66) |
| `MIGRATION_DATABASE_URL` | Secret | direct Postgres | Migrations (`pgcommon.MigrationDSNFromEnv`, else the app DSN); **required whenever `PG_BOUNCER_MODE=true`**, even with `DATABASE_URL` set (§4.4) |
| `SYSTEM_DATABASE_URL` | Secret | `user_profile_migrator` | BYPASSRLS sysPool (§4.4). **Required outside dev** (rev 0.57): `validateRequiredEnv` and `cmd/reconciler` refuse to start without it, since the dev fallback (the RLS-scoped app DSN) silently filters every cross-tenant query to zero rows. The role must bypass RLS **and** hold `UPDATE` (rev 0.66 — `admin_readonly` is not valid) |
| `PG_BOUNCER_MODE` | `true` | `true` | Exact `"true"`; simple protocol + `SET LOCAL` GUCs (§3.3.2) |
| `PG_MAX_CONNS` / `PG_MIN_CONNS` | `15` / `0` | `10` / `0` | Per pod (§16 B7); sysPool inherits them, `MinConns` 0 unless set |
| `PG_STATEMENT_TIMEOUT` / `PG_LOCK_TIMEOUT` | `5s` / `2s` | same | `Config.StatementTimeout`/`LockTimeout`, applied per transaction with `SET LOCAL` (holds behind PgBouncer); not applied to migrations. 55P03 → 503 `dependency_unavailable` (rev 0.57; replaces the DSN-option `ApplyStatementTimeout`) |
| `PG_SLOW_QUERY_THRESHOLD` | `200ms` | same | Slow-query WARN log |

**Cache, storage, AWS**

| Var | Helm | Local | Read by / notes |
|---|---|---|---|
| `VALKEY_URL` | Secret | `localhost:6379` | Required; must be `rediss://` in `prod`/`staging` |
| `CACHE_TTL_SECONDS` | — (code 300) | `300` | profile/llm/notif keys; valid range **60–3600**; out-of-range or non-integer logs `Warn` and falls back to 300 s (rev 0.73 — changed from panic to warn to avoid blocking pod startup on a non-critical misconfiguration) |
| `S3_BUCKET` | Secret | `user-profile-signatures` | Required; private, SSE-KMS |
| `S3_PRESIGN_EXPIRY_SECONDS` | `300` | `300` | PUT and GET presign lifetime, reported as `expires_in`; startup panics outside **30–900** (rev 0.66) |
| `S3_REPLICA_BUCKET` / `S3_REPLICA_REGION` | `signatureErasure.replicaBucket/Region` (CronJob only) | commented | CRR replica purge for GDPR erasure (K2) — read by `cmd/reconciler` only; the Deployment no longer receives them (rev 0.62) |
| `AWS_REGION` | `ap-south-1` | same | Mumbai (HLD §13.3); also SQS/SNS/Glue region. Code default `ap-south-1`. **Validated at startup** (rev 0.73): value must start with a known geo prefix (`us-`, `eu-`, `ap-`, `ca-`, `sa-`, `af-`, `me-`, `il-`, `mx-`); invalid values panic |
| `AWS_ENDPOINT_URL` / `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY` | — | floci | Local emulator only; deployed pods use IRSA |

**Events (platform-events + this service)**

| Var | Helm | Local | Read by / notes |
|---|---|---|---|
| `SNS_TOPIC_ARN` | Secret | floci ARN | `iam.user.events`; empty → no-op publisher (dev) |
| `GLUE_REGISTRY_NAME` | `` (empty) | `iam-events` | SNS-publish-time `GlueCodec` (§7.3.1); empty → `NoopCodec`. Safe with `PG_BOUNCER_MODE=true` (rev 0.27). `GLUE_REGISTRY_ARN` was removed (rev 0.57) — it is only the IAM policy's `glue_registry_arn` input, never read by the pod |
| `OUTBOX_POLL_INTERVAL` / `OUTBOX_BATCH_SIZE` / `OUTBOX_MAX_ATTEMPTS` | `500ms` / `50` / `5` | same | `config.LoadOutbox()` |
| `OUTBOX_PUBLISH_CONCURRENCY` / `OUTBOX_PUBLISH_TIMEOUT` | `4` / `10s` | same | Library zero-value fallback for concurrency is `1` |
| `OUTBOX_CLAIM_LEASE_DURATION` | `10m` | same | Must exceed `BatchSize × PublishTimeout + 1m` |
| `OUTBOX_STARTUP_JITTER` | `2s` | same | Desynchronises replicas; consider 5–10 s at higher replica counts |
| `OUTBOX_DRAIN_TIMEOUT` | `30s` | same | `runner.Stop()` drain; part of the 85 s shutdown budget (§13) |
| `OUTBOX_RETENTION_DAYS` | `8` | same | `PrunePublished` retention (rev 0.51 — independent of `PROCESSED_EVENTS_TTL_DAYS`) |
| `PROCESSED_EVENTS_TTL_DAYS` | `8` | same | `inbox.Store.Prune` retention; strictly > the 7-day SQS retention (PE-1) |
| `SQS_QUEUE_URL` | `` (render guard in prod/staging) | floci | TenantOffboarded queue (`tenant-lifecycle-user-profile-q`); empty → consumer not started (nothing consumed), so **required outside dev** (rev 0.66) |
| `DELEGATION_EVENTS_QUEUE_URL` | `` (render guard in prod/staging) | floci | DelegationEnded queue (`delegation-ended-user-profile-q`); empty → consumer not started (nothing consumed), **required outside dev** (rev 0.66). Inherits every other `SQS_*` value |
| `SQS_CONCURRENCY` / `SQS_MAX_MESSAGES` / `SQS_WAIT_SECONDS` / `SQS_VISIBILITY_TIMEOUT` | `2` / `10` / `20` / `30s` | same | `config.LoadSQS()` |
| `SQS_MAX_RECEIVE_COUNT` | `4` | `4` | `WithDLQForwarding` threshold; strictly below the queues' RedrivePolicy `maxReceiveCount` (5) |
| `SQS_QUEUE_DEPTH_INTERVAL` | `60s` | — | `platform_queue_depth`/`platform_dlq_depth` sampling (Proposed) |
| `SQS_DRAIN_TIMEOUT` | `10s` | `10s` | Consumer `Stop()` drain — both consumers in parallel (library default 30 s would overrun the 85 s grace, §13). `SQS_HANDLER_TIMEOUT` deliberately unset — a large tenant scrub must not be cut off |

**Observability (platform-gincommon) and the reconciler**

| Var | Helm | Local | Read by / notes |
|---|---|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `` → `localhost:4317` (set your collector) | `none` | `none` disables export but keeps trace/request IDs (gincommon v2.0.0); local default because no collector runs |
| `OTEL_EXPORTER_OTLP_INSECURE` | `false` | `true` | |
| `OTEL_TRACES_SAMPLER_RATIO` | `0.1` | `1.0` | Root-span head sampling |
| `OTEL_PROPAGATOR_BAGGAGE` / `OTEL_TRACES_IGNORE_REMOTE_PARENT_SAMPLED` | `false` / `false` | same | |
| `LOG_LEVEL` / `LOG_SAMPLING` | `info` / `false` | `debug` / `false` | gincommon Zap logger |
| `PROMETHEUS_PUSHGATEWAY_URL` | `` (render guard in prod/staging when `signatureErasure.enabled`) | `` | Reconciler only: Pushgateway its metrics are pushed to (§11.2). **Required outside dev** (rev 0.66 — the reconciler exits without it); empty in dev → no push |
| `SIGNATURE_ERASURE_RECONCILE_BATCH` | `signatureErasure.batchSize` (100) | `100` | Reconciler rows per run |

**Application tuning**

| Var | Default | Notes |
|---|---|---|
| `RAG_SERVICE_URL` | Helm `` (required outside dev), local `http://localhost:8081` | LLM model allow-list source (§16 B3) |
| `RAG_MODELS_CACHE_TTL` | `5m` | Allow-list refresh interval |
| `FALLBACK_LLM_MODELS` | — | Comma-separated override of the compiled-in fallback allow-list |
| `OOO_SWEEP_INTERVAL_SECONDS` | `60` | In-process OOO expiry/activation sweep cadence (§8.9 — not a CronJob) |
| `MAX_BATCH_IDS` *(fixed)* | 200 | `POST /users:batch` `ids[]` cap — a **compile-time constant, intentionally NOT env-configurable** (published API contract) |

**Helm values that are not env vars (rev 0.59)**

| Value | Default | Notes |
|---|---|---|
| `preStopSleepSeconds` | `5` | `lifecycle.preStop.sleep` before SIGTERM (Kubernetes ≥ 1.30; `0` disables) |
| `terminationGracePeriodSeconds` | `85` | 5 preStop + 30 HTTP + 30 outbox + 10 SQS (consumers in parallel) + 5 pool drain + 5 buffer |
| `ingress.blockedPathPrefixes` | `[/api/v1/internal]` | HTTPRoute rules with no backend — not routed through the public gateway |
| `ingress.securityPolicy.cors.allowHeaders` | `Authorization`, `Content-Type`, `X-Idempotency-Key` | identity headers are set by the gateway, never accepted from browsers |
| `ingress.securityPolicy.rateLimit` | disabled | rendered as a `BackendTrafficPolicy` |
| `networkPolicy.httpEgressPorts` | `[80, 8080, 9091]` | plain-HTTP in-cluster egress (RAG service, Pushgateway); OTLP 4317 + 4318 always allowed |
| `networkPolicy.internalCallers` | `iam-event-consumer`, `iam-delegation`, `iam-org-membership` (`app.kubernetes.io/name` pod selectors), plus `llm-retrieval-generation`/`tender-app` (corrected rev 0.77, IAM-1 2026-12-01; was placeholder `rag-generation`/`ai`) and `tender-service`/`tender-app` entries to verify per environment | in-cluster pods admitted to the API port directly (rev 0.66); `[]` admits none; never `podSelector: {}` |
| `llmWorkersCaller` | `enabled: false` in the base, `true` in `values-{dev,staging,prod}.yaml`; `namespaceSelector` `kubernetes.io/metadata.name: llm-workers`; `podSelector` `app.kubernetes.io/name: llm-workers`; `serviceAccountName` `llm-workers` (documentation) | rev 0.76 — NetworkPolicy peer for the llm-workers on the API port (namespace AND pod label); render fails on an empty selector; the app layer limits them to #13 |
| `autoscaling.targetRPSPerReplica` | `0` (disabled) | opt-in `Pods` RPS metric for the HPA — enable only once prometheus-adapter serves it (§13) |
| `existingSecret` | `""` | Secret with the `envFromSecret` keys; the release workflow passes `HELM_EXISTING_SECRET` |

In `prod`/`staging` the chart **fails to render** (`iam-user-profile.validateProdValues`) when `env.GLUE_REGISTRY_NAME` or `env.RAG_SERVICE_URL` is empty (`validateRequiredEnv` would panic the pod), and — rev 0.66 — when `env.SQS_QUEUE_URL`, `env.DELEGATION_EVENTS_QUEUE_URL` or (with `signatureErasure.enabled`) `env.PROMETHEUS_PUSHGATEWAY_URL` is empty, since those would otherwise start but silently skip their work. Set them in the environment's values file (`HELM_VALUES_FILE` in `release.yml`).

---

## 13. Deployment and Scaling

- **Runtime**: distroless multi-stage Docker image; AWS EKS, namespace `iam`, multi-AZ Mumbai (HLD §13, §14).
- **Sizing**: `t3.medium`, 3–10 replicas via HPA (HLD §5.5, §14: "Read-heavy"). **Correction (rev 0.31):** the primary HPA metrics are `Resource`-type **CPU (70%) and memory (75%) utilization** (`deploy/helm/values.yaml:28-31`, `templates/hpa.yaml`), not RPS. An optional third `Pods`-type metric (`platform_http_requests_per_second`, from `platform_http_requests_total`) is **opt-in (rev 0.66)**: `autoscaling.targetRPSPerReplica` defaults to `0`, which omits it; set it (e.g. `500`) only once `prometheus-adapter` serves the metric (`deploy/monitoring/prometheus-adapter-rule.yaml`, setup in `deploy/monitoring/README.md`) — an HPA with an unavailable metric never scales down.
- **Helm** chart in `deploy/helm/`. **Correction (rev 0.42):** a single `values.yaml` (`deploy/helm/Chart.yaml`, `values.yaml`) — no per-environment `values-{dev,staging,prod}.yaml` files, the same "documented layout ≠ real tree" bug rev 0.37 already corrected for §3's package tree but which survived here. Templates: `deployment`, `service`, `hpa`, `pdb`, `serviceaccount`, `servicemonitor`, `secret`, `networkpolicy`, `httproute`, `ingress`, `securitypolicy`, `prometheusrule`, `backendtrafficpolicy`, and the `signature-erasure-cronjob` — no `configmap.yaml` (env vars are set directly on the `Deployment`'s `env`/`envFrom` from `values.yaml`'s `env:`/`envFromSecret:` blocks, not templated through a ConfigMap). PDB (`minAvailable: 2`) keeps ≥ 2 replicas available during disruptions. **Rev 0.66:** the reconciler's pods use `iam-user-profile.reconcilerSelectorLabels` (component `signature-erasure-reconciler`), not the Deployment's selector labels, so they stay out of its Service, PDB, HPA and topology spread.
- **CI/CD** (HLD §15). **Correction (rev 0.42):** the as-built pipeline is two workflows, not the three-environment `cd-dev`/`cd-staging`/`cd-prod` split this section previously described (no such workflow files exist, and there is no `rc-*` staging-branch trigger anywhere in `.github/workflows/`). `ci.yml` runs on every PR and on push to `main`/`master`: `validate-test` (race-detector `test-ci` run — unit, postgres, integration **and the white-box tests under `TEST_INTERNAL_PKGS = ./internal/... ./cmd/...`** (rev 0.66; the consumer, metrics and cmd tests had never run) — ≥95% coverage gate, `go-arch-lint` Clean Architecture check, Swagger-staleness check, AsyncAPI/schema validation) and `validate-quality` (`go vet`, lint, `govulncheck`) run in parallel with `build-image`; `trivy` (CVE scan) and `smoke` gate on those two; a `push` job publishes the branch/`sha-`-tagged image to GHCR (Cosign-signed) only on an actual push to `main`. `validate-quality` also checks that every Dockerfile `FROM` is digest-pinned **and** that `.docker-digests` records exactly the digests the Dockerfile uses (rev 0.66; `make pin-base-images` now rewrites the Dockerfile's digests and `.docker-digests` together), and runs the observability-standard checks (`check-metric-naming.sh`, `metrics-registry-lint.sh`, platform-gincommon `metricslint` + metric-inventory drift — `make metrics-lint`, §11.2). `release.yml` triggers on `v*` tags: `validate-test`/`validate-quality` (re-run at the tagged commit) → `build` (cross-compiled binaries, CHANGELOG-entry gate; `make build` has no `-X` version stamp — both binaries read `BUILD_VERSION` from the environment) → `docker` (semver-tagged image, Trivy CVE scan, SBOM, SLSA provenance, Cosign sign+verify) → `deploy-gate` (Helm upgrade + digest verification + 2-min error-rate check, auto-rollback; requires `KUBECONFIG_B64`) → `publish` (GitHub Release). See [`VERSIONING.md`](../../VERSIONING.md) for the full release process. AsyncAPI/OpenAPI contract validation runs as part of `validate-test`, not a separate named step, and must pass before merge.
- **IAM (IRSA), one least-privilege role per binary (rev 0.62 policy v1.3; rev 0.66 policy v1.4).** Pods get AWS access only through their ServiceAccount's IRSA role; the chart passes **no static AWS keys** (rev 0.57). The signature-erasure CronJob runs under its **own** ServiceAccount (`signatureErasure.serviceAccount`, default `<fullname>-reconciler`) and role `iam-user-profile-reconciler` — `deploy/iam/reconciler-policy.json`: `s3:ListBucketVersions`/`s3:ListBucket` and `s3:DeleteObjectVersion` on the signatures bucket and, tag-conditioned, the CRR replica; nothing else (no KMS, SNS, SQS, Glue). The chart refuses to render the CronJob on the server's ServiceAccount. The API server's reference policy `deploy/iam/policy.json` grants S3 `PutObject`/`GetObject`/`GetObjectVersion` on the signatures bucket only (no delete, no version listing, no replica), KMS, `sns:Publish`, Glue read, and two SQS statements: `ConsumeInboundQueues` — `ReceiveMessage`, `DeleteMessage`, `ChangeMessageVisibility`, `GetQueueAttributes`, `GetQueueUrl` on **both** inbound queues only, **no `SendMessage`** (v1.4); and `ForwardToDLQ` — `SendMessage`, `GetQueueAttributes`, `GetQueueUrl` on **their DLQs** only (the DLQ forwarder and its startup preflight; the delegation-ended queue was missing before v1.2). `policy.tf.example` passes every placeholder `templatefile` needs.
- **Glue Schema Registry IAM:** The service pod's IAM role holds `glue:GetSchemaByDefinition` (the startup version lookup, §7.3.1) plus read-only `glue:GetRegistry`, `glue:GetSchema`, `glue:GetSchemaVersion`, `glue:ListSchemas` and `glue:QuerySchemaVersionMetadata` on the Glue registry ARN (the `glue_registry_arn` input of `deploy/iam/policy.json` — not a pod env var). Schema registration (`glue:CreateSchema`, `glue:RegisterSchemaVersion`) is a deploy-time operation performed by the CD pipeline, not the running service. The pod role is never granted write access to the registry.
- **Migrations** run at pod startup (`migrate.Runner.Up`) and **must be expand/contract** (additive first; destructive changes only once no running image needs the old shape): old and new pods share one schema during every rollout, and a rollback (`helm rollback`, `--atomic`) runs the previous image on the newer schema. Since rev 0.59 that case continues instead of crash-looping: `RunMigrations` treats `ErrVersionNotInSource` as a warning when the recorded version is **newer** than every embedded migration and not dirty (a foreign or dirty version still fails startup); `outbox.ApplySchema` does the same for platform-events' tables (§4.4).
- **Scheduling/rollout (rev 0.59):** `topologySpreadConstraints` (hostname `maxSkew 1` `DoNotSchedule`, zone `ScheduleAnyway`) replace hard pod anti-affinity — replicas stay on separate nodes while nodes are available, and the HPA can still scale past the node count (hard anti-affinity left replicas 4–10 Pending); rollouts surge (`maxSurge: 1`, `maxUnavailable: 0`). A `preStop` sleep (`preStopSleepSeconds: 5`, Kubernetes `lifecycle.sleep`, no shell needed) lets the gateway drop the pod from its endpoints before SIGTERM.
- **Gateway (rev 0.59):** the HTTPRoute matches `ingress.blockedPathPrefixes` (default `/api/v1/internal`) with **no backend**, so internal routes are not reachable through the public gateway even if an auth rule is misconfigured (in-cluster callers use the Service); identity headers (`X-User-ID`, `X-Tenant-ID`, `X-Tenant-Roles`) are not in the CORS allow-list (the gateway's authentication sets them); the gateway rate limit is a `BackendTrafficPolicy` (Envoy Gateway has no `rateLimit` on `SecurityPolicy`). NetworkPolicy egress adds OTLP/HTTP 4318 and `networkPolicy.httpEgressPorts` (`80, 8080, 9091` — RAG service, Pushgateway).
- **NetworkPolicy ingress (rev 0.66):** the API port admits the gateway namespace/pods, Prometheus (metrics port only) and the `networkPolicy.internalCallers` allow-list (default `iam-event-consumer`, `iam-delegation`, `iam-org-membership`) — plus, since rev 0.76, the `llmWorkersCaller` peer (llm-workers pods only) — replacing `podSelector: {}` — every pod in the namespace could reach the API directly and claim `iam-system`. A second NetworkPolicy (`<fullname>-reconciler`) selects the reconciler pods by `reconcilerSelectorLabels`: same egress, no ingress.
- **Release deploy (rev 0.59):** `release.yml` takes the `HELM_EXISTING_SECRET` repository/environment variable (required — CI has no `secretValues`) and an optional `HELM_VALUES_FILE`; the chart **fails to render** in `prod`/`staging` without `env.GLUE_REGISTRY_NAME` or `env.RAG_SERVICE_URL` (`iam-user-profile.validateProdValues`), instead of deploying a pod that crash-loops — and, since rev 0.66, without `env.SQS_QUEUE_URL`, `env.DELEGATION_EVENTS_QUEUE_URL` or (CronJob enabled) `env.PROMETHEUS_PUSHGATEWAY_URL` (§12).
- **Graceful shutdown** (explicit sequence in `cmd/server/main.go`, not LIFO defers): (1) HTTP and metrics `Shutdown` (≤ 30 s), (2) outbox `runner.Stop()` while its context is still live, so `OUTBOX_DRAIN_TIMEOUT` (30 s) publishes committed events, (3) cancel background goroutines (sweeps, exporters, model fetcher), (4) stop both SQS consumers **in parallel** (`SQS_DRAIN_TIMEOUT`, 10 s — interrupted handlers are redelivered; sequential stops took 2× that), (5) close Valkey, (6) `DrainAndClose` the app pool and the sysPool on their own 5 s context (`poolDrainCtx`, rev 0.58 — they previously reused the HTTP step's 30 s context, normally expired by then, so the pools force-closed without waiting for in-flight `WithConn`/`RunInTx`), (7) flush tracing and logs. A 5 s `preStop` sleep precedes all of this; `terminationGracePeriodSeconds: 85` = 5 s preStop + 30 s HTTP + 30 s outbox + 10 s SQS + 5 s pool drain + 5 s buffer (HLD §15.3 main.go ordering).
- **Outbox pruning**: **Rev 0.59:** `PrunePublished` deletes one batch per call, so `runMaintenancePass` loops it until a short batch (≤ 1000 batches per pass), and the first pass runs 1–5 min (jittered) after start, then every 24 h — previously one 1000-row call per replica per day, never on pods restarted more often than daily, far below the enqueue rate. `inbox.Store.Prune` already loops. **Correction (rev 0.31) — this is not a Kubernetes `CronJob`.** `PrunePublished` is called from an in-process 24-hour `time.Ticker` inside the long-running server binary's `runMaintenanceSweep` goroutine (`cmd/server/main.go`, started alongside the OOO sweep and the exporter goroutines), not a separate CronJob resource — `deploy/helm/templates/` contains only the signature-erasure CronJob (below), no outbox-pruning one. The actual call is `runner.PrunePublished(ctx, outboxRetention, 1000)` — the per-call row limit is `1000`, not `10000` (v1.2.0, §3.3.3). **Correction (rev 0.51):** the "older than" argument is `outboxRetention`, sourced from its own `OUTBOX_RETENTION_DAYS` env var (default 8 days, §12) — **not** `processedEventsTTL`/`PROCESSED_EVENTS_TTL_DAYS` as this section previously (and incorrectly) documented. That earlier text described a real bug, not just a documentation error: the as-built code passed the SQS consumer's dedup-ledger TTL into the outbox's own prune call, conflating two unrelated retention policies that happened to share the same default value (`8`) at the time, which is why the bug was never observed in practice. Fixed by introducing the dedicated env var; see CHANGELOG.md. **There is no `ReprocessDeadLetters` CronJob or any other wiring of `ReprocessDeadLetters` anywhere in this codebase** — the previously-documented "separate from the existing `ReprocessDeadLetters` CronJob" claim describes something that doesn't exist; `ReprocessDeadLetters`/`ReprocessDeadLettersWith` remain available library calls (§3.3.3) for a future admin/scheduled job, not a wired one today.
- **Signature-erasure reconciler CronJob (review K2)**: a Kubernetes `CronJob` (every 5 min) sweeps `SELECT … FROM users WHERE signature_erasure_pending … ORDER BY random() LIMIT batch` on the sysPool (idx_users_sig_erasure; random order since rev 0.66, so rows that keep failing cannot starve the rest) and, per row, deletes **all versions** of `{tenant}/{id}/signature` (ListObjectVersions → DeleteObjects with versionIds + delete markers) in **both** the primary and the CRR replica bucket; on confirmed full erasure it clears `signature_erasure_pending` (`ClearSignatureErasurePending(tenant, user, erasedKey)` — only while still pending on that key; the trigger clears `signature_erasure_requested_at` with it), on failure it leaves the marker and increments `iam_user_profile_signature_erasure_failed_total{error_reason}` (§11.2). Schedule `*/5 * * * *`, `activeDeadlineSeconds: 360`, batch `SIGNATURE_ERASURE_RECONCILE_BATCH` (100). It runs with the server's identity (`APP_NAME=iam-user-profile`), requires `SYSTEM_DATABASE_URL` (a BYPASSRLS role; outside dev also able to `UPDATE`) and `PROMETHEUS_PUSHGATEWAY_URL` outside dev (rev 0.66), and pushes its metrics to `PROMETHEUS_PUSHGATEWAY_URL` at the end of each run (it is never scraped). Idempotent (a key with no remaining versions is a no-op that clears the marker), so it is safe to re-run and converges after a transient S3/replica outage — the durable analogue of a best-effort inline delete, so a GDPR erasure is never silently left incomplete.

- **Local development stack (rev 0.61/0.66).** `docker-compose.yml` runs PostgreSQL, PgBouncer, Valkey and floci. `POSTGRES_USER` is a bootstrap superuser used only by `scripts/init-db.sql`, which creates `user_profile_migrator` (schema owner, `BYPASSRLS CREATEROLE`; `MIGRATION_DATABASE_URL` and the local `SYSTEM_DATABASE_URL`) and `user_profile_app` (`NOSUPERUSER NOBYPASSRLS`, DML via default privileges) — so RLS is exercised locally. `make rls-check` (`scripts/rls-check.sh`) proves it on the running stack (app role not superuser; no GUC → 0 rows; tenant A cannot read, update or insert tenant B's rows); `make docker-reset` drops the volumes so an old volume is re-initialised. floci runs `scripts/init-floci.sh` (S3 bucket, SNS/SQS topology incl. the fan-out filters of §7.3, Glue schemas) with `FLOCI_INIT_HOOKS_TIMEOUT_SECONDS=180`. **Git hooks:** `make setup` (or `make install-hooks`) installs `.githooks/pre-commit` (tidy, fmt-check, lint, Swagger staleness) and `.githooks/pre-push` (Trivy CVE scan via `make trivy`). **`make trivy`** builds the `linux/amd64` image and runs Trivy with `--severity CRITICAL,HIGH,UNKNOWN --ignore-unfixed --ignorefile .trivyignore` — the same gate as `ci.yml`'s `trivy` job. `.trivyignore` suppresses accepted CVEs; each entry must carry an expiry date and a justification comment. Skip with `SKIP_TRIVY=1 git push` or `git push --no-verify`.

### 13.1 DR and backup posture (HLD §3.4: RTO < 1 h, RPO < 5 min)

- **`user_profile` database**: lives on the shared Multi-AZ RDS instance (HLD §7.1), so DR is largely platform-level — automated daily snapshots plus continuous WAL archiving give point-in-time recovery; the < 5 min RPO is met by RDS's transaction-log shipping and Multi-AZ synchronous standby, and single-AZ failure is covered by automatic failover (HLD §3.4 RTO < 1 h). The service itself holds no state outside this database and S3.
- **Valkey** is a pure cache — it is **not** part of RPO. A cold or rebuilt cache only costs latency (all reads fall through to Postgres, §6.4); no DR action beyond ElastiCache's own Multi-AZ replica is required.
- **Signature S3 bucket**: versioning enabled and cross-region replication configured ahead of the planned Mumbai→UAE migration (HLD §13.3); the KMS key has a replica in the target region. Signature objects are reproducible only by re-upload, so they are treated as durable primary data, not cache. **GDPR-erasure interaction (review K2):** because versioning is on, a GDPR delete must remove **all object versions** of the signature key (a plain `DeleteObject` only writes a delete marker and retains the bytes), and because S3 does **not** replicate version-specific deletes, the erasure must be applied in **both** the primary and the replica bucket — both handled by the signature-erasure reconciler (§13). A backstop **S3 lifecycle rule** expiring **noncurrent versions** of the signature prefix (configured on both buckets) bounds worst-case residual PII retention to that window even if the reconciler is lagging. Retention/DR (keep the bytes for durability) and erasure (destroy the bytes on request) are reconciled by: versions persist for DR, but a *requested* erasure explicitly purges every version in both regions rather than relying on the delete marker.
- **Outbox durability**: unpublished `outbox_events` are part of the database backup, so events in flight at a failover are not lost — the runner resumes publishing them after recovery (at-least-once, §7.5).
- **Region migration**: because `signature_key` stores a bare key (not a region-bound URL) and presigned URLs are minted at read time, a region cutover requires no rewrite of stored references — only the bucket/endpoint config changes.

---

## 14. Testing Strategy

| Layer | Approach |
|---|---|
| Security (CVE scanning) | `make trivy` builds the `linux/amd64` Docker image and runs Trivy (`--severity CRITICAL,HIGH,UNKNOWN --ignore-unfixed`). `.trivyignore` suppresses accepted CVEs; entries must have expiry dates. The `.githooks/pre-push` hook runs this gate before every push. CI (`ci.yml`) runs the same scan after `build-image`, blocking `push`/release on failures. |
| Unit (`core/service`, `core/domain`) | Pure-Go tests with mocked ports; cover validation (delegate same-tenant, OOO window, IANA tz, BCP-47 locale, model allow-list, channel set), batch ordering, default-seeding on provision, optimistic `record_version` conflict → `409` |
| Repository (`adapter/outbound/postgres`) + RLS suite (`test/postgres/`) | `testcontainers`-based against real Postgres; **RLS tests (`test/postgres/rls_test.go`) assert cross-tenant reads return zero rows** with a foreign `app.tenant_id` GUC, and that an INSERT/UPDATE with a foreign `tenant_id` is rejected by the `WITH CHECK` policy — the single most important isolation test. Also: per-tenant `username` uniqueness allows the same username in two tenants; `record_version`/`updated_at` trigger bumps on every UPDATE |
| Lazy provisioning | Self `GET` with no row creates a `provisional` row; a later `POST /internal/users` **enriches it in place** (name/title/username filled, `provisional` cleared) rather than no-op — the §9.1a/#1 data-loss regression test; concurrent lazy-create + Event Consumer create produce exactly one row; `ON CONFLICT … DO UPDATE` never resurrects a `deleted` row; foreign-id GET still `404` |
| Stale-provisional alert (§9.1a / §11.2, review J3) | A `provisional=true` row with `created_at` > 15 min ago and no enrichment → `runProvisionalStaleExporter`'s `iam_user_profile_provisional_users_stale` gauge reads ≥ 1 (warn alert fires); after endpoint 15 enriches it (`provisional` cleared), the gauge returns to 0. A freshly-created stub (< 15 min) does **not** count. |
| Override flags (§8.2, §16 B5) | Federated user PATCHes `display_name` → `display_name_overridden` set to `true`; subsequent `PATCH /internal/users/:id` with a new SAML `display_name` leaves `display_name` unchanged. Flag reset to `false` → next SSO refresh overwrites. Local user: a PATCH does not set the flag implicitly (it stays `false`; only `source='federated'` users get the implicit set), and endpoint #16 never touches local users' display fields (outer `source` guard). An explicit flag in the same PATCH wins over the implicit set. First JIT provision: flags start `false`, SAML values written. |
| Provisioning side-effects | First insert seeds `user_llm_preferences`, `user_availability`, **and the primary `user_emails` row**; an email change (endpoint 16) updates `user_emails` and mirrors `users.email`; duplicate active email within a tenant is rejected by `uq_user_emails_active` (partial unique index on `user_emails (tenant_id, email) WHERE deleted_at IS NULL`) |
| Status lifecycle | Keycloak disable → `status='disabled'`, user still returned by reads with the flag; enable reverses it; `deleted` is terminal |
| Deleted users | Soft-deleted user appears in `POST /users:batch` with scrubbed fields and `status:"deleted"`; truly-absent id appears in `missing` (§5.4); repeated `DELETE /internal/users/:id` is a no-op with no second `UserDeleted` |
| Inbound delegate-pointer cleanup (§8.7 / §8.8.16, review J1) | Alice is OOO with `delegate_user_id = Bob`; **delete Bob** (`DELETE /internal/users/:Bob`) → in the same tx Alice's `user_availability.delegate_user_id` becomes `NULL` and one `UserAvailabilityChanged` is emitted for Alice, while Alice's `status` stays `ooo` (not force-reset to available) and `ooo_until` is unchanged. Same assertion for **disable Bob** via endpoint 16 (`status='disabled'`). An `enable` transition triggers no sweep. Assert the sweep is RLS-scoped (a delegator in another tenant is untouched — impossible anyway since delegate is same-tenant) and uses `idx_user_avail_delegate`. Bob having no inbound delegators → zero extra events. |
| Delegator cache eviction on sweep (§8.7/§8.8.16, review K1) | With Alice's projection cached in `up:user:{tenant}:{Alice}` (delegate_user_id=Bob), deleting/disabling Bob → assert `up:user:{tenant}:{Alice}` is invalidated (tombstoned) post-commit for **each** delegator in the sweep's `RETURNING` set, so an immediate `GET`/batch of Alice reflects `delegate_user_id: null` (not the cached Bob) rather than waiting out the 300 s TTL. Regression guard: without the eviction the read returns the stale delegate. |
| IdP-sync recency guard (§8.8.16, review L2) | Apply endpoint-16 PATCH with `event_time = T2` (email `new@`), then a **reordered** PATCH with `event_time = T1 < T2` (email `old@`) → assert `users.email` stays `new@` (stale event skipped, no `UserUpdated`, `iam_user_profile_stale_idp_sync_skipped_total`++, `last_idp_sync_at` unchanged at T2). A later `event_time = T3 > T2` applies and advances the high-water mark. First event against `NULL last_idp_sync_at` applies unconditionally. Exact replay (same `event_time`, `<=`) is also skipped. |
| Cross-user read minimization (§5.2/§5.4, review L1) | `GET /users/:B` by member A (not self, not admin) → response **omits `phone`** but includes display_name/job_title/credentials/availability/email; the same `GET` by B (self) or by a `tenant_admin`/`owner` → `phone` present. Batch (#2) of B by A → no `phone`; B's own entry in B's batch, or any entry for an admin caller → `phone` present. Assert the redaction is in the projection layer (the row still has `phone` in the DB; it's dropped at serialization by caller relationship). |
| Durable signature erasure (§8.7/§8.8.17/§13, review K2) | GDPR-delete a user with a signature → assert `users.signature_erasure_pending` is set in the scrub tx; a fake object store with **multiple versions** of the key → the reconciler deletes **all versions** (+ delete markers) in **both** primary and replica buckets and only then clears the marker; `iam_user_profile_signature_erasure_pending` returns to 0. **Failure path:** make the replica-bucket delete fail → marker stays set, `iam_user_profile_signature_erasure_failed_total`++; next reconciler run (replica healthy) converges and clears it. Assert a plain single-`DeleteObject` (leaving noncurrent versions) would **not** clear the marker — the reconciler verifies zero remaining versions before clearing. |
| Tenant-offboarding scrub (§7.1/§8.7a, cross-check OFF1/§16 C14) | Seed a tenant with several `active` users (some with a signature, some OOO with a same-tenant `delegate_user_id`); consume a `TenantOffboarded {tenant_id}` event → assert **every** `users` row for that tenant is scrubbed to the terminal state (PII erased, `status='deleted'`, `id` retained, `signature_erasure_pending=true` for rows that had a signature), `user_availability`/`user_llm_preferences`/`user_notification_preferences`/`user_emails` deleted, and `up:*` cache keys evicted. Assert **exactly one `UserDeleted` and one `UserStatusChanged` (→ `deleted`) per scrubbed user**, and one `UserAvailabilityChanged` for each still-live delegator whose pointer the J1 sweep clears (rev 0.54 — corrected from "no `UserDeleted` / no J1 events", which contradicted the implementation; pinned in `scrub_tenant_test.go`). **Idempotency:** redelivering the same event is a no-op (`processed_events` dedup; the batch re-selects only non-`deleted` rows). **Resumability:** simulate a crash after the first batch → the next delivery scrubs the remaining rows. Assert the `signature-erasure` reconciler (K2) then clears every `signature_erasure_pending` marker. A user in a **different** tenant is untouched (RLS-scoped). |
| OOO expiry auto-reset (§8.9) | User sets `status='ooo'` with `ooo_until` 2 min in the future; the in-process sweep fires after `ooo_until` passes → `status` becomes `'available'`, `ooo_from/ooo_until/delegate_user_id` are NULL, `UserAvailabilityChanged` event emitted, cache key evicted. Path A (the Delegation Service clears via endpoint #18 before sweep fires) → sweep's WHERE clause matches nothing, no duplicate event. |
| Delegation-end clears pointer, not status (§8.9 Path A / #18, review J2) | Endpoint #18 with `{delegate_user_id: null}` on a row that is `ooo` with `ooo_until` still in the **future** → `delegate_user_id` becomes NULL, **`status` stays `ooo`** and `ooo_until` is unchanged, `UserAvailabilityChanged` emitted (status:ooo, delegate_user_id:null). Assert the user is **not** flipped to `available` (regression guard for the early-termination case). A subsequent Path B sweep after `ooo_until` passes then resets the row to `available` as normal. Endpoint #18 with `{status:'available'}` (explicit return) still clears the whole row. |
| Signature security | Presigned PUT rejects wrong content-type / oversized / unencrypted uploads; **`image/svg+xml` is rejected at presign**; confirm rejects any `object_key` other than the caller's own `{tenant_id}/{user_id}/signature`; presign/confirm return `409 signature_erasure_pending` while the marker is set; server-side rehash matches uploaded bytes; `expires_in` equals the configured lifetime |
| Rate limiting | Valkey fixed-window counter enforces 10/min/user **across replicas** (two pods share the budget), `429` beyond; on a Valkey error the per-replica fallback still limits; `iam-system` batch callers are keyed by client address |
| Cache | Integration against a real Valkey container (`test/integration/valkey_cache_test.go`); assert miss-fallback, `Fill` (SET NX) back-fill, `Invalidate` tombstone blocks a stale fill and reads as a miss, `Refresh` replaces a live entry but not a tombstone, a failed batch `MGET` reads every id from Postgres, jittered TTL, 50 ms timeout-as-miss |
| Event | Assert outbox row + business row commit atomically; assert PascalCase event types; assert `UserUpdated.changed_fields` includes `email` only on email change; assert Glue-encoded payload bytes decode back to the original struct without error (round-trip test per event type); assert the Glue version is resolved by definition — `test/unit/eventbus` (mock Glue rejecting any action but `GetSchemaByDefinition`, non-`AVAILABLE`/missing-schema errors), the Python parity test for every produced schema, and e2e against floci (`TestE2E_GlueCodec_ResolvesOwnVersion_NotLatest`, `…UnregisteredDefinition_FailsStartup`). Unit tests use `pkg/events/mock.MockPublisher` (`.Published()` for assertions) and `MockConsumer` (`.Inject(env)` to drive the consumer loop); the Glue codec is stubbed in unit tests and exercised against floci in e2e. `UserStatusChanged` is emitted exactly once per status transition (EVT-25…31), and `TestE2E_SNSFilterPolicies_QueueRouting` asserts `delegation-cascade-q` receives the status transitions and no profile edits |
| Idempotency | Replay `POST /internal/users` and re-deliver events; assert no duplicate rows/events (`IsUniqueViolation` path) |
| Consumer dedup + DLQ (§4.2, §7.1) | `test/postgres/inbox_test.go` runs platform-events' `inbox.Store`/`inbox.Handler` against the migrated `processed_events` (uuid) schema: round-trip, per-consumer independence, duplicate skip, non-UUID id → error, `Prune` scoped to its consumer. Consumer unit tests: duplicate skips the handler and bumps the Tier 3 counter, a handler error is not recorded, unknown types are recorded, `RequireDLQ` aborts on no RedrivePolicy and tolerates transient errors |
| Observability standard (§11.2) | `internal/adapter/outbound/metrics/standard_test.go`: production registration order, zero `RegistrationWarning`s from platform-events/pgcommon, `version` only on `platform_build_info`, `obsregistry.Validate` on the full scrape (also written for `metricslint`); `cmd/reconciler/push_test.go`: Pushgateway PUT to `/metrics/job/iam-user-profile-reconciler/cronjob/signature-erasure`. Every test binary uses one gincommon identity (`fixtures.InitMetrics`) |
| Outbox pruning | Integration test: insert N published rows older than `olderThan`; call `PrunePublished(ctx, olderThan, N)`; assert rows deleted and return count equals N. Assert that unpublished rows and rows newer than `olderThan` are left untouched. |
| Contract | Validate handlers against the generated `docs/swagger/swagger.yaml` (`make swag-check` in CI, §3); consumer-driven contract test with RAG & Generation Service for `llm-context` shape; `schema-gov validate` / `extract --check` on `api/asyncapi.yaml` in CI; assert that each published event type's payload validates against the corresponding JSON Schema in `api/asyncapi.yaml` and can be round-tripped through the Glue codec (encode → decode → equal) |
| Integration / e2e | Full provision → read → update → soft-delete cycle against deployed dev |
| Smoke | Post-deploy `/readyz`, one batch read, one llm-context read |
| Security | RLS bypass attempts; verify DB role lacks `BYPASSRLS` (`TestAppRoleLacksBypassRLS`, and `make rls-check` on the local stack); startup refuses an app role that bypasses RLS or a system role without BYPASSRLS/UPDATE (`checkPoolRoles`); prod/staging DSNs without TLS `sslmode` are refused (`cmd/server/env_test.go`); verify no PII in logs; presign rate-limit |
| Concurrency (rev 0.66) | `LockLive` serialises per-user writes: a soft-delete racing `SetAvailability`/preference writes never re-creates erased child rows; a delegate disabled concurrently is never set; concurrent LLM-prefs PATCHes keep both fields; lazy stub vs. webhook provision → exactly one `UserProvisioned`; `Upsert` never changes `status`; future OOO overlapping an active absence extends it, a separate one is `409 ooo_window_conflict`; a half window is cleared by the activation sweep |
| Internal API (rev 0.66) | Provision body `tenant_id` ≠ header → `400 tenant_mismatch`; Idempotency-Key reused with a different body → `422 idempotency_key_reuse`; `DELETE …/availability/delegate?delegate_user_id=` clears only when the pointer still names that delegate; mismatch → `204`, no write, no event |

A CI verification gate runs the RLS isolation suite and the OpenAPI contract check on every PR; both must pass before merge.

---

## 15. GDPR, Data Lifecycle, and Compliance

- **Soft-delete** (§8.7) scrubs PII, retains `id` for audit FK integrity (HLD §8.9 step 9, §13.3). Triggered only after §8.9 reconciliation upstream.
- **Trial-tenant cleanup**: when a trial expires, Realm Provisioner scrubs the Keycloak user (HLD §5.2); the corresponding `iam.tenant.events`/membership cascade leads to a `DELETE /internal/users/:id` for the trial owner's profile. User Profile treats this identically to a GDPR delete.
- **Data export**: tenant_owner export (HLD §13.3) is run by an operator script that reads `user_profile` tables filtered by `tenant_id` — the service exposes no bulk-export endpoint; the operator path uses the `admin_readonly` role and is audit-logged.
- **Retention**: active profile data lives as long as the user is active; audit records about the user are retained 7 years by Audit Log and are never deletable here.

---

## 16. Open Questions and Sign-off Register

This section is the complete residual-risk register for sign-off. Group **A** items are schema/behaviour changes this LLD makes relative to the HLD that need an HLD amendment. Group **B** items are product/cross-team decisions to confirm. Group **C** is resolved, recorded for traceability. None of the remaining open items blocks implementation.

**✅ HLD version-gap notice — CLOSED (LLD rev 0.17, 2026-07-02).** Earlier drafts of this register cited a parent HLD of **v1.47** and claimed the Group-A amendments landed in **v1.42–v1.46** — versions that never existed. Rev 0.16 reconciled this to the authoritative **v1.38** baseline; the HLD has since been **amended to v1.39**, which incorporates A1–A5 into §7.4 (and the §5.5 signature wording). Every Group-A item is now resolved against a real HLD version, and every parent-HLD reference in this LLD cites **v1.39**:

- **A6, A7, A8, A9** were already resolved by v1.36 (`credentials` jsonb), v1.37 (inline LLM-prefs `text[]`), and v1.38 (`delegate_id`/`note`); A8 needed no HLD change. These stay **RESOLVED**.
- **A1, A2, A3, A4, A5 are now incorporated into HLD v1.39 §7.4** (amendment applied 2026-07-02): per-tenant `UNIQUE (tenant_id, username)` with nullable `username` (A1); `signature_key` storage rename with the API field `signature_url` preserved (A2); `tenant_id NOT NULL` on both preference tables (A3); the new `users` columns + five ENUM types + composite `(user_id, tenant_id)` child FKs (A4); and the full `user_emails` DDL (A5). Their register entries below are marked **RESOLVED (HLD v1.39)**. The LLD content is unchanged — the HLD baseline caught up to the as-built LLD. See **B9** (now closed).

### A. HLD §7.4 / schema amendments (require HLD sign-off)

A1. ~~**Per-tenant `username` uniqueness.**~~ **RESOLVED (HLD v1.39 §7.4).** This LLD replaces the HLD's former global `username citext UNIQUE` with `UNIQUE (tenant_id, username)` (§4.2), because a global index would forbid two tenants each having a user "asha". HLD **v1.39 §7.4** now defines the per-tenant constraint and makes `username` nullable (federated JIT users may lack one), matching this LLD.

A2. ~~**`signature_url` → `signature_key` storage rename.**~~ **RESOLVED (HLD v1.39 §7.4, §5.5).** This LLD renames the stored column to `signature_key` (a bare S3 object key) while keeping the API field `signature_url` (§4.2, §5.4 #14, §10.3). HLD **v1.39 §7.4** now names the column `signature_key`, and §5.5 records that the API boundary preserves `signature_url` with presigned URLs minted at read time.

A3. ~~**`tenant_id` added to preference tables.**~~ **RESOLVED (HLD v1.39 §7.4).** This LLD adds `tenant_id NOT NULL` to `user_llm_preferences` and `user_notification_preferences` so every domain row carries the RLS Layer-2 key required by HLD §7.2 (§4.2, §4.3, §10.1). HLD **v1.39 §7.4** now includes `tenant_id` on both preference tables, so the §7.2 "every `user_profile` row has `tenant_id`" guarantee holds for the whole schema.

A4. ~~**New `users` columns and ENUM types.**~~ **RESOLVED (HLD v1.39 §7.4).** This LLD adds the `source`, `record_version`, `provisional`, `display_name_overridden`, and `job_title_overridden` columns and the `user_status` / `user_availability_status` / `urgency_threshold_level` / `email_source` / `user_source` ENUM types (§4.1, §4.2); child tables carry `record_version`/`updated_at`, with `created_at`/`deleted_at` only where a table has its own lifecycle (`user_emails`, `user_notification_preferences`) — the singleton shadow tables carry only `updated_at` (see A8). HLD **v1.39 §7.4** now defines the ENUM block, the added `users` columns, `record_version` across the table family, and the composite `(user_id, tenant_id)` child FKs. Exhaustive index/trigger/validation detail remains delegated to this LLD §4.

A5. ~~**`user_emails` table newly authored.**~~ **RESOLVED (HLD v1.39 §7.4).** The HLD had listed `user_emails` in the §7.1 topology for `user_profile` without DDL. This LLD authored the full schema (`is_primary`, `verified_at`, `source` ENUM, partial unique indexes, RLS policy, `sync_primary_email` trigger — §4.2, §4.5). HLD **v1.39 §7.4** now defines the `user_emails` table (multi-address / federated email-match / email-change history); the trigger and index detail remains LLD-owned. See B2.

A6. ~~**`credentials` data type: `text[]` → `jsonb` key→value map.**~~ **RESOLVED (HLD v1.36).** `users.credentials` changed from `text[]` (`["P.Eng","PMP"]`) to `jsonb NOT NULL DEFAULT '{}'` — a `map[string]string` of credential category → value — to support partial-merge PATCH and key-based deletion (`delete_credentials[]`), which a flat array cannot express (§2.1, §4.2, §5.4 (3)). Incorporated in HLD §7.4 / §5.5 (v1.36 — a version present in the authoritative v1.38 HLD's changelog, so this item stays resolved). Service-layer caps (≤ 32 keys, key ≤ 64 chars, value ≤ 64 chars) and the merge/delete contract are authoritative in this LLD §4.2 / §5.4 (3), which HLD §7.4 explicitly delegates to this LLD. **Note (cap-number divergence):** the HLD v1.38 changelog's v1.36 entry cites illustrative caps of "≤ 50 keys, key ≤ 64, value ≤ 100"; this LLD's as-built caps are ≤ 32 / ≤ 64 / ≤ 64. Because the HLD delegates the authoritative caps to this LLD, the LLD values govern; the HLD changelog's illustrative numbers should be reconciled to match (or dropped) at the next HLD touch. Tracked in B9.

A7. ~~**`user_llm_preferences`: `context_documents uuid[]` / `default_template_id uuid` → inline `text[]`.**~~ **RESOLVED (HLD v1.37).** The HLD §7.4 baseline modelled `context_documents` as `uuid[]` and a single `default_template_id uuid`, assuming a separate document/template store that resolves the UUIDs. No such service exists or is planned, so the as-built schema stores **inline free text**: `context_documents text[]` (context snippets, ≤ 10 × ≤ 1000 chars) and `templates text[]` (prompt-template strings, ≤ 20 × ≤ 500 chars), consumed directly by the RAG & Generation Service. The erroneous `max 64` cap is corrected to the authoritative API limit of 10; `preferred_model`/`writing_tone` DB defaults are empty-string sentinels (service always writes them). Incorporated in HLD §7.4 / §5.5 / §10.2 (v1.37). Field semantics and caps are authoritative in this LLD §4.2 / §5.4 (13).

A8. ~~**`created_at` / `deleted_at` on `user_availability` and `user_llm_preferences`.**~~ **RESOLVED (LLD rev 0.8) — no HLD change required.** Earlier LLD drafts added `created_at`/`deleted_at` to every child table "for consistency." These two tables are **singleton shadows** of the parent `users` row and carry only `updated_at`: `created_at` would always equal `users.created_at` (rows seeded in the same provisioning txn), and the rows are **hard-deleted** on GDPR delete (§8.7), so a `deleted_at` soft-delete marker would mislead. `user_notification_preferences` legitimately keeps `deleted_at` (per-row soft-delete). The HLD §7.4 baseline already carries only `updated_at` on these tables, so this is an LLD self-correction, not an HLD amendment (§4.2 "Lifecycle columns" note).

A9. ~~**`user_availability` column names; `processed_events` shape.**~~ **RESOLVED (HLD v1.38 / LLD rev 0.9).** The as-built `user_availability` schema names the OOO columns `delegate_id` and `note`, not the HLD/earlier-LLD `delegate_user_id` / `auto_message`. The public API request/response uses these same names; only the `UserAvailabilityChanged` **event payload** keeps `delegate_user_id` (intentional column-vs-event distinction — §4.2 "Naming" note). `note` (≤ 500 chars) is a free-text display string, not an auto-sent message. HLD §7.4 updated to match (v1.38). Separately, `processed_events.event_id` is `text` (not `uuid`) so it can also dedupe replayed external broker (SNS/SQS) message IDs, and it has **no `event_type` column** — the `(event_id, consumer)` PK alone serves the table's sole idempotency purpose, and an informational column would only add write overhead. `processed_events` is LLD-only (no HLD change). **Superseded (rev 0.74):** the column is now `delegate_user_id` (migration `000002`), matching the HLD and every wire name; `delegate_id` remains only as a deprecated HTTP alias and in iam-delegation's payload (§4.2 "Naming"). **Superseded in part (rev 0.55):** `processed_events.event_id` is now `uuid`. The ledger is platform-events' `inbox`, which only records UUID envelope IDs (a non-UUID id is dead-lettered, never recorded), so the "external broker message IDs" rationale for `text` no longer applies; the table shape otherwise matches the inbox package's own migration.

### B. Decisions to confirm (product / cross-team)

B1. ~~**Availability vs. delegation double-write (§2.3, §8.6).**~~ **RESOLVED.** The Delegation Service is the coordinator. The frontend calls `POST /delegations` once. The Delegation Service (1) pre-validates the delegate (fast 422 to user before any DB write), (2) calls `PUT /api/v1/internal/users/:id/availability` (endpoint #18) and waits for a 200, then (3) commits its own delegation row and enqueues `DelegationStarted`. This ordering ensures there is never a `DelegationStarted` event without a matching `user_availability` record. User Profile re-validates the delegate as defense-in-depth (race guard). See §2.3, §8.6, and §8.8.18 for the full design.

B2. ~~**`user_emails` semantics (§4.2).**~~ **RESOLVED (HLD v1.39 §7.4; see A5).** The multi-email model, `verified_at`, `is_primary` semantics, and verified-on-provision behaviour are defined authoritatively in this LLD §4.2 / §4.5 and are now reflected in HLD **v1.39 §7.4**. Closed with A5.

B3. ~~**`preferred_model` allow-list ownership (§4.2).**~~ **RESOLVED.** Canonical list is owned by the RAG & Generation Service. User Profile fetches it via an outbound `GET {RAG_SERVICE_URL}/api/internal/models` call on startup and refreshes on a 5-minute TTL; validation at `PUT /users/:id/llm-preferences` uses this cached list. Fail-open on fetch failure (RAG & Generation Service re-validates at inference time). See §4.2 prose and §8.8.7 Mermaid.

B4. ~~**Locale duplication (§5.4).**~~ **RESOLVED.** `llm-context` returns `users.locale` (the user's own locale) only. There is no tenant-level language input: the locked design has no `tenants.default_locale` field for the RAG & Generation Service to resolve — correspondence language is determined by the Tender document, not a tenant default. User Profile therefore returns only the user's own locale and does not inject or consult any tenant locale. Org & Membership is not in this loop. *(Correction from prior resolution text, which incorrectly stated that RAG & Generation Service resolves tenant locale via Org & Membership — that flow does not exist.)*

B5. ~~**Federated display-field ownership (§8.2).**~~ **RESOLVED.** Per-field `display_name_overridden` and `job_title_overridden` boolean columns added to `users` (both `DEFAULT false`). When `display_name` or `job_title` is PATCHed via endpoint #3 on a `source='federated'` user, the service sets the corresponding flag to `true` unless the request sends the flag explicitly; subsequent SSO attribute refreshes (endpoint #16) skip flagged fields. **Correction (rev 0.34): flags ARE returned in the public API body** (`UserResponse.DisplayNameOverridden`/`JobTitleOverridden`, `dto.go`) — not withheld as previously documented. The user themself (self PATCH via endpoint #3) or a `tenant_admin`/`owner` can set or reset a flag (`display_name_overridden` / `job_title_overridden`); another non-admin user gets `403` (`user_handler.go` PatchUser). Resetting to `false` re-enables IdP sync for that field. On first JIT provisioning, flags are `false`, so IdP values are always written initially. See §4.2 DDL, §4.2 notes, §8.2, §5.3 endpoint #3, §8.8.3 Mermaid (PATCH — sets flag), and §8.8.16 Mermaid (internal PATCH — respects flag).

B6. ~~**Service SLO assignment (§11.1).**~~ **RESOLVED.** Explicit User Profile SLOs confirmed and recorded in §11.1: batch read (hot path) 30 ms p99; single read 20 ms p99; writes 100 ms p99; cache hit < 20 ms; DB fallback < 50 ms; availability 99.9% monthly. HLD/SLO catalogue to be updated with this service's explicit row.

B7. ~~**PgBouncer pool tuning (§3.3.2).**~~ **RESOLVED.** `MinConns = 0` (required under PgBouncer transaction pooling); `MaxConns = 10–20` per pod instance. Exact value to be confirmed and locked during load testing; `pool_size` set accordingly. See §3.3.2 and §4 pool config.

B8. ~~**`processed_events` range partitioning (§4.2).**~~ **RESOLVED.** Current unpartitioned implementation retained for MVP. `processed_events_processed_at_idx` *(rev 0.31: corrected name)* is sufficient for the 24-hour in-process maintenance-sweep `DELETE` *(rev 0.31: not hourly, and not a CronJob — an in-process ticker, §13)* at current scale. Convert to `PARTITION BY RANGE (processed_at)` (monthly or weekly) when throughput reaches millions of events per day or the sweep's `DELETE` duration exceeds 5 s — at that point `DROP TABLE processed_events_YYYY_MM` replaces the row-level `DELETE` with a zero-lock instantaneous operation. Trigger: revisit at or after load testing (§16 B7).

B9. ~~**HLD parent-version gap — v1.47/v1.42–v1.46 claims vs authoritative v1.38.**~~ **RESOLVED (HLD v1.39, LLD rev 0.17).** The LLD had been drafted citing parent HLD **v1.47** and asserting its Group-A amendments landed in non-existent **v1.42–v1.46**. Reconciled to the real **v1.38** baseline in rev 0.16, then closed in rev 0.17: the HLD has been **amended to v1.39**, which incorporates A1–A5 into §7.4 (and the §5.5 signature wording), and this LLD's parent-design citation now reads **v1.39** throughout (header, §1, §1.1, footer). Final status of each Group-A item:

- **Resolved by v1.36–v1.38:** A6 (`credentials` jsonb, v1.36), A7 (inline LLM-prefs `text[]`, v1.37), A9 (`delegate_id`/`note`, v1.38). A8 needs no HLD change.
- **Resolved by v1.39 §7.4 (amendment applied 2026-07-02):** A1 (per-tenant `username` uniqueness), A2 (`signature_url`→`signature_key`), A3 (`tenant_id` on preference tables), A4 (new `users` columns + ENUMs + composite child FKs), A5/B2 (`user_emails` DDL). The LLD design for each was unchanged and correct; the HLD baseline has now caught up.
- **Cap divergence:** A6's HLD-changelog illustrative caps (≤50/≤64/≤100) differ from the LLD's authoritative caps (≤32/≤64/≤64); HLD delegates caps to the LLD, so the LLD governs but the HLD numbers should be reconciled.

**Resolution (2026-07-02):** option (a) was taken — the HLD was amended to **v1.39**, incorporating A1–A5 into §7.4 (see the HLD v1.39 changelog entry). The LLD schema and the authoritative HLD baseline now agree; no residual version gap remains. The only open nit is the A6 cap-number divergence (HLD changelog's illustrative ≤50/≤64/≤100 vs the LLD's authoritative ≤32/≤64/≤64), which the HLD delegates to this LLD — reconcile the HLD changelog numbers at the next HLD touch.

### D. Deferred decisions (not blocking implementation; revisit when trigger condition is met)

D1. **Migrate event serialization from JSON to Protobuf when gRPC is added.**

Current state: event payloads are JSON (§7.2). This is appropriate for an HTTP-only service at IAM event volumes.

Trigger: introduction of gRPC transport to this service.

Rationale: gRPC is built on Protobuf; the toolchain (`protoc`, `protoc-gen-go`, generated stubs) is already paid at that point. Maintaining JSON Schema in `api/asyncapi.yaml` and Protobuf `.proto` files as parallel schema sources adds no value once gRPC is present. Protobuf also eliminates the need for a separate JSON Schema validation step — the type system enforces the contract at compile time.

Migration steps (at the time gRPC is added):
1. Define all five published event message types as Protobuf messages in `api/proto/user_profile_events.proto` alongside the gRPC service definition.
2. Update `api/asyncapi.yaml` `schemaFormat` from `application/vnd.aai.asyncapi+json;version=3.0.0` to `application/vnd.google.protobuf;version=proto3`.
3. Update the Glue registry data format from JSON to Protobuf (`RegisterSchemaVersion` with `DataFormat: PROTOBUF`).
4. Replace `GlueCodec.Encode/Decode` JSON bytes with Protobuf-marshalled bytes — the `outbox.Enqueue` call and the consumer decode path are otherwise unchanged.
5. Ship the `.proto` file to each consumer repo; replace manual JSON struct parsing with generated types.
6. Do not migrate until gRPC is actually introduced — premature migration pays the toolchain cost without the benefit.

---

### C. Resolved (recorded for traceability)

C1. **Signature hash verification.** The service re-hashes the stored object server-side on confirm (§5.4 step 3); the S3-ETag shortcut is an optional optimization for single-part PUTs, not the contract.

C2. **Lazy-provision vs authoritative data (§9.1a, §5.4 #15).** Resolved via `ON CONFLICT … DO UPDATE` enrichment + `provisional` flag; the no-op-replay version churn is closed by the §4.5 trigger `WHEN` guard. *(Rev 0.66: both creators now `Insert … ON CONFLICT DO NOTHING` and only the inserter emits `UserProvisioned`; enrichment of an existing stub runs under `LockLive` and never writes `status`.)*

C3. **`user_emails` population (§5.4 #15).** Provisioning and email-change now maintain it, so federated email-match and per-tenant email uniqueness hold.

C14. **Tenant offboarding did not scrub User-Profile-owned PII (tenant-offboarding-workflow cross-check OFF1) — RESOLVED (LLD rev 0.26).** The `cancelled → suspended → offboarded` wind-down deletes the Keycloak realm (Realm Provisioner) and scrubs Org & Membership's tenant-scoped rows, but **User Profile holds per-user PII in its own database** (`display_name`, `phone`, `job_title`, `credentials`, the signature S3 object, availability) that neither reaches — O&M's `ON DELETE CASCADE` is confined to O&M's DB, and UP had **no** tenant-offboarding trigger (its only scrub path was the per-user `DELETE /internal/users/:id`, and its SQS consumer was forward-compat/empty). So an offboarded tenant's user PII survived indefinitely — a GDPR/§13.3 hole. Fixed by giving User Profile its **first active inbound subscription**: it consumes **`TenantOffboarded`** on `iam.tenant.events` (queue `tenant-lifecycle-user-profile-q`, filter policy on `EventType=TenantOffboarded`, `processed_events` idempotency) and performs a **tenant-wide GDPR scrub** (§8.7a) — batched over all tenant users, applying the identical per-row §8.7 scrub (PII erased, `status='deleted'`, `id` retained for audit FK, `signature_erasure_pending` set so the K2 reconciler erases each signature object in both regions), **no** per-user `UserDeleted` fan-out (the tenant-level event is the audit signal) and **no** J1 inbound-pointer sweep (the whole tenant is scrubbed, so no surviving cross-tenant delegator dangles) — **superseded by rev 0.54: the as-built `ScrubTenant` replays per-user `SoftDelete`, so it does emit one `UserDeleted` per user and runs the J1 sweep (§8.7a)**. Idempotent/resumable, matching the offboarding saga. Each service now erases the PII it owns on the same terminal event. Cascaded: §3.3.3 (consumer no longer forward-compat-only), §7.1 (active subscription), §8.7a (new flow + invariant), §14 test. Paired with Org & Membership §15.5 (UP-scrub note + `TenantOffboarded` producer/consumer clarification, OFF2). No schema change (reuses the K2 marker + existing scrub columns). Surfaced by checking `tenant-offboarding-workflow.md` against both LLDs.

C13. **Signature `signature_image_hash` could momentarily mismatch the served bytes under cache + S3 versioning (approver-approval-workflow cross-check W3) — RESOLVED (LLD rev 0.24).** With the bucket versioned (C10/K2) and the key fixed per user, a "latest-version" presigned GET could return a hash that didn't match the bytes the URL resolved to (best-effort cache-DEL lag, or a read straddling an update), breaking the approver-approval workflow's "the artifact used the intended signature" proof (Stage 5–7). Fixed by recording the confirmed object's S3 `versionId` (new nullable `users.signature_version_id`, written with `signature_key`/`signature_image_hash` in one tx at endpoint 11) and having endpoint 14 mint the presigned GET **pinned to that `versionId`** — so served bytes always match the served hash. Additive nullable migration (lazy backfill on next confirm; NULL falls back to latest-version until then). Cascaded: §4.2 `users` column, §5.4 (11)/(14) specs, §6.1 `up:sig` value shape. No HLD change. Surfaced by checking `approver-approval-signature-workflow.md` against this LLD.

C12. **IdP attribute-sync (endpoint 16) had no recency guard against out-of-order webhooks (architecture-review L2) — RESOLVED (LLD rev 0.22).** Keycloak-derived `email`/`display_name`/`job_title` changes arrive as synchronous PATCHes from the Event Consumer, whose SQS source is unordered — so two out-of-order change webhooks for the same user could apply last-writer-by-arrival and regress `email` to a stale value (dedup covers replays, not reordering). Added a **consume-side recency guard**: the PATCH carries the source webhook's CloudEvents `time` as `event_time`; endpoint 16 applies only if `event_time > users.last_idp_sync_at` (new nullable column) and advances the high-water mark; a stale/reordered event is a 200 no-op (`iam_stale_idp_sync_skipped_total`++, no `UserUpdated`). Makes the attribute projection order-independent (newest IdP change wins), the same last-writer-wins discipline as O&M EVT-14; UP correctness no longer depends on EC ordering (EC may still serialize per-user as defence in depth, §7.1). User-initiated PATCH (endpoint 3) keeps `record_version` locking. Additive nullable migration. Cascaded: §4.2 column, §8.8.16 flow + note, §7.1 EC note, §11.2 metric, §4.4 migration, §14 test. No HLD change.

C11. **Read projection over-disclosed `phone` to any tenant member (architecture-review L1) — RESOLVED (LLD rev 0.22).** §5.2 permits any same-tenant member to read another member's profile (dashboard/picker/override need display data), and endpoint #1 returned the full profile including `phone` — personal contact PII with no cross-user consumer in any documented flow. Added **field-level read minimization**: a cross-user read (member reading another user via #1/#2) returns a reduced projection (name, job_title, credentials, availability, email, status) with **`phone` omitted**; `phone` is returned only to self or `tenant_admin`/`owner`. Applied in the projection/serialization layer keyed on caller relationship (RLS handles the tenant boundary, not intra-tenant field minimization). The batch (#2) already omitted `phone`; this makes the single-GET consistent. Recorded as an explicit field-visibility decision (credentials/email retained cross-user as directory-appropriate; extensible if product wants them minimized too). Cascaded: §5.2 rule, §5.3 endpoint-1 row, §10.4 PII note, §14 test. No schema/HLD change.

C10. **GDPR signature-image erasure was best-effort and version-incomplete (architecture-review K2) — RESOLVED (LLD rev 0.21).** The GDPR scrub deleted DB PII transactionally but the S3 signature image (PII) via a single **best-effort** `DeleteObject` — which, under the bucket's versioning + cross-region replication (§13.1), (a) could fail silently with no retry/reconcile, (b) only wrote a delete marker while retaining the object *versions* (bytes recoverable), and (c) didn't reach the replica region (version deletes aren't replicated). So a "completed" erasure could leave the image retrievable. Fixed with a durable, version-complete, cross-region erasure: new `users.signature_erasure_pending` marker (+ `idx_users_sig_erasure`) set in the scrub tx; a `signature-erasure` reconciler CronJob (§13, ~5 min) deletes **all versions** (+ delete markers) of the key in **both** primary and replica buckets and clears the marker only on confirmed full erasure; `iam_signature_erasure_pending` gauge + `iam_signature_erasure_failed_total` **page** (compliance signal, §11.2); an S3 noncurrent-version lifecycle rule on both buckets backstops residual (§13.1). Erasure SLA documented (minutes; observably complete when the gauge hits 0, §10.4). Additive migration (§4.4). Cascaded: §4.2 column+index, §8.7 flow, §8.8.17 diagram, §10.4, §11.2, §13 CronJob, §13.1, §14 test. No HLD change.

C9. **J1 delegate-pointer sweep didn't evict the delegators' cache (architecture-review K1) — RESOLVED (LLD rev 0.21).** The J1 sweep (rev 0.18) nulls `delegate_user_id` on other users' (delegators') `user_availability` rows and emits `UserAvailabilityChanged`, but the delete/disable paths evicted only the *deleted/disabled user's* `up:*` keys — not the delegators' `up:user:{tenant}:{delegator}` keys (which cache the projection incl. `delegate_user_id`, 300 s TTL). So the stale "delegating to Deleted user" was re-served from cache for up to the TTL, defeating J1 for that window. Fixed by having the sweep `UPDATE … RETURNING user_id` and post-commit `DEL up:user:{tenant}:{delegator}` for each returned delegator — ordinary local-write invalidation (§6.3), just on the swept rows. Cascaded: §8.7 flow, §8.8.16 disable note, §8.8.17 diagram, §4.2 delegate note, §14 test. Completes J1; no schema/HLD change.

C8. **`iam_` metric prefix shared across IAM services (architecture-review J4) — RESOLVED (LLD rev 0.20).** §11.2's earlier conditional hedge ("if other IAM services also emit `iam_*`, adopt `iam_user_profile_*`") is now decided: the condition is confirmed (Org & Membership emits `iam_*` too), and the resolution keeps the shared `iam_` prefix + disambiguates by the Prometheus `job` label, with two subsystem conventions — custom metric names are unique across IAM services, and multi-emitter queries aggregate `by (job)`. The per-service-prefix alternative was rejected (fragments cross-service dashboards; `job` already disambiguates). Documented identically in the Org & Membership LLD §11.2 (§16 A50). No metric renames.

C7. **Never-enriched provisional stub had no signal (architecture-review J3) — RESOLVED (LLD rev 0.20).** The §9.1a lazy stub (`provisional=true`, sentinel email) is normally enriched by endpoint 15 within seconds; if that authoritative call never arrives (dropped Event-Consumer event / lost webhook / broken invite path), the stub persisted indefinitely with no real primary email and no alert — an invisible degraded user masking a broken provisioning path. Added a scheduled gauge `iam_provisional_users_stale` (count of `provisional=true` rows older than 15 min) + a **warn** alert on `> 0` (§11.2), plus a §9.1a note and a §14 test. Turns a silent failure into a paged signal. No schema change (the `provisional`/`created_at` columns already exist).

C6. **Endpoint #18 conflated "delegation ended" with "delegator returned" (architecture-review J2) — RESOLVED (LLD rev 0.19).** §8.9 Path A had Org & Membership call endpoint #18 with `status: available` on any delegation end, which force-cleared the delegator's OOO. An **early** end (delegate removed §8.8, or admin cancel) while the user is still inside their OOO window wrongly flipped a still-away user to `available`/assignable and wiped their `ooo_until`. Fixed by splitting the two intents at endpoint #18: on delegation **end**, O&M sends **`{delegate_user_id: null}` only** (clear the pointer, leave `status`/`ooo_until`), never `status: available`. The delegator's return to `available` is owned **solely by User Profile** — the §8.9 Path B `ooo_until` sweep or the user's explicit endpoint #5 — so a delegation-end never overrides the authoritative OOO window. On natural co-expiry (`ends_at` ≈ `ooo_until`) Path B resets the row within its ≤60 s cadence, so the user still ends up available. Paired with the Org & Membership LLD change (rev 1.46, §16 A49) — Org & Membership was the delegation coordinator at the time this fix landed; that role has since moved to the standalone Delegation Service (ADR-0008 Option C, rev 0.41). Cascaded: §8.9 Path A, §8.8.18 end-call note, endpoint-#18 catalogue row, §4.2 delegate note reconciled, §14 test. No HLD change (the `UserAvailabilityChanged` event and endpoint already exist).

C5. **Inbound delegate-pointer cleanup on delete/disable (architecture-review J1) — RESOLVED (LLD rev 0.18).** `user_availability.delegate_user_id` is a soft reference validated only at write time; nothing invalidated it when the referenced delegate was later GDPR-deleted (§8.7) or disabled (endpoint 16), so a delegator's row could dangle at a scrubbed/deactivated identity ("delegating to Deleted user" in the dashboard header). Fixed by sweeping inbound pointers in the same transaction on both paths — `UPDATE user_availability SET delegate_user_id = NULL WHERE tenant_id = <target> AND delegate_user_id = :id` + `UserAvailabilityChanged` per affected delegator — with a new supporting partial index `idx_user_avail_delegate`. The delegator's `status` is deliberately left unchanged (delegate-gone ≠ delegator-returned — that conflation is the separate J2 concern). No HLD change (behavior + an LLD-owned index; the event already exists). Cascaded: §4.2 `user_availability` index + `delegate_user_id` note, §8.7 delete flow, §8.8.16 disable note, §14 test. See the review doc `iam-user-profile-architecture-review.md` J1.

C4. **Hot endpoint method — `POST /users:batch` vs HLD `GET /users:batch`.** HLD §5.5 names the User Profile hot endpoint `GET /users:batch`. This LLD implements it as **`POST /api/v1/users:batch`** with a JSON body (§5.3 #2, §5.4 (2)) for a documented reason: 200 UUIDs would produce a ~7,400-char query string that exceeds the safe URL length for browsers/proxies/CDNs. This is a deliberate, well-justified LLD refinement of the HLD, not an error — HTTP caching is not lost because the path is served from Valkey. Recorded here for traceability; a one-line HLD §5.5 note ("hot endpoint is `POST /users:batch` — POST used to carry the id list in the body") would remove the surface-level mismatch, but no design change is needed.

---

## 17. Appendix — Error Taxonomy

**All error responses** use `Content-Type: application/problem+json` (RFC 9457), implemented by `platform-gincommon/v2 pkg/problem` + `pkg/gincommon.AbortWithProblem`. The body shape is the same whether the error came from middleware (auth failures, panics, timeouts) or a handler:

```jsonc
{
  "type":      "https://errors.company.com/user-profile/user-not-found",
  "title":     "User Not Found",
  "status":    404,
  "detail":    "user not found",          // omitted for 500s (never leaks internal text)
  "instance":  "/api/v1/users/...",
  "traceId":   "4bf92f3577b34da6a3ce929d0e0e4736",
  "errorCode": "USER_NOT_FOUND",          // stable UPPER_SNAKE_CASE — branch on this
  "tenantId":  "550e8400-...",
  "timestamp": "2026-10-17T14:30:00Z"
}
```

Validation-failed responses additionally carry a `validationErrors` extension (`field` + `message` only — the service-layer rule code such as `invalid_timezone` is not surfaced, `validation.go` `abortValidationErrors`). Validation runs in **two layers**, both answering `errorCode: VALIDATION_FAILED`:

1. **Binding layer → `400`**, platform type `…/platform/validation-failed` (`gincommon.BindingError`, `errors.go` `abortBindingError`): struct-tag rules in `dto.go` (lengths, `min`/`max`, `required`). Unknown JSON keys and malformed JSON get the same `400 VALIDATION_FAILED` with detail "The request could not be bound." and no `validationErrors`. Example — `PATCH /users/:id` with `{"locale":""}` (tag `omitempty,min=2,max=20`; the pointer is non-nil, so the rule applies):

```jsonc
{
  "type":      "https://errors.company.com/platform/validation-failed",
  "status":    400,
  "errorCode": "VALIDATION_FAILED",
  "validationErrors": [
    { "field": "locale", "message": "must be at least 2 characters" }
  ]
}
```

2. **Service-rule layer → `422`**, type `…/user-profile/validation-failed` (`typeValidationFailed`): the `service.Validate*` rules the handler runs after binding (IANA timezone, BCP-47 pattern, E.164 phone, display-name characters, credentials, OOO window, …). All failing fields are listed together. Example — `{"timezone":"Mars/Base"}`:

```jsonc
{
  "type":      "https://errors.company.com/user-profile/validation-failed",
  "status":    422,
  "errorCode": "VALIDATION_FAILED",
  "validationErrors": [
    { "field": "timezone", "message": "must be a valid IANA timezone (e.g. America/New_York)" }
  ]
}
```

The implementation registers each domain error code as a `problem.Type` in `internal/adapter/inbound/http/problem_types.go` via `problem.MustType()`. For constraint violations the service uses `pgcommon.ConstraintName(err)` (HLD §9.3) to choose the right domain type. Clients **must branch on `errorCode` and `status`, never on `title` or `detail`** (human text, subject to change). `errorCode` values are stable, UPPER_SNAKE_CASE, and versioned with this taxonomy.

| `errorCode` | HTTP | Meaning |
|---|---|---|
| `INVALID_ID` / `INVALID_REQUEST` / `EMPTY_BATCH` / `EMPTY_PATCH` / `INVALID_IDEMPOTENCY_KEY` / `VALIDATION_FAILED` (binding) | 400 | malformed body / invalid UUID / empty array / empty PATCH / bad idempotency key / binding-level field errors with `validationErrors[]` |
| `TOO_MANY_IDS` | 400 | `> MAX_BATCH_IDS` (200) ids requested |
| `DUPLICATE_EVENT_TYPE` *(rev 0.30)* | 400 | `PUT` notification-preferences body lists the same event type more than once |
| `TENANT_MISMATCH` | 400 | provisioning body `tenant_id` differs from `x-tenant-id` (rev 0.66) |
| `UNAUTHORIZED` | 401 | no `RequestContext` at all, or malformed identity headers |
| `FORBIDDEN` | 403 | role insufficient / not owner |
| `USER_NOT_FOUND` | 404 | no such user in tenant (RLS-scoped) |
| `SIGNATURE_NOT_FOUND` | 404 | user has no signature |
| `VERSION_CONFLICT` | 409 | optimistic `record_version` mismatch (§9.1) |
| `USER_ALREADY_EXISTS` | 409 | email/username collision on provision or PATCH identity (rev 0.59) |
| `DUPLICATE_REQUEST` *(rev 0.30)* | 409 | internal provisioning request's `Idempotency-Key` matches a request already being processed |
| `SIGNATURE_ERASURE_PENDING` *(rev 0.59)* | 409 | presign/confirm while the previous signature is still being erased; retry after the reconciler run |
| `OOO_WINDOW_CONFLICT` | 409 | a later, separate future OOO window while an absence is in progress (rev 0.66) |
| `INVALID_SIZE` | 413 | oversized signature upload (payload-size rejection, not semantic validation) |
| `UNSUPPORTED_MEDIA_TYPE` *(rev 0.30)* | 415 | `RequireJSONContentType` middleware — request to the `/api/v1` group did not send `Content-Type: application/json` |
| `VALIDATION_FAILED` (service layer) | 422 | `validationErrors[]` lists each failing field/message from service-layer validation (timezone, locale and OOO-window failures included) |
| `HASH_MISMATCH` | 422 | server-recomputed SHA-256 ≠ client-supplied value (§8.8.11); client must re-presign and re-upload |
| `INVALID_DELEGATE` | 422 | delegate not active / not same tenant |
| `INVALID_OOO_WINDOW` | 422 | `ooo_until < ooo_from`, or an incomplete future window |
| `IDEMPOTENCY_KEY_REUSE` | 422 | Idempotency-Key replayed with a different body (rev 0.66) |
| `UNKNOWN_MODEL` | 422 | `preferred_model` not in allow-list |
| `INVALID_CHANNEL` | 422 | notification channel not in `{email,push,slack,teams}` |
| `INVALID_URGENCY_THRESHOLD` | 422 | urgency threshold not in ENUM values (§4.1) |
| `INVALID_CONTENT_TYPE` | 422 | signature upload with unsupported MIME type |
| `INVALID_TIMEZONE` / `INVALID_LOCALE` / `INVALID_VERSION` | 422 | **defined but never returned by the HTTP API** (registered in `problem_types.go`). Timezone/locale failures come back as `VALIDATION_FAILED` — `422` from the service rules, or `400` from the binding length rules (e.g. `locale:""`); the handler checks run before the service's own `ErrInvalidTimezone`/`ErrInvalidLocale`. `ErrInvalidVersion` is never produced: a bad `expected_version` is `400 VALIDATION_FAILED` (binding `min=1`) and a stale one is `409 VERSION_CONFLICT`. |
| `RATE_LIMITED` | 429 | signature-presign abuse; also `POST /users:batch` (§10) |
| `DEPENDENCY_UNAVAILABLE` | 503 | Postgres/S3/Valkey down. For Postgres this covers SQLSTATE classes 08/53/57/58, `55P03`, a closed pool, and (rev 0.74) a refused/unreachable connection (`*net.OpError` inside pgx's `ConnectError`, `postgres/db.go` `isNetworkError`). **Known limitation:** the first requests after an outage that reuse stale pooled connections (up to the pool size per pod — `PG_MAX_CONNS` 10 locally, 15 in Helm — because pgx skips the liveness ping for connections idle ≤ 1 s) get pgx's `conn closed` error, which carries no SQLSTATE or network type, and still return `500 INTERNAL_ERROR` until platform-pgcommon classifies it (tracked, cross-service). |
| `INTERNAL_ERROR` | 500 | unclassified error — no `detail` disclosed to client |

**Migration note (rev 0.71):** error codes were previously lowercase snake_case strings (e.g. `user_not_found`). They are now UPPER_SNAKE_CASE `errorCode` fields in an RFC 9457 `application/problem+json` body. Consumers that branched on old string values must be updated. The platform type URI base is `https://errors.company.com/user-profile/{name}`.

---

*End of document. This LLD refines IAM HLD v1.39 §5.5 and is the input to implementation of the `iam-user-profile` service. The §7.4 schema items (A1–A5) are incorporated into HLD v1.39; any remaining discrepancies are tracked in §16.*

