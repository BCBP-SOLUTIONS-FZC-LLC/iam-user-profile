# Changelog

All notable changes to `iam-user-profile` are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

---

## [Unreleased]

### Changed (2026-12-15 — Go 1.26.12 → 1.27.5; platform lib upgrades; OWASP dependency scan)

- **Go 1.26.12 → 1.27.5** (`go.mod`, `Dockerfile`, `Makefile`): adopts the latest Go 1.27.x patch. `Dockerfile` builder image updated from `golang:1.26.12-alpine` to `golang:1.27.5-alpine`; base-image digests re-pinned. `Makefile`'s `pin-base-images` target updated to reference the new image tag.
- **`platform-gincommon/v2` v2.9.0 → v2.10.2** (additive; backward-compatible).
- **`platform-events/v2` v2.4.0 → v2.5.0** (additive; backward-compatible).
- **`platform-pgcommon/v2` v2.2.0 → v2.2.1** (patch; backward-compatible).
- **OWASP Dependency-Check added to CI pipeline** (`validate-dependencies.yml`, `.github/scripts/dependency-check.sh`, `config/dependency-check-suppressions.xml`): second-opinion vulnerability scan (CVSS >= 7.0 blocks) alongside the existing govulncheck (`validate-quality.yml`) and Trivy (`ci.yml`). Uses the same DC 12.1.3 binary and NVD-API-key-required approach as platform-gincommon and commercial-billing. Requires the `NVD_API_KEY` secret. Runs in parallel with `validate-test`, `validate-quality`, and `build-image`; gates `pr-summary` and the GHCR push.

### Fixed (2026-12-15 — notification-api integration gaps: docs + e2e tests)

- **README: `POST /internal/users:notification-context` added to internal endpoints table (Gap 1).** The endpoint was described in the introductory paragraph of the Internal section but absent from the route table. Row added with the full batch request/response contract.
- **README: response schema documented (Gap 3).** New schema block below the table clarifies: `email` is always present in the JSON object — `null` (not absent/omitted) when the user has no primary address, is soft-deleted, or holds a provisional placeholder; `email_verified` mirrors `email != null`; `preferences` is always an array (empty `[]` when no rows exist or the user is deleted); soft-deleted users are returned with `"status": "deleted"`, `"email": null`, `"preferences": []`.
- **NetworkPolicy: `notification-api` admission was already in place (Gap 2 closed in #84).** No change required; gap confirmed closed.
- **LLD: "single-user form" language corrected.** Endpoint #20 in the route table previously described `notification-api` as using a "single-user form" — the endpoint is batch-only (`user_ids` array, 1–100); `notification-api` passes one user ID per call but via the same batch endpoint. Corrected in LLD and CHANGELOG.
- **e2e tests: three acceptance tests added (`test/e2e/notification_context_test.go`).** Cover the notification-system principal happy path (provisioned user with email → full response body verification), unknown-IDs-omitted contract, and email-null-for-deleted-user (soft-delete → `status=deleted`, `email=null`, `preferences=[]`). All three run against a real Postgres container.
- **e2e router: `NotificationContextHandler` wired into `TestE2E_All18APIs_1By1_WithSQSVerification`.** The handler was nil in the existing e2e setup — a nil method value is safe at route-registration time but would panic at request time. Fixed.
- **Trivy: expired suppression entries renewed.** `DLA-4845-1`, `DLA-4854-1`, `DLA-4867-1` (certs-stage Debian packages), and `GO-2026-5932` (`x/crypto` openpgp advisory) expired 2026-12-15; re-checked upstream — distroless still does not ship the fixed versions. Expiry extended to 2027-03-15. Base images re-pinned with `make pin-base-images`.

### Changed (2026-12-11 — Go 1.26.11 → 1.26.12; fix 3 reachable net/http CVEs)

- **Go 1.26.11 → 1.26.12** (`go.mod`, `Dockerfile`, `.docker-digests`): fixes three reachable `net/http` standard-library vulnerabilities (GO-2026-7049 — HTTPS proxy HTTP/2 connection pooled under wrong authority; GO-2026-7051 — excessive CPU in IDNA processing; and a third `net/http` advisory). All three had reachable call sites via `internal/adapter/outbound/s3/object_store.go`. `govulncheck` and Trivy CI gates blocked the previous patch. No API, schema, event, or behaviour change.

### Changed (2026-12-10 — tender-departure and notification-api admitted to notification-context, LLD rev 0.78)

- **Helm: `tender-departure` (namespace `tender-app`) admitted to `POST /api/v1/internal/users:notification-context`.** The departure-export notify flow in Tender Service resolves the Tenant Owner's email via this endpoint (I-22, §16.4, §19.6). NetworkPolicy ingress rule added for pod `app.kubernetes.io/name: tender-departure`, mirroring the existing `tender-service` pattern on the same namespace and route.
- **Comment-only: `notification-api` documented as a third `notification-system` caller** in `pkg/requestctx/principals.go` and `internal/adapter/inbound/http/middleware.go`. Network admission for notification-api was already present in `networkPolicy.internalCallers` (NA-OQ-1 resolved prior release; `notification-api` calls this batch endpoint with one user ID per call for the U-9 email suppression check); these comments align the Go source with that fact. No behaviour change.

### Changed (2026-12-05 — `notification-system` principal, LLD rev 0.77)

- Notification presents its own **`notification-system`** principal instead of `iam-system` (least privilege and attribution; Notification's request, reply §5). `x-user-id` / `x-tenant-roles: notification-system`; the GUC bridge maps the id to `00000000-0000-0000-0000-0000000000e1`. `notificationSystemAllowedRoutes` (`middleware.go`) limits it to `POST /api/v1/internal/users:notification-context`; every other route, internal or user-facing, answers `403` (also when it adds `iam-system` or `tenant_admin`). `iam-system` keeps access to the whole internal group; `llm-system` stays refused on the notification route. New: `requestctx.NotificationSystemPrincipal`, `NotificationSystemUUID`, `IsNotificationSystem()`, `RejectNotificationSystemPrincipal()`.

### Added (2026-12-05 — Notification hand-off: C-UP-2, C-UP-1, C-IAM-2)

- `POST /api/v1/internal/users:notification-context` (C-UP-2): batch read for `notification-router` / `notification-dispatcher` — per user `email` (primary or null), `email_verified`, `display_name`, `locale`, `status`, active notification preferences; unknown IDs omitted; max 100 IDs; tenant-checked against `x-tenant-id`; `notification-system` (or `iam-system`); not on `llmSystemAllowedRoutes`. Helm `networkPolicy.internalCallers` admits the two callers from namespace `notification`. `email_verified` is true exactly when `email` is non-null (`user_emails.verified_at` exists; `chk_primary_must_be_verified` guarantees primaries are verified).
- `UserProvisioned` gains optional `tenant_id` and `invited_by`; `UserUpdated` gains optional `previous_email` (only when `email` is in `changed_fields`). `POST /internal/users` accepts optional `invited_by`. Schemas stay open and additive. AsyncAPI records the `user-notification-q` fan-out row (`UserProvisioned`, `UserUpdated`, `UserStatusChanged`, `UserDeleted`).

### Changed (2026-12-05)

- Notification channel vocabulary is now `email`, `push`, `slack`, `teams` (C-UP-1). `sms` and `in_app` are rejected with 422 `invalid_channel`. Migration `000003` strips stored `sms`/`in_app` values (a row left empty becomes muted) and replaces the documenting `notification_channel` enum; it is one-way for the data.

### Changed (2026-12-05 — platform library upgrade to latest + PostgreSQL 19)

- **PostgreSQL 17 → 19 (`postgres:19-alpine`):** `docker-compose.yml` image tag updated; volume mount path changed from `/var/lib/postgresql/data` to `/var/lib/postgresql` (required by PostgreSQL 18+ official images); all five testcontainer sites (`test/postgres/migrate_test.go`, `test/postgres/outbox_pgbouncer_test.go`, `test/postgres/rls_test.go`, `test/fixtures/db.go`, `test/e2e/startup_empty_queue_test.go`) updated to match; README prerequisites table and consumer example snippet updated. Run `make docker-reset` to wipe the old data volume before starting with the new image. No schema change — PostgreSQL 19 is fully backward-compatible with the existing migrations.

- **`platform-gincommon/v2` v2.3.0 → v2.9.0** (additive): security fix (OTel 1.47.0, GO-2026-6974/6975); `FieldError.Code` on validation field errors (closes the gap documented in v2.3.0 — `internal/adapter/inbound/http/validation.go` can now populate per-field codes without a local workaround); `StrictShouldBindJSON` for rejecting unknown fields per field with individual error entries; `SpanRefFromContext(ctx) (SpanRef, bool)` returns the active span's W3C hex trace + span IDs without requiring callers to import `go.opentelemetry.io/otel/trace`; `PushMetrics(ctx, PushConfig)` for Pushgateway push from short-lived jobs; `StartSpan`/`SpanRef`/`WithSpanAttribute` for consumer/producer spans; `problem.SwaggerDefinitions()` for Swagger 2.0 schema; `commercial` and `llm` domain values added to registry (non-breaking for this service). JSON validation field-name ordering fix (`validationErrors[*].field` now uses the JSON tag regardless of test-init order).

- **`platform-pgcommon/v2` v2.0.2 → v2.2.0** (additive): security fix (go1.26.11, CVE-2026-97054); `IsInsufficientPrivilege(err)` / `IsRLSViolation(err)` (SQLSTATE 42501 — distinguish RLS policy violation from missing GRANT); `IsConnectError(err)` / `IsUnavailable(err)` (connect failure + SQLSTATE classes 08/53/57/58, pool-closed, `net.Error`); `MigrationDSNFromEnvStrict()` (never falls back to app DSN); `ConfigFromEnvWith(EnvKeys{…})` for a named second pool.

- **`platform-events/v2` v2.2.1 → v2.4.0** (additive): security fix (OTel 1.47.0, GO-2026-6974); `NewSQSBatchConsumer` — hands a whole receive batch to one handler call, settles per-item, supports `BatchAck/BatchRetry/BatchDeadLetter`; `inbox.Store.ProcessBatch` — claims every ID in one statement for exactly-once Postgres writes across a poll; `GlueCodec` (encoder, symmetric with the existing decoder) — encodes JSON payloads in the Glue wire format at construction time, fail-fast on unregistered schema; `SentTimestamp` on `SourceMessage` — message age for lag / drained signals; `WithPollObserver` — callback after every receive (empty polls = "queue drained" signal); `QueueInspector.Stats/Health` — approximate queue depth + readiness probe without a custom SQS call; `platform_outbox_oldest_pending_age_seconds` registry entry (renamed from `platform_outbox_oldest_pending_age`; both emitted until sunset 2026-12-15).

### Changed (2026-12-05 — common library compliance: eliminate remaining direct otel/trace and prometheus/push imports)

- **`internal/core/service/logging.go`** — replaced `trace.SpanFromContext(ctx).SpanContext().TraceID()` (direct `go.opentelemetry.io/otel/trace` import) with `gincommon.SpanRefFromContext(ctx)` (platform-gincommon v2.9.0). The `trace_id` enrichment on every structured log line is preserved; the direct OTel import is removed. All logs, metrics, and traces now pass exclusively through `platform-gincommon`.

- **`internal/adapter/outbound/eventbus/publisher.go`** — `traceEnvelopeOpts` replaced `trace.SpanFromContext(ctx).SpanContext()` with `gincommon.SpanRefFromContext(ctx)`. The trace and correlation IDs written to outbound event envelope headers are unchanged (`events.WithTraceID(ref.TraceID)` / `events.WithCorrelationID(ref.SpanID)`); only the OTel import is gone.

- **`cmd/reconciler/main.go`** — `pushMetrics` replaced the hand-rolled `prometheus/push` Pushgateway call (`push.New(url, job).Grouping(…).Gatherer(gincommon.MetricsGatherer()).PushContext(ctx)`) with `gincommon.PushMetrics(ctx, gincommon.PushConfig{…})`. Behaviour is identical: empty `PROMETHEUS_PUSHGATEWAY_URL` is a no-op, grouping label `cronjob=signature-erasure` is preserved, timeout is 10 s. The `prometheus/push` import is removed; the `prometheus/client_golang` package is now a pure indirect dependency.

### Fixed (2026-12-01 — llm-retrieval-generation network admission corrected)

- **`networkPolicy.internalCallers` placeholder corrected: `app.kubernetes.io/name: rag-generation` in namespace `ai` → `app.kubernetes.io/name: llm-retrieval-generation` in namespace `tender-app`.** The old names were never valid — the LLM API pods run in `tender-app` as `llm-retrieval-generation` (IAM-1 2026-12-01). Without this fix, the LLM API's calls to `GET /api/v1/internal/users/:id/llm-context` would have been dropped at L4. No code, schema, event or metric change.

### Added

- **`deleted` flag on `GET /api/v1/internal/users/:id/llm-context`:** boolean, `true` when the user is GDPR soft-deleted (the scrubbed row is still returned with `display_name: "Deleted user"`). Lets the RAG client skip layer 3 without matching on the placeholder text. Additive; missing/other-tenant users keep returning `200` with defaults and `deleted: false`. Cached projections written before this release lack the flag (read as `false`) until the 300 s TTL expires. Swagger regenerated.
- **LLM Workers admitted to `GET /api/v1/internal/users/:id/llm-context` and nothing else (LLD rev 0.76):** the `llm-workers` Temporal workers call it as the `llm-system` principal (`x-user-id: llm-system`, `x-tenant-roles: llm-system`, `x-tenant-id: <target tenant>`). The GUC bridge maps `llm-system` to the sentinel `00000000-0000-0000-0000-0000000000d1` (`requestctx.LLMSystemUUID`); the internal group's new `RequireInternalCaller` admits it only on `llmSystemAllowedRoutes` (llm-context) and `iam-system` everywhere as before; `RejectLLMSystemPrincipal` returns `403` for it on the `/users` routes and `/users:batch`. Recognised by user id or role, so extra roles (`iam-system`, `tenant_admin`) never widen it. The subject stays the path `:id`; the response shape is unchanged. Helm: new `llmWorkersCaller` NetworkPolicy peer (namespace `llm-workers` AND pod label `app.kubernetes.io/name: llm-workers`, API port; off in the base `values.yaml`, on in the new `deploy/helm/values-{dev,staging,prod}.yaml`, as in Org & Membership and Tender ACL; the render fails on an empty selector). The chart has no Istio AuthorizationPolicy, so the app-layer allow-list is what limits the workers to that route. Swagger: llm-context description, `403` text and a `503` response.

### Removed

- **`delegate_id` alias and `DelegationEnded` fallback:** iam-delegation main (`7034688`, #37) now sends only `delegate_user_id`, so the temporary alias is gone. `PUT /users/:id/availability` and `PUT /internal/users/:id/availability` reject body key `delegate_id` as an unknown field (`400 VALIDATION_FAILED`); `DELETE /internal/users/:id/availability/delegate` reads only `?delegate_user_id=` (`?delegate_id=` is ignored → unconditional clear); the `DelegationEnded` consumer reads only `delegate_user_id` (no fallback, no conflict warning). Unchanged: without `delegate_user_id` the clear is unconditional; a non-UUID `delegate_user_id` is `400 INVALID_ID` / dead-lettered (`consumed_schema_violation`). Swagger regenerated.

### Fixed

- **Helm: Tender Service NetworkPolicy namespace confirmed (`tender-app`):** the `internalCallers` entry for `tender-service` (GET `/internal/users/:id/signature`, HLD §12.8 step 4) now hardcodes `namespaceSelector: kubernetes.io/metadata.name: tender-app`, replacing the placeholder `workflow` value that would have blocked inbound requests on first deploy. The stale "Tender / Approver workflow" placeholder comment is removed (the active entry in `internalCallers` supersedes it). Namespace confirmed via IAM-1 / Tender Service reply 2026-11-27.

- **Helm chart did not render:** the `rag-generation` and `tender-service` `networkPolicy.internalCallers` entries added in #73 were indented as siblings of `internalCallers`, which made `values.yaml` invalid YAML (`helm lint`: "did not find expected key"); every `helm template`/`helm upgrade` failed. They are now items of `internalCallers`.
- **iam-delegation contract (delegate pointer):** `DELETE /internal/users/:id/availability/delegate` takes `?delegate_user_id=` (primary) and accepts `?delegate_id=` again as a deprecated alias — the name iam-delegation still sends; #73 had silently renamed it, making every clear unconditional. The clear is conditional on a matching delegate (mismatch → `204`, no write, no event); neither name → unconditional clear. `PUT /users/:id/availability` and `PUT /internal/users/:id/availability` accept body key `delegate_id` as a deprecated alias of `delegate_user_id` (it was rejected with 400). Both aliases stay until iam-delegation sends `delegate_user_id`. Both names with different values → `400 VALIDATION_FAILED`.
- **First-login 404 under concurrent first loads:** a request that loses the `provision:lock` race now re-reads the user up to 5 times, 100 ms apart (at most 400 ms, only on that path), instead of a single immediate read that ran before the winner committed — live, 38 of 50 concurrent first GETs returned 404 before, 0 after. Still `404` if the row never appears or the request is cancelled. A failed lock release is now logged instead of ignored.
- **Database down returned 500 instead of 503:** a refused/unreachable Postgres or PgBouncer connection (pgx `ConnectError` wrapping `*net.OpError`, no SQLSTATE) is now classified as unavailable → `503 DEPENDENCY_UNAVAILABLE`. **Known limitation:** the first requests after an outage that reuse stale pooled connections (up to the pool size per pod — `PG_MAX_CONNS` 10 locally, 15 in Helm — because pgx skips the liveness ping for connections idle ≤ 1 s) get pgx's `conn closed` error, which carries no SQLSTATE or network type, and still return `500 INTERNAL_ERROR` until platform-pgcommon classifies it (tracked, cross-service).

### Changed

- **`floci-ui` v0.5.0 → v0.9.0 (local dev):** `docker-compose.yml` and the README prerequisites table now reference `floci/floci-ui:0.9.0`. No impact on production; the UI console for the local floci stack only.

- **`delegate_user_id` everywhere:** migration `000002_rename_delegate_user_id` renames `user_availability.delegate_id` to `delegate_user_id` (`idx_user_avail_delegate` keeps its name and follows the column; down migration reverses it), and the Go names are now `DelegateUserID`. The `DelegationEnded` consumer reads `delegate_user_id` and falls back to `delegate_id` (the name iam-delegation still sends); if both differ, `delegate_user_id` wins with a warning; with neither, the clear stays unconditional. The `up:user` Valkey cache keeps the JSON key `DelegateID` for `domain.Availability` on purpose, so entries written before and after the rename stay readable during a rolling deploy. Wire names are unchanged (`delegate_user_id`, plus the deprecated `delegate_id` aliases).

### Documentation

- **LLD rev 0.74 / README aligned with the code:** two-layer validation (binding `400` / service rules `422`, both `VALIDATION_FAILED`); `INVALID_TIMEZONE`, `INVALID_LOCALE` and `INVALID_VERSION` marked as defined but never returned by the HTTP API (e.g. `locale:""` is `400 VALIDATION_FAILED`); the §17 example and README validation body now show the real RFC 9457 shape; 503 scope and its stale-pooled-connection limitation (up to pool size per pod); hard-coded 180-day OOO cap; empty internal `status` = not provided; override flags set implicitly only for federated users; first-login re-read retry; `delegate_user_id` / `delegate_id` names. Swagger: `delegate_user_id` is the primary DELETE query name; `PATCH /users/:id` 400/409/422 descriptions name the real error codes.

### Security

- **`.trivyignore` housekeeping (2026-12-01):** `DLA-4854-1` suppression extended to `exp:2026-12-15` (distroless still ships tzdata 2026b; `DLA-4867-1` with the same expiry was already present). `CVE-2026-78661` and `CVE-2026-97045` (`golang.org/x/net` HTML-rendering findings) removed — the Go binaries embed `x/net v0.62.0` and Trivy confirms 0 reachable vulnerabilities in both binaries; the suppressions are no longer needed.

- **Go 1.26.10 → 1.26.11** — fixes GO-2026-6859 / CVE-2026-97054 (`net/http`), flagged by `govulncheck` and the Trivy image scan on `main`. `go.mod` → `go 1.26.11`; the digest-pinned Go builder image and docs bumped to match.

### Changed — production-readiness hardening round 2 (2026-11-04, LLD rev 0.73)

- **platform-events v2.2.1 → v2.3.0, platform-gincommon → v2.6.0** (governance decision PA-D34): the outbox oldest-pending-age gauge is now `platform_outbox_oldest_pending_age_seconds`. v2.3.0 emits it alongside the deprecated `platform_outbox_oldest_pending_age` (same value) until the sunset (not before 2026-12-15); gincommon v2.6.0's registry has the new entry and flags the old name as deprecated. `docs/observability/metric-registry.md` regenerated (`make metrics-inventory`).

**Platform library wiring audited and completed:**

- **All logs/metrics/traces → `platform-gincommon/v2` exclusively.** Confirmed: `otel.Tracer()` (global OTEL tracer) replaced by `gincommon.NewTracer()` in `internal/adapter/outbound/eventbus/codec.go` and `internal/adapter/outbound/s3/object_store.go`; all metric variable types changed from `*prometheus.CounterVec`/`prometheus.Gauge` to `*gincommon.CounterVec`/`gincommon.Gauge` in `metrics/business.go`. No production code now accesses the global OTEL `TracerProvider` or constructs bare `prometheus.*Vec` types.
- **All DB connections/config/operations → `platform-pgcommon/v2` exclusively.** `pgx/v5` removed from `internal/core/port/tx_runner.go` (architecture violation — `port` may not import vendor packages other than those transitively allowed). All repository files now use `pgcommon.Tx`, `pgcommon.TxOptions`, `pgcommon.ErrNoRows` (type aliases added in pgcommon v2.0.2) instead of importing `pgx/v5` directly.
- **All events/outbox/dedup → `platform-events/v2` exclusively.** Full audit confirmed: no raw SNS publishes, no raw SQS polling, no manual `INSERT INTO processed_events`, no raw `DELETE FROM outbox_events` anywhere in production code.
- **`pkg/txcontext` — new package** (`pkg/txcontext/txcontext.go`): carries the active `pgcommon.Tx` in context via `WithTx`/`TxFromContext`. Replaces `port.WithTx`/`port.TxFromContext` (which required a `pgx/v5` import in the core layer). Both the postgres adapter (transaction creator) and the eventbus adapter (outbox enqueuer) import `pkg/txcontext` to coordinate without depending on each other — `adapters_outbound` components may not depend on each other per `go-arch-lint`. `txcontext` added to both `adapters_outbound` and `adapters_inbound` allowlists in `.go-arch-lint.yml`.

**Security and input validation:**

- **`bindJSONStrict` applied to `PresignSignature` and `ConfirmSignature`** (`internal/adapter/inbound/http/signature_handler.go` lines 85, 156): these two endpoints were using `c.ShouldBindJSON` while every other write endpoint used `bindJSONStrict`. Unknown fields in the request body now return 400. Owner-only design intent (presign/confirm restricted to self, delete allowed for admins) explicitly documented in code comments.
- **`CACHE_TTL_SECONDS` validated at startup** (`cmd/server/main.go`): value must be an integer 60–3600; values outside this range or non-integer strings now panic at startup with a clear message, matching the pattern already used by `S3_PRESIGN_EXPIRY_SECONDS`. Extracted into `validateCacheTTL()` function so `cmd/server/env_test.go` can test it.
- **`AWS_REGION` format validated at startup**: values that don't start with a known AWS geo prefix (`us-`, `eu-`, `ap-`, `ca-`, `sa-`, `af-`, `me-`, `il-`, `mx-`) now panic at startup.
- **Duration env vars log warnings on parse failure** (previously silent): `PROCESSED_EVENTS_TTL_DAYS`, `OUTBOX_RETENTION_DAYS`, `SQS_DRAIN_TIMEOUT`, `RAG_MODELS_CACHE_TTL` now log `Warn` with the bad value when they can't be parsed instead of silently using the default.

**Reliability:**

- **Consumer shutdown outer timeout** (`cmd/server/main.go`): `consumersStopped.Wait()` now wrapped in a `select` with a `time.After` guard keyed on `SQS_DRAIN_TIMEOUT` (default 10 s) so a deadlocked handler cannot block pod shutdown indefinitely until Kubernetes force-kills.
- **LLM context nil credentials** (`internal/core/service/llm_context_service.go`): `user.Credentials == nil` now defaults to `map[string]string{}` before constructing the LLM context, ensuring the JSON response serialises `credentials` as `{}` not `null`. Downstream LLM services expect a JSON object.
- **`FieldError.Code` platform gap documented** (`internal/adapter/inbound/http/validation.go`): the service generates precise machine-readable codes (`"required"`, `"too_long"`, `"invalid_format"`, etc.) on every validation error, but `problem.FieldError` in platform-gincommon (all versions up to v2.3.0) only has `{Field, Message}` — no `Code` field. Comment added with platform feature request tracking note.
- **Rate limiting strategy documented** (`internal/adapter/inbound/http/router.go`): comment at the middleware registration point explains the two-tier strategy (application-level limits on batch + presign; Envoy Gateway `BackendTrafficPolicy` for all other endpoints).

**Dependencies updated:**

- `platform-gincommon/v2` v2.1.0 → **v2.3.0** (additive; `pkg/txcontext` now uses its `Tx`/`TxOptions`/`ErrNoRows` type aliases added in v2.0.2; metric registry regenerated to reference v2.3.0)
- `jackc/pgx/v5` v5.11.0 → **v5.12.0**
- `aws-sdk-go-v2` v1.47.3 → v1.47.5 (and all 16 AWS sub-packages in lock-step)
- `go-playground/validator/v10` v10.30.5 → v10.30.6
- `aws/smithy-go` v1.28.5 → v1.28.8
- `govulncheck`: **0 vulnerabilities** in production packages; 1 unreachable in a required module (pre-existing suppression)

**Tests added (9 new tests):**

- `TestPresignSignature_UnknownField_Returns400` — verifies `bindJSONStrict` parity with `ConfirmSignature`
- `TestCacheTTLSeconds_TooLow/TooHigh/NotANumber_Panics`, `_AtLowerBound/AtUpperBound/Unset_DoesNotPanic` (5 tests) — `CACHE_TTL_SECONDS` bounds
- `TestValidateRequiredEnv_InvalidAWSRegion_Panics`, `_ValidRegion_DoesNotPanic` — `AWS_REGION` format
- `TestGetLLMContext_NilCredentials_SerializesToEmptyObject` — nil credentials → `{}` in JSON
- `TestUserRepository_Update_ConcurrentVersionConflict` ← **integration, real Postgres**: two goroutines race with the same `record_version`; exactly one wins, one gets `ErrVersionConflict` — previously only unit-mocked
- `TestAvailabilityRepository_ResetExpiredOOO_OutboxRowWrittenExactlyOnce` ← **integration, real Postgres**: OOO sweep writes exactly one outbox row per expired user; second call produces zero additional rows
- `TestInboxHandler_HandlerError_DoesNotMarkProcessed` ← **integration, real Postgres**: handler error does NOT write to `processed_events`; subsequent valid redelivery is not silently skipped

**Documentation:**

- LLD updated to rev 0.73 (library versions, `pgx.Tx`/`pgx.TxOptions` in code examples → `pgcommon.Tx`/`pgcommon.TxOptions`, `CACHE_TTL_SECONDS` and `AWS_REGION` env table notes)
- README, ARCHITECTURE, `.claude/` files updated: `pkg/txcontext` added to directory tree and arch-lint component list; stale `port.TxFromContext`/`pgx.Tx` references corrected; version numbers bumped
- `docs/observability/metric-registry.md` regenerated (references platform-gincommon v2.3.0)

### Security — CVE-2026-78661 / CVE-2026-97045 (golang.org/x/net, 2026-10-28)

- **`golang.org/x/net` v0.61.0 → v0.62.0** (indirect dependency): fixes two HTML-rendering vulnerabilities in `x/net/html`. This service is a JSON REST API and never calls `x/net/html`; `govulncheck` confirms 0 reachable call sites. Both CVEs suppressed in `.trivyignore` (exp: 2026-11-30) as a CI gate fallback until the rebuilt image propagates through the Trivy scan.

### Fixed — ValidateEmail RFC gap coverage (2026-10-28)

Three validation gaps in `ValidateEmail` (`internal/core/service/validator.go`) that `net/mail.ParseAddress` does not cover:

- **RFC 5321 §4.5.3 — local part ≤ 64 chars** (`localPartMaxLen = 64`): a 65-char local part now returns `invalid_format`. The existing `TestEmail_ExactlyMaxLen` test was reconstructed to build a valid 254-char email that satisfies both the 254-char envelope and the 64-char local-part limits (previous construction used a 242-char local part, which now correctly fails).
- **RFC 5322 — no consecutive dots in local part**: `a..b@example.com` returns `invalid_format`.
- **RFC 5322 — no leading or trailing dot in local part**: `.user@example.com` and `user.@example.com` return `invalid_format`.

Four new tests added (`TestEmail_LocalPartTooLong`, `TestEmail_LocalPartExactlyMaxLen`, `TestEmail_ConsecutiveDots`, `TestEmail_LeadingTrailingDot`). No API, database, or event-schema change. No new dependency — stdlib only (`strings`).

**Normalisation note:** this service validates but never normalises email. The upstream BFF must apply `strings.ToLower(strings.TrimSpace(email))` before forwarding to Keycloak/Event Consumer, or UPS will reject mixed-case addresses with `not_lowercase`.

Docs updated: `README.md` field-rules table, `ARCHITECTURE.md` sequence-diagram note, `docs/lld/iam-lld-user-profile.md` §5.1, `api/asyncapi.yaml` email field descriptions, `internal/adapter/inbound/http/internal_handler.go` Swagger annotations (`make swag` regenerated), `.claude/key-files.md` validator entry.

### Changed — platform-events/v2 v2.2.1 (2026-10-22)

- **`platform-events/v2` v2.1.0 → v2.2.1**: handler-initiated dead-letters are settled once — after a successful `SendToDLQ` (handler ctx) the consumer deletes the message whatever the handler returns; a nil return after a *failed* `SendToDLQ` now leaves the message visible for retry (`platform_messages_failed_total{reason="dead_letter_error"}`) instead of deleting it; a message forwarded to the DLQ whose `DeleteMessage` fails is retried 3× and, if still undeleted, its redelivery to the same replica is deleted (12 h memory) instead of being forwarded again. v2.2.1 is the same code released with the go1.26.10 toolchain. Reviewed `rejectPermanent` (consumer/dedup.go): it forwards with the handler's ctx and returns an error when `SendToDLQ` fails (`TestRejectPermanent_DLQSendFails_ReturnsError` still holds under the new `mock.Consumer.Inject` semantics). No code change.

### Changed — deploy: platform namespace names gateway / observability (2026-10-22)

- Helm NetworkPolicy ingress selector `envoy-gateway-system` → `gateway` (Envoy Gateway data plane) and metrics-ingress selector `monitoring` → `observability` (Prometheus), matching the platform namespace list (AWS dev environment HLD). `deploy/monitoring/prometheus-adapter-rule.yaml` namespace → `observability`.

### Fixed — Helm SecurityPolicy merges with the Gateway policy (2026-10-22)

- **Helm: the route SecurityPolicy now merges with the Gateway-level policy**
  (`ingress.securityPolicy.mergeType`, default `StrategicMerge`, rendered into
  the SecurityPolicy spec only when non-empty). Without `mergeType`, Envoy
  Gateway applies only the most specific SecurityPolicy, so enabling this
  chart's HTTPRoute policy REPLACED the Gateway's on these routes — dropping
  its JWT validation and ext_authz (AuthZ Enrichment, which sets the trusted
  identity headers; IAM HLD §11.1). `mergeType` requires Envoy Gateway ≥ v1.8;
  set `""` only on an older gateway, and there leave the policy disabled.
  Dormant by default (`securityPolicy.enabled: false`).

### Changed — RFC 9457 leftovers (2026-10-21, LLD rev 0.72)

- **Docs routes go through platform-gincommon.** `/swagger/*`, `/asyncapi` and
  `/asyncapi.yaml` are now registered behind `ObservabilityMiddlewares`; the
  prod bearer-token check answers `401 UNAUTHORIZED` and the token-less prod
  guard `404 NOT_FOUND`, both via `gincommon.AbortWithProblem`
  (`application/problem+json` with `traceId`). Previously legacy
  `{"code","message"}` JSON bodies outside every middleware.
- **Request timeout inside observability.** `gincommon.TimeoutMiddleware(30s)`
  (outermost) replaced by `gincommon.Config.RequestTimeout` (innermost), per the
  platform-gincommon v2 order — the timeout `503` problem is now recorded as
  `503` by metrics/logs/spans.
- **Swagger `ProblemDetails`** is an alias of `problem.Problem`; the hand-written
  `ProblemDetails`/`FieldValidationError` structs are removed; `docs/swagger/`
  regenerated.
- Tests assert `application/problem+json`, `errorCode`, `instance`, `traceId`
  and no legacy `error`/`code` keys on the docs 401/404, and a `413
  PAYLOAD_TOO_LARGE` problem on the body-size limit.
- Confirmed: no error body carries a legacy top-level `"error"` field.

### Security — runtime CA bundle (DLA-4845-1, 2026-10-21)

- Trivy failed the CI image on DLA-4845-1: distroless static-debian12
  (pinned digest already the latest upstream) ships ca-certificates
  20250419~deb12u1; deb12u2 removes the distrusted Comodo "AAA Certificate
  Services" and "emSign ECC Root CA - G3" roots.
- **Changes:**
  - A new digest-pinned `debian:bookworm-slim` `certs` stage installs
    deb12u2; its bundle replaces distroless's
    `/etc/ssl/certs/ca-certificates.crt` (verified in the built image:
    148 certs, both roots absent). The Alpine builder's bundle is not used —
    it still carries the emSign root.
  - `.trivyignore` gains `DLA-4845-1 exp:2026-11-21` (Trivy still reads
    distroless's dpkg metadata).
  - `.docker-digests` and `make pin-base-images` cover the new stage.
  - Remove all of these once distroless ships deb12u2. Same fix as
    iam-org-membership `9bc235e`.

### Changed — platform-gincommon/v2 v2.1.0 (2026-10-21)

- `platform-gincommon/v2` v2.0.0 → **v2.1.0** — additive release (RFC 9457
  extension members); no new dependencies, no code change, and the new
  extension API is not adopted. The Platform Observability Registry is
  unchanged for this service (`make metrics-inventory` only moves the
  version line in `docs/observability/metric-registry.md`).
- Version mentions updated: README, `.claude/CLAUDE.md`, LLD §3 `require`
  block, `docs/observability/README.md` and the VERSIONING compatibility
  matrix (the last two still named v1.6.0).

### Security — Go 1.26.10 (GO-2026-6809, 2026-10-21)

- `govulncheck` (CI `vuln-check`) reports GO-2026-6809 (CVE-2026-111943,
  HIGH) in `crypto/x509@go1.26.9` as reachable from this service's code;
  Trivy flags the same CVE in the built binaries. Fixed in Go 1.26.10.
- **Changes:**
  - `go.mod` now requires `go 1.26.10`, which CI's `setup-go` reads via
    `go-version-file`.
  - The Dockerfile builder image is `golang:1.26.10-alpine`, pinned by digest
    (`sha256:9ce231b2…f7ca`, index digest verified with
    `docker buildx imagetools inspect`) and matched in `.docker-digests`.
  - The `pin-base-images` target and the digest-check example in
    `validate-quality.yml` are updated.
  - Version mentions in the docs and the VERSIONING compatibility matrix are
    updated.
- No dependency changes (`go mod tidy` is a no-op). `make vuln-check`: no
  reachable vulnerabilities.

### Changed — platform-gincommon v1 → v2 migration and RFC 9457 Problem Details adoption (2026-10-17)

**Platform library upgrade:**

- `platform-gincommon` v1.6.0 (`github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon`) →
  **`platform-gincommon/v2` v2.0.0** (`github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2`)
  — major version bump with new `/v2` module path. Import paths updated across all
  15 Go files that referenced the library.
- `platform-pgcommon/v2` v2.0.1 → **v2.0.2** — patch release; no API change.
- Indirect deps updated (no direct dep version changes): `golang.org/x/crypto`
  v0.57.0→v0.58.0, `x/net` v0.60.0→v0.61.0, `x/sys` v0.48.0→v0.49.0, `x/text`
  v0.42.0→v0.43.0, `x/tools` v0.49.0→v0.52.0, `x/arch` v0.30.0→v0.32.0, `x/mod`
  v0.41.0→v0.42.0, `x/sync` v0.23.0→v0.24.0; `go.opentelemetry.io/otel`
  exporters v1.46.0→v1.47.0; `otelhttp` v0.71.0→v0.72.0; `prometheus/common`
  v0.72.0→v0.72.1; `honnef.co/go/tools` v0.8.1→v0.8.2; other linting deps.
- `govulncheck` reports **0 vulnerabilities** in production packages
  (`./internal/... ./pkg/...`); 1 vulnerability exists in a required module that
  is not reachable from service code.

**RFC 9457 Problem Details adoption (`application/problem+json`):**

- **Removed** service-specific error types:
  - `ErrorResponse` and `ValidationError` structs (`dto.go`)
  - `newErrorResponse()`, `domainErrorStatus()`, `errorLogFields()` (`middleware.go`)
  - `NormalizeAuthErrors()` middleware and `bufferedWriter` (no longer needed — gincommon
    v2 always emits `errorCode` in its problem responses)
  - `safeBindErrMessage()`, `respondValidationErrors()` (`validation.go`)
- **Added** `internal/adapter/inbound/http/problem_types.go` — 34 domain-specific
  `problem.Type` values via `problem.MustType()`, a `domainErrorTypes` registry map,
  and `domainErrorToProblem()`. All domain errors now have a stable type URI and
  UPPER_SNAKE_CASE `errorCode`.
- **Added** `internal/adapter/inbound/http/swagger_problem.go` — `ProblemDetails`
  and `FieldValidationError` Swaggo documentation types (doc metadata only; all
  serialization owned by platform-gincommon).
- **Rewritten** `handleError(c, err)` — 3-path function: domain error → typed
  `problem.Error` via `domainErrorToProblem`, DB-availability error → 503
  `DEPENDENCY_UNAVAILABLE`, unhandled → 500 `INTERNAL_ERROR` (cause never
  disclosed to client). Logging delegated to `gincommon.AbortWithProblem`.
- **Added** package-level error helpers in `errors.go`:
  `abortWithDomainError(c, type, detail)`, `abortForbidden(c, detail)`,
  `abortBindingError(c, err)` — thin wrappers over `gincommon.AbortWithProblem`
  so handlers need no extra imports.
- **Added** `abortValidationErrors(c, errs)` in `validation.go` — converts
  `[]service.FieldError` to `problem.NewError(typeValidationFailed,…).WithFields(…)`
  (status 422, `errorCode: VALIDATION_FAILED`, `validationErrors[]` extension).
- Binding errors now classified by `gincommon.BindingError()` — field validation
  errors → 400 `VALIDATION_FAILED` with `validationErrors[]`; JSON parse errors →
  400 `BAD_REQUEST`; oversized body → 413 `PAYLOAD_TOO_LARGE`.
- `PropagateHeaders` call in README updated to `PropagateIdentityHeaders` (gincommon
  v2 changed `PropagateHeaders` to omit identity headers; use
  `PropagateIdentityHeaders` for trusted internal mesh calls).
- All `@Failure {object} ErrorResponse` Swaggo annotations replaced with
  `{object} ProblemDetails`; `make swag` regenerated all three Swagger artefacts
  (`docs/swagger/docs.go`, `.json`, `.yaml`).
- All error `errorCode` values are now UPPER_SNAKE_CASE (e.g. `USER_NOT_FOUND`,
  `VERSION_CONFLICT`). Consumers must update any switch/if statements that branched
  on the old lowercase codes (`user_not_found`, `version_conflict`, etc.).
- `NormalizeAuthErrors` middleware and `bufferedWriter` removed from router; the
  middleware chain is simplified to `ObservabilityMiddlewares` → `GUCBridgeMiddleware`
  → `RequireJSONContentType` → handlers.

**LLD update:**

- §16 B4 corrected: the earlier resolution wrongly stated that the RAG & Generation
  Service resolves `tenants.default_locale` via Org & Membership when building
  the system prompt. There is no tenant-level language input; correspondence language
  comes from the Tender document. `llm-context` returns only `users.locale` (the
  user's own locale). The §5.4 (13) code comment and prose were updated to match.

### Changed — Dependency updates (2026-10-15)

- `platform-pgcommon/v2` v2.0.0 → **v2.0.1** — patch release; no API change.
- `aws-sdk-go-v2` v1.47.1 → **v1.47.3** and all aws sub-packages updated in
  lock-step: `config` v1.33.9, `credentials` v1.20.9, `service/glue` v1.171.0,
  `service/s3` v1.114.3, `service/sns` v1.47.5, `service/sqs` v1.52.4,
  `smithy-go` v1.28.5.
- `prometheus/client_golang` v1.24.1 → **v1.25.0**.
- `govulncheck` reports **0 vulnerabilities** in production packages after updates.

### Fixed — delegation-cascade-q cutover complete (DLG-AL-GAP-003, 2026-10-15)

- `scripts/init-floci.sh` and `test/fixtures/floci_snssqs.go` updated: SNS
  filter on `delegation-cascade-q` is now `["UserStatusChanged"]` only,
  removing `UserUpdated` from the dual cutover-mode filter. Matches the
  already-updated `api/asyncapi.yaml` (DLG-UP-GAP-003) and iam-delegation's
  `sns_subscriptions.tf.example`.

### Fixed — SNS topic renamed iam-user-events → iam.user.events (UP-AL-GAP-006, 2026-10-15)

- Topic name `iam-user-events` was the only hyphen-separated outlier among all
  IAM services. Renamed to `iam.user.events` across all non-infra files:
  `api/asyncapi.yaml` (channel address — the critical functional fix),
  `.env-example`, `docker-compose.yml`, `scripts/init-floci.sh`,
  `test/fixtures/floci_snssqs.go`, `internal/adapter/inbound/http/asyncapi.go`,
  all Swagger artefacts, `scripts/patch-swagger-extensions.py`,
  `docs/architecture/mermaid/event-outbox-flow.mmd`, and all docs.
  Helm values and Terraform not changed (infra gap tracked separately).

### Fixed — AsyncAPI receiveAuthZEnrichment description (UP-AE-GAP-005, 2026-10-15)

- `api/asyncapi.yaml` `receiveAuthZEnrichment` `UserAvailabilityChanged`
  description corrected: AE does not store OOO/delegate state — it evicts the
  user's `ae:ctx` decision-cache entry; the next `Check()` rebuilds from I-8.

### Fixed — Glue schema jobs failing with "aws-region not supplied" before AWS is wired

- With the freeze-check fix (#60), "Register schemas → staging" got past the
  freeze check and failed at `configure-aws-credentials` with
  `Input required and not supplied: aws-region`. No `AWS_REGION` variable or
  AWS secrets exist for this repo yet, since nothing is deployed.
- As in iam-org-membership (`644957b`), these jobs are now gated on
  `vars.AWS_REGION != ''`:
  - registration (staging, production);
  - prune (staging, production);
  - the quarterly health review.

  They show as skipped until AWS is configured. Schema validation and the PR
  diff check still run on every PR.
- `AWS_REGION` must be a repository or organization variable, because a
  job-level `if` cannot see environment variables. The workflow header, the
  new "CI registration: turning it on" section in
  `docs/runbook-schema-registry.md`, and `.claude/operations.md` describe how
  to turn the jobs on. The runbook also no longer offers the read-only
  `admin_readonly` as a `SYSTEM_DATABASE_URL` role.

### Security — Go 1.26.9 and golang.org/x/net v0.60.0

- `govulncheck` (CI `vuln-check`) reports 9 standard-library vulnerabilities
  reachable from this service's code:
  - GO-2026-6607 to GO-2026-6617, in `net/http`, `net/textproto` and
    `crypto/tls`;
  - fixed in Go 1.26.9, and for the HTTP/2 ones also in `golang.org/x/net`
    v0.60.0.
- **Changes:**
  - `go.mod` now requires `go 1.26.9`, which CI's `setup-go` reads via
    `go-version-file`.
  - `golang.org/x/net` v0.59.0 → v0.60.0.
  - The Dockerfile builder image is `golang:1.26.9-alpine`, pinned by digest
    and matched in `.docker-digests`.
  - The `pin-base-images` target is updated.
  - Version mentions in the docs and the VERSIONING compatibility matrix are
    updated; the matrix also listed outdated library versions.

### Fixed — AsyncAPI spec: delegation-cascade-q filter target state (DLG-UP-GAP-003, 2026-10-08)

- **delegation-cascade-q SNS filter aligned to target state** — `api/asyncapi.yaml`
  was describing the `delegation-cascade-q` SNS subscription filter in a
  cutover/transition state (`EventType IN [UserUpdated, UserStatusChanged]`).
  DLG-AL-GAP-003 (Completed) already updated iam-delegation's Terraform to
  `EventType=["UserStatusChanged"]` only. Updated four places in the spec to
  reflect the deployed target state: `sqsDelegationCascade` server description,
  subscription summary table, `delegationCascadeQueue` channel description, and
  `delegationCascadeQueue` messages block (removed `UserUpdated` reference).

### Fixed — production-readiness hardening (2026-10-07)

- **Panic recovery** — Every background goroutine (`runOOOSweep`,
  `runMaintenanceSweep`, RLS/provisional/signature-erasure exporters, both SQS
  consumers, model fetcher, HTTP and metrics servers, outbox runner) now has
  `defer goroutineRecover(name, log)` so a nil dereference or unexpected panic
  does not crash the server process. The OOO sweep tick body is additionally
  wrapped in a per-tick closure recovery so the ticker loop survives a single
  bad tick without stopping all OOO processing until pod restart.

- **Idempotency-Key required on provision** — `POST /internal/users` now
  returns `400 invalid_idempotency_key` when the `Idempotency-Key` header is
  absent or blank. A missing key previously silently disabled the atomic lock,
  allowing concurrent duplicate provision calls to race the DB unique
  constraint. Updated test helpers (`postProvisionUser`, `fireProvision`,
  `serveHTTP`) to supply a UUID key; added
  `TestProvisionUser_I00_EmptyIdempotencyKey_Returns400`.

- **Outbox runner health in /readyz** — `/readyz` now returns unhealthy if the
  outbox runner goroutine exits unexpectedly (non-context-cancelled). Previously
  the pod stayed Ready while events queued without publishing.

- **Swallowed cache errors logged** — `cache.Delete` calls on corrupt-entry
  eviction in `availability_service.go` and `user_service.go` now log at `Warn`
  instead of `_ = ...`. The idempotency lock release in `internal_handler.go`
  logs at `Error` on failure (a failed release leaves the lock for 24 h).

- **S3 and Glue OTel spans** — `PresignPut`, `PresignGet`, `ComputeHash`, and
  `DeleteAllVersions` each start a child span under the
  `iam-user-profile/s3` instrumentation scope. Glue `GetSchemaByDefinition`
  calls during startup codec resolution are traced under `iam-user-profile/glue`.

- **Cache hit/miss metrics** — Added `iam_user_profile_cache_hits_total` and
  `iam_user_profile_cache_misses_total` Tier 3 counters labelled by operation
  (`user`, `llmctx`, `sig`, `llmprefs`, `notif`). The Valkey adapter calls a
  `port.CacheObserver` hooked in `cmd/server/main.go` after `metrics.Register()`.

- **SQS queue-depth alert** — Added `IAMUserProfileQueueDepthHigh` to both
  `deploy/monitoring/app-alerts.yml` and `deploy/helm/templates/prometheusrule.yaml`.
  Fires when `platform_queue_depth > 100` for 5 minutes (requires
  `SQS_QUEUE_DEPTH_INTERVAL` to be set; Helm default `60s` covers production).
  Runbook entry added in `docs/observability/runbooks.md`.

- **delegation_ended.json backward compatibility** — Removed `delegate_id`
  from the `required` array. The consumer already handles its absence
  (falls back to unconditional clear); marking it required would reject
  messages from pre-field iam-delegation producers.

- **OTEL endpoint warning** — `cmd/server/main.go` now logs a `Warn` at
  startup when `OTEL_EXPORTER_OTLP_ENDPOINT` is unset in staging/prod so
  operators notice dropped spans without waiting for a trace-less incident.

- **Structured success logs** — `provisioning_service.go` now emits
  `Info("user provisioned")`, `Info("user soft-deleted (gdpr erasure)")`, and
  `Info/Warn("tenant scrub complete")` with `user_id`/`tenant_id` correlation
  fields. `contextLogger` gained an `Info` method so success-path events are no
  longer incorrectly logged at `Warn`.

- **NetworkPolicy documented callers** — `deploy/helm/values.yaml`
  `internalCallers` now includes commented-out example entries for the
  RAG service and Tender/Approver workflow (LLD §10.2), with instructions
  to un-comment per deployment target.

- **FakeAvailabilityRepo.ActivatePendingOOOAtomic** — Added missing stub to
  `test/fixtures/helpers.go` so unit tests for `ActivatePendingOOO` can use
  the standard fake.

- **Dependency updates** — Bumped 13 direct dependencies to latest minor/patch
  versions; confirmed zero reachable vulnerabilities via `govulncheck`.

---

### Fixed — schema registration never ran on `main`

- The "Check schema freeze" step in `schema-registry.yml` (staging and
  production jobs) ended with `[ force ] && [ freeze ] && echo …`. As the
  script's last command, that chain exits 1 whenever `force` is not set. The
  step therefore failed on every push to `main`, with no freeze in place.
  Every "Register schemas → staging" run had failed this way since the
  workflow was added, so CI never registered or updated the Glue schemas
  (including `UserStatusChanged`).
- Replaced with an `if` block. Only `SCHEMA_FREEZE=true` without `force`
  blocks now; all four freeze/force combinations were checked under
  `bash -e`.

### Added — tests for previously untested paths (coverage 95.4% → 98.0%)

- **Migrations:** `RunMigrations` rollback tolerance against real Postgres.
  Re-running is a no-op, a recorded version newer than the image is
  tolerated with a warning, and a dirty schema still stops startup.
- **Valkey adapter (real container):**
  - `Set`, `Get` misses, and `MGet` ordering around tombstones;
  - multi-key `Delete`;
  - the tenant-scoped key layout;
  - the presign rate-limit Lua script (counting, window anchoring, reset);
  - `Health`, and errors from an unreachable client.
- **Repository and startup checks:**
  - duplicate email/username on `Insert`/`Upsert` maps to 409
    `user_already_exists`;
  - `PoolRolePosture` flags a BYPASSRLS but read-only system role (the
    `admin_readonly` mistake).
- **Consumers:**
  - both constructors, with and without a queue URL, including the idle
    consumer's start/stop;
  - `rejectPermanent` with no source message and with a failing DLQ send;
  - malformed TenantOffboarded payloads;
  - `Handle` → scrub → inbox record;
  - DelegationEnded rejects and the transient-failure retry.
- **Services:**
  - stub enrichment seeds `last_idp_sync_at` and emits `UserUpdated`;
  - a stub deleted mid-enrichment stays deleted;
  - an enrichment write failure emits nothing;
  - a delegate-pointer clear racing a delete is a no-op;
  - a shorter overlapping OOO window keeps the current end;
  - delegate checks (disabled, missing, database error).
- **Handlers:**
  - conditional `?delegate_id=` clear;
  - `expires_in` from the store;
  - presign refused while erasure is pending or the user is deleted;
  - the default presign lifetime;
  - the local rate-limit map sweep;
  - an unreadable idempotency fingerprint.

### Changed — platform-events/v2 v2.1.0, with consumer retry backoff

- `platform-events/v2` is upgraded from v2.0.0 to v2.1.0.
- New `SQS_RETRY_BACKOFF` / `SQS_MAX_RETRY_BACKOFF` (v2.1
  `events.WithRetryBackoff`) are wired through the existing
  `config.SQSConsumerOptions`, so no code changed. When a message fails, it is
  hidden for base·2^(n-1) after its n-th delivery, up to the cap, with up to
  10% jitter.
- Before, a failing message reappeared after the fixed 30s visibility
  timeout. It was dead-lettered on its 4th delivery about 2 minutes later,
  even when it would have succeeded once a Postgres or downstream outage
  ended. That covered TenantOffboarded scrubs and DelegationEnded clears.
- Settings:
  - Helm: `60s` / `15m`, so retries at about 1m, 2m and 4m before the
    DLQ forward.
  - Local dev (`.env-example`, docker-compose): `5s` / `1m`.
- The backoff uses `sqs:ChangeMessageVisibility`, which IAM policy v1.4
  already grants on the source queues.

### Changed — one database migration

- The service has never been deployed, so `000002_ooo_activation_sweep_index`,
  `000003_rls_violation_export_claim` and
  `000004_erasure_requested_at_and_definer_hardening` are folded into
  `000001_schema.up.sql` / `.down.sql` and deleted. `000001_schema` is the
  whole schema again. Up → down → up was verified on Postgres 17.
- A local database that already applied any of the deleted files needs
  `make docker-reset`; the migration runner sees a recorded version newer
  than the embedded one and skips, leaving those changes missing.

### Fixed — data integrity and security (second review)

- **First login:** the lazy self-provision stub no longer overwrites a user
  provisioned concurrently by the Keycloak webhook. It now uses
  `UserRepository.Insert` (ON CONFLICT DO NOTHING).
- **Provisioning:**
  - The upsert never writes status, so a late webhook can no longer re-enable
    a disabled user.
  - Enrichment locks and re-reads the row in its transaction, so a concurrent
    soft-delete is not undone (and the real email is not written back).
  - Only the request that actually inserts emits `UserProvisioned`.
- **Status events:** soft-delete takes `previous_status` from the locked row,
  not from a pre-transaction snapshot.
- **New `UserRepository.LockLive`** (`FOR NO KEY UPDATE` / `FOR SHARE`)
  serialises per-user writes in availability, delegate-pointer clears, LLM
  preferences and notification preferences. This fixes:
  - lost updates between concurrent LLM-preference PATCHes;
  - child rows re-created after a GDPR delete;
  - a delegate who was disabled concurrently being set anyway;
  - per-user event order across tables.
- **Availability:**
  - A future window kept with a non-OOO status must be complete.
  - The activation sweep now clears a half window instead of violating
    `chk_ooo_window`, which used to stall the sweep for every tenant.
  - Scheduling while already out of office: an overlapping window extends the
    absence, and a later separate window returns 409 `ooo_window_conflict`.
- **Cache:**
  - A batch `MGet` error now reads every user from the database instead of
    reporting them all as missing.
  - New `Cache.Refresh` (replace unless tombstoned, a Lua script) lets
    GetUser and GetAvailability upgrade the batch path's entry, which has no
    availability.
  - The tombstone TTL is now 60s.
- **Schema (in `000001_schema`):**
  - adds `users.signature_erasure_requested_at`, stamped by a trigger, which
    the stale-erasure gauge now uses instead of `updated_at`;
  - lists `pg_temp` last in the SECURITY DEFINER functions' `search_path`;
  - revokes `EXECUTE` on `log_rls_violation` from the app role.
- **Erasure reconciler:** it lists pending erasures in random order, so rows
  that keep failing no longer starve the rest.
- **RLS prune:** rows not yet exported get a 7-day grace period.
- **Startup checks:**
  - Production and staging require TLS (`sslmode`) on every Postgres DSN, plus
    `SQS_QUEUE_URL` and `DELEGATION_EVENTS_QUEUE_URL`.
  - The system pool's role must be able to write, which rules out
    `admin_readonly` (the docs had recommended it).
  - The reconciler requires `PROMETHEUS_PUSHGATEWAY_URL`.
  - `S3_PRESIGN_EXPIRY_SECONDS` must be 30–900, and the presign response
    reports the real expiry.
- **Internal API:**
  - A body `tenant_id` that differs from the header returns 400
    `tenant_mismatch`.
  - Reusing an Idempotency-Key with a different body returns 422
    `idempotency_key_reuse`.
  - `DELETE …/availability/delegate` accepts an optional `?delegate_id=` to
    make the clear conditional.
- **Rate limits:**
  - During a Valkey outage the presign limit falls back to a per-replica
    counter instead of failing open.
  - The batch limiter keys iam-system callers by client address, so they no
    longer share one bucket.
- **Metrics:** the `UnknownEventAcknowledged` event_type label is bounded to
  20 values plus "other".
- **delegation-cascade-q:** the filter is `[UserUpdated, UserStatusChanged]`
  during the cutover.
- **CI:** `make test-unit` / `test-ci` now run all `./internal/...` and
  `./cmd/...` tests. The consumer, metrics and cmd tests never ran in CI
  before.

### Fixed — deployment and operations (second review)

- **NetworkPolicy: only known callers may bypass the gateway.**
  - The rule `from: podSelector: {}` admitted every pod in the namespace to the API port. Those pods skip the Envoy Gateway — the only thing that strips and sets `x-user-id` / `x-tenant-id` / `x-tenant-roles` — so any of them could claim `iam-system` for any tenant.
  - It is replaced by `networkPolicy.internalCallers`, a list of NetworkPolicy peers. The default is the three direct callers: `iam-event-consumer`, `iam-delegation` and `iam-org-membership`, matched by `app.kubernetes.io/name`. `[]` admits none.
- **Reconciler pods are kept away from the Deployment.**
  - Its pods carried the Deployment's selector labels. That made them count toward its PodDisruptionBudget (letting two server pods be evicted at once) and its HPA averages, and put them in its topology-spread skew.
  - They now use `iam-user-profile.reconcilerSelectorLabels` (`app.kubernetes.io/name: <name>-reconciler`).
  - A new `<fullname>-reconciler` NetworkPolicy gives them the same egress as the server (now one shared `iam-user-profile.networkPolicyEgress` template) and no ingress.
- **IAM policy v1.4:** `sqs:SendMessage` is granted only on the two DLQs (statement `ForwardToDLQ`), no longer on the source queues (statement `ConsumeInboundQueues`).
  - Credentials able to send to the source queue could have forged a `TenantOffboarded` that scrubs a whole tenant.
  - platform-events only ever sends to the DLQ resolved from the RedrivePolicy.
  - `deploy/iam/README.md` documents the rollout and recommends restricting each queue's policy to its producer SNS topic (`aws:SourceArn`). `policy.tf.example` shows how.
- **The HPA's RPS metric is now opt-in.** `autoscaling.targetRPSPerReplica` now defaults to `0` (off).
  - Without prometheus-adapter the metric is unavailable. The HPA does not fall back to CPU and memory: it refuses to scale down, so the Deployment stayed at its peak replica count.
  - The new `deploy/monitoring/README.md` covers adapter setup and verification. The hpa.yaml comment was wrong and is fixed.
- **Production render guard:** production and staging now also require these values, because an empty one starts fine but silently skips its work:
  - `SQS_QUEUE_URL` (TenantOffboarded GDPR scrubs)
  - `DELEGATION_EVENTS_QUEUE_URL` (DelegationEnded clears)
  - `PROMETHEUS_PUSHGATEWAY_URL`, when the erasure CronJob is enabled (its failure metrics)
- **Alerts:**
  - `IAMUserProfileSignatureErasureFailing` is now `max_over_time(iam_user_profile_signature_erasure_failed_total[15m]) > 0`. The CronJob pushes a per-run count, so `increase()` only saw the first 0→N step and resolved 30 minutes later while the same user kept failing.
  - The runbook's triage query is corrected to match.
  - `IAMUserProfileProvisioningSpike` is now summed across pods. Per pod, about 90 users/s at 10 replicas went unnoticed.
  - The Helm PrometheusRule's annotation texts now match `deploy/monitoring/app-alerts.yml`; 6 had drifted.
- **Dockerfile:**
  - The distroless base is re-pinned to the current `nonroot` digest (`sha256:afa5c872…`). A rebase in 96d366b had silently reverted it to an older digest, and `.docker-digests` had drifted further, to an even older one.
  - CI's "Dockerfile base image digest check" now fails when the Dockerfile and `.docker-digests` disagree.
  - The no-op `-X main.buildVersion` linker flags are dropped; the version comes from the `BUILD_VERSION` env.
- **Stale comments fixed:**
  - `values.yaml`: production docs without `DOCS_AUTH_TOKEN` are refused (fail closed), not served; the grace period is 85s, not 75s.
  - `ci.yml`: no job publishes multi-arch images.

### Fixed — local floci shut down before provisioning finished

- `scripts/init-floci.sh` runs as a floci ready hook, and floci exits when a
  hook takes longer than `floci.init-hooks.timeout-seconds` (default 30 s).
  The script makes about 40 sequential AWS CLI calls, so `make docker-up`
  failed half-way through the fan-out queues.
- docker-compose now sets `FLOCI_INIT_HOOKS_TIMEOUT_SECONDS: "180"`, and the
  floci healthcheck gets 40 retries to cover it.

### Added — `UserStatusChanged` event; `delegation-cascade-q` subscribes to it instead of `UserUpdated`

- New published event `UserStatusChanged {user_id, previous_status,
  new_status}`, emitted in the same transaction as every status change:
  - `PatchIdentity`, active ↔ disabled, alongside `UserUpdated`;
  - soft-delete, → deleted, alongside `UserDeleted`, including each user of
    a `TenantOffboarded` scrub.
  It shares the per-user outbox ordering key, so it publishes in enqueue
  order with its companion event.
- `delegation-cascade-q`'s SNS filter moves from `UserUpdated` to
  `UserStatusChanged` (`scripts/init-floci.sh`, the e2e fixture, AsyncAPI).
  Profile edits no longer reach iam-delegation. It acts on
  `new_status=disabled` and acks the other transitions as no-ops.
- AsyncAPI: the message, `UserStatusChangedEnvelope`/`UserStatusChangedPayload`
  schemas, the `iamUserEvents`/`auditLogQueue` channels and operations.
  `internal/eventschema/user_status_changed.json` is extracted from it and is
  byte-identical to iam-delegation's consumed copy. The swagger `x-events`
  catalogue lists it, and the schema staging script maps it.
- `.trivyignore` with the DLA-4792-1 tzdata advisory (not a CVE; distroless
  base), wired into the CI Trivy scan.
- Ported from `feat/user-status-changed-event`, fixing what that branch left
  out or broke:
  - it emitted the event only from `PatchIdentity`, not on soft-delete;
  - its AsyncAPI referenced a `UserStatusChangedEnvelope` that was never
    defined;
  - the test Glue fixture did not register the new schema;
  - its Makefile change truncated the schema-governance help text (not
    ported).

### Fixed — a late provisioning webhook re-enabled a disabled user

- Enriching a provisional stub upserted `status = active` over it. A Keycloak
  disable that arrived before the create webhook was therefore silently
  undone, with no event. `Provision` now keeps the stub's status, so
  provisioning never changes status.

### Deploy order (UserStatusChanged)

1. Register the `UserStatusChanged` schema in Glue (`schema-registry.yml`).
   Pods refuse to start while any embedded schema is unregistered.
2. Deploy iam-delegation's `UserStatusChanged` consumer
   (`feat/user-status-changed-cascade`).
3. Switch the `delegation-cascade-q` subscription filter to
   `{"EventType":["UserStatusChanged"]}`. Before step 2, the disabled-delegate
   cascade would receive nothing.

### Fixed — `iam_rls_violations_total` was multiplied by the replica count

- Every replica ran the RLS violation exporter. Each one counted
  `rls_violation_log` rows with `occurred_at` in the last 5 minutes, so every
  pod reported the same rows and `sum()` over pods was the true count ×
  replicas. Ticker drift could also skip or repeat rows at the window edges.
- `rls_violation_log` gains `exported_at` and a partial index over
  unexported rows (in `000001_schema`).
- `MaintenanceSweeper.ClaimRLSViolations` replaces `RLSViolationCounts`. It
  stamps unexported rows `exported_at` with `FOR UPDATE SKIP LOCKED`, in
  batches of 5000, so each row is counted by exactly one replica. It prefers
  the sysPool; the app-pool fallback needs `UPDATE` on the table.
- The exporter now runs every minute instead of every 5 minutes, so the
  `[5m]` alert windows see violations promptly.
- Delivery is at-most-once: a pod that dies between the claim and the counter
  update drops that batch from the metric. The rows themselves remain in the
  table.
- Tests: `TestMaintenanceSweeper_ClaimRLSViolations*` cover exactly-once
  claiming, batch draining, and 4 concurrent replicas over 400 rows.

### Fixed — `GET /users/:id` could serve a deleted user's profile from cache

- Invalidation was a post-commit `DEL`. A read that loaded a row before a
  write committed could back-fill its pre-write snapshot after that `DEL`, and
  the stale entry was served for a full TTL (~5 min). After a GDPR soft-delete
  this returned the erased PII. The same race affected every cached projection
  (`up:user`, `up:llmctx`, `up:llmprefs`, `up:notif`).
- `port.Cache` gains `Invalidate` and `Fill`. `Invalidate` overwrites each key
  with a 15 s tombstone, which `Get`/`MGet` treat as a miss. `Fill` is
  `SET NX`, so a back-fill cannot overwrite a tombstone or a newer value.
  Every read-through back-fill now uses `Fill` and every post-commit
  invalidation uses `Invalidate`. `Delete` remains only for corrupt-entry
  eviction and lock release.
- Trade-off: a key that was just written is served from Postgres for up to
  15 s.
- Tests: `TestGetUser_FillAfterConcurrentDelete_DoesNotCacheStaleUser`
  (service-level race), plus new real-Valkey integration tests in
  `test/integration/valkey_cache_test.go`.

### Changed — Separate least-privilege IAM role for the signature-erasure reconciler (IAM policy v1.3)

- The CronJob shared the API server's ServiceAccount and IRSA role. As a
  result the serving pods could delete and list S3 object versions on both
  buckets, and the reconciler held SNS/SQS/Glue/KMS permissions it never uses.
  Each binary now has its own role, granting only what it calls:
  - **Reconciler** (`iam-user-profile-reconciler`, new
    `deploy/iam/reconciler-policy.json`): `s3:ListBucketVersions`/`ListBucket`
    and `s3:DeleteObjectVersion` on the signatures bucket and, conditioned on
    the `GDPRErasureReplica` tag, on the CRR replica. Plus logs; nothing else.
  - **API server** (`deploy/iam/policy.json`): `s3:PutObject`, `GetObject`
    and `GetObjectVersion` on the signatures bucket. `GetObjectVersion` is new
    and is needed by the version-pinned presigned GET. `s3:DeleteObject` (no
    code path uses it), version list/delete and every replica statement are
    removed.
- **Helm.** New `signatureErasure.serviceAccount` (`create`, `name`,
  `annotations`; default name `<fullname>-reconciler`), and the CronJob uses
  it. The chart refuses to render the CronJob without its own ServiceAccount.
  New `serviceAccount.name`. The Deployment no longer gets `S3_REPLICA_*`.
- `cmd/server` no longer wires the replica bucket: it never erases.
- `deploy/iam/policy.tf.example` creates both roles. `deploy/iam/README.md`
  documents the grants and the rollout order: the reconciler role first, then
  the reduced server policy.

### Fixed — Row-level security was not exercised locally

- docker-compose made the application role (`user_profile_app`) the Postgres
  superuser (`POSTGRES_USER`). Superusers ignore RLS even with `FORCE ROW
  LEVEL SECURITY`, so local runs never enforced tenant isolation, and local
  migrations only worked because the app role could run DDL.
- Now `POSTGRES_USER` is a separate bootstrap superuser (`postgres`), used
  only by `scripts/init-db.sql`. That script creates:
  - `user_profile_migrator`: runs migrations, owns the schema, and is the
    BYPASSRLS system pool;
  - `user_profile_app`: `NOSUPERUSER NOBYPASSRLS`.
- The app role gets DML, sequence and function-EXECUTE rights on everything
  the migrator creates (`ALTER DEFAULT PRIVILEGES FOR ROLE
  user_profile_migrator`). Local `MIGRATION_DATABASE_URL` connects as the
  migrator.
- **Startup guard.** `cmd/server` refuses to start if its app pool's role is a
  superuser or BYPASSRLS, in every environment. Outside dev it also refuses a
  system pool that cannot bypass RLS. The reconciler checks its system pool.
- **New targets.**
  - `make rls-check` proves enforcement on the local stack: the app role is
    not privileged; without a tenant GUC it sees nothing; tenant A cannot
    read, update or insert tenant B's rows.
  - `make docker-reset` drops the local volumes, so an existing volume can be
    re-initialised.
- Upgrading an existing local stack: a volume created before this change still
  has the superuser app role, and the service will refuse to start against it.
  Run `make docker-reset` once (local data is lost), then `make docker-up`.

### Documentation — Gateway identity-header control is an accepted infrastructure dependency

- The shared Envoy Gateway removes client-supplied `x-user-id`,
  `x-tenant-id` and `x-tenant-roles` headers and sets them from validated JWT
  claims before forwarding. It is enforced in the gateway configuration, not
  in this repository; the service keeps trusting the headers and keeps its
  defence in depth for internal routes (no HTTPRoute backend for
  `/api/v1/internal`, `iam-system` role check on every internal route).
  Recorded in LLD §10.2 (rev 0.60), README (*Infrastructure dependencies*,
  trust boundary), ARCHITECTURE (threat model), `.claude/operations.md` and
  the Helm values. No code change.
- ARCHITECTURE's threat model claimed this service extracts identity from
  validated JWT claims; corrected — it trusts gateway-set headers.

### Fixed — Production-readiness review (data integrity, GDPR, security, operations)

- **Lost updates on the user row.** `UserRepository.Update` writes every
  column from a snapshot read outside the transaction; it now always
  compare-and-swaps on that snapshot's `record_version` (or the caller's
  `expected_version`). The services (`UpdateUser`, `PatchIdentity`, signature
  confirm and delete) re-read and re-apply on a conflict when the caller
  pinned no version (`retryOnVersionConflict`), and return 409 when it did. A
  profile PATCH can no longer re-enable a user the IdP just disabled or undo
  a signature-erasure request, and of two concurrent IdP webhooks the older
  one is now skipped instead of committing last. A stale `expected_version`
  fails even when the PATCH changes nothing. A write that matches no row is
  told apart in the same transaction: a live row with a newer version is
  `version_conflict`, a missing or soft-deleted row `user_not_found`.
- **Signatures.**
  - Confirm accepts only the key presign issued for that user
    (`domain.SignatureObjectKey`); a tenant-prefix check let user A bind
    user B's object, and A's later DELETE erased B's signature.
  - Presign and confirm return **409 `signature_erasure_pending`** while the
    previous signature is still being erased; an upload in that window was
    erased by the reconciler with the old one.
  - `ClearSignatureErasurePending` clears only a row still pending on the key
    the reconciler erased.
  - S3 `DeleteObjects` per-version errors now fail the erasure, so the flag
    stays set and the CronJob retries; a partial erasure was counted as done.
- **Delegation and availability.**
  - `DelegationEnded` decodes `delegate_id` and clears the pointer only while
    it still points at that delegate; a late event for an old delegation no
    longer wipes a newer delegate. No write or event when the pointer is
    already empty or the user is deleted. The clear is compare-and-swap.
  - `PUT availability` with a non-`ooo` status drops an already-started OOO
    window; it was kept, and the activation sweep flipped the user straight
    back to `ooo`. A future (scheduled) window is kept.
  - The OOO activation event now carries `ooo_from`, `ooo_until`,
    `delegate_user_id` and `note`.
  - A delegate lookup that fails on the database returns 503, not 422
    `invalid_delegate`.
- **Soft-deleted users.** Availability, preference and profile writes return
  404 instead of re-creating GDPR-erased rows or failing with 500 — including
  when the deleted user is served from the cache. `SoftDelete` is guarded by
  `deleted_at IS NULL`, so a concurrent second delete emits no second
  `UserDeleted`.
- **Events.**
  - Published per user in order (`outbox.EnqueueOrdered`, key
    `user/<tenant>/<user>`); concurrent publishing could reverse two
    availability changes for consumers applying last-write-wins.
  - `TenantOffboarded` is validated before the tenant-wide soft-delete:
    required fields present and payload `tenant_id` equal to the envelope's.
  - Messages that can never succeed (bad tenant id, invalid payload) are
    forwarded to the DLQ (reasons `invalid_tenant_id`,
    `consumed_schema_violation`, `tenant_id_mismatch`) instead of being acked
    and lost.
  - Enriching a lazily created user emits `UserUpdated`, not a second
    `UserProvisioned`, and no longer resets the user's availability and LLM
    preferences. The IdP recency guard is seeded in the same transaction, and
    `last_idp_sync_at` never moves backwards.
- **API.**
  - An empty `PUT /llm-preferences` is a no-op 200; it failed with 500
    (`changed_fields` minItems 1).
  - Email/username collisions on update return 409, not 500.
  - `POST /users:batch` is registered as a literal path (`/users\:batch`); it
    also matched `POST /usersXYZ`.
  - The nil-UUID `iam-system` caller no longer self-provisions a user.
  - Provision `Idempotency-Key`s are tenant-scoped, use their own lock
    namespace, and the lock is released on every early return (a 400/422 left
    it for 24 h).
  - Production docs without `DOCS_AUTH_TOKEN` are not served (they were
    served unauthenticated); the token is compared in constant time.
- **Operations.**
  - `/readyz` no longer fails on Valkey or the system pool (reported as
    `degraded`); a cache blip took every replica out of rotation.
  - Outbox pruning loops until caught up and runs shortly after start
    (jittered); it deleted at most 1000 rows per replica per day.
  - The two SQS consumers stop in parallel; the shutdown fits the grace
    period.
  - A rollback to an image with fewer migrations continues on the newer
    schema (logged) instead of crash-looping; migrations must stay
    expand/contract. A foreign or dirty version still fails startup.
  - The startup Glue schema lookup has a 20 s deadline.
- **Helm.**
  - preStop sleep (`preStopSleepSeconds: 5`); `terminationGracePeriodSeconds`
    85.
  - Topology spread replaces hard anti-affinity (the HPA could not scale past
    the node count); rollouts surge (`maxSurge: 1`, `maxUnavailable: 0`).
  - `/api/v1/internal` is matched without a backend in the HTTPRoute
    (`ingress.blockedPathPrefixes`).
  - Identity headers removed from the CORS allow-list.
  - The gateway rate limit moved to a `BackendTrafficPolicy` (Envoy Gateway
    has no `rateLimit` on SecurityPolicy).
  - NetworkPolicy egress allows OTLP/HTTP and plain-HTTP in-cluster
    dependencies (RAG, Pushgateway: `networkPolicy.httpEgressPorts`).
  - The chart fails to render in prod/staging without `GLUE_REGISTRY_NAME` or
    `RAG_SERVICE_URL` (the pod would crash-loop).
- **Release.** The Helm deploy step takes `HELM_EXISTING_SECRET` (required)
  and an optional `HELM_VALUES_FILE` repository variable; it could not render
  the chart.
- **Database (base migration 000001, never deployed).** `app_tenant_id()`
  pins `search_path`; the RLS violation log redacts quoted literals from the
  stored statement (PgBouncer's simple protocol interpolates parameters, so
  it held PII).

### Fixed — Graceful shutdown did not wait for in-flight database work

- `cmd/server` drained both pools (`DrainAndClose`) with the HTTP step's 30 s
  `shutdownCtx`, which has normally expired by then (the outbox and SQS drains
  run in between), so the pools force-closed without waiting. They now get
  their own 5 s deadline — the remaining `terminationGracePeriodSeconds`
  budget (75 = 30 HTTP + 30 outbox + 10 SQS + 5).

### Changed — Local OpenTelemetry/logging settings (`.env-example`, docker-compose)

- The full platform-gincommon block, as in iam-org-membership:
  `OTEL_EXPORTER_OTLP_ENDPOINT=none` (no collector runs locally; trace and
  request IDs keep working, nothing is exported, no failed-export log on every
  flush), `OTEL_EXPORTER_OTLP_INSECURE`, `OTEL_TRACES_SAMPLER_RATIO=1.0`,
  `OTEL_PROPAGATOR_BAGGAGE`, `OTEL_TRACES_IGNORE_REMOTE_PARENT_SAMPLED`,
  `LOG_LEVEL=debug`, `LOG_SAMPLING`. docker-compose's `app` service had none
  of them.

### Fixed — Environment passed to the shared libraries; unused variables removed (aligned with iam-org-membership)

- **`SYSTEM_DATABASE_URL` was never passed by Helm.** Deployed pods silently
  fell back to the RLS-scoped app DSN, so the OOO expiry sweep, delegate
  sweeps, compliance gauges and the signature-erasure CronJob saw zero rows.
  It is now in `envFromSecret`/`secretValues`, required outside dev by
  `validateRequiredEnv`, and the reconciler exits without it outside dev
  (both as in iam-org-membership). `.env-example` and docker-compose point it
  at the local BYPASSRLS `user_profile_migrator` role.
- **Statement/lock timeouts through platform-pgcommon.** The local
  `ApplyStatementTimeout` (a DSN `options=-c statement_timeout` startup
  parameter, which PgBouncer transaction pooling does not honour) is removed.
  `PG_STATEMENT_TIMEOUT` (5s) and the new `PG_LOCK_TIMEOUT` (2s) are read by
  `pgcommon.ConfigFromEnv` and applied per transaction with `SET LOCAL`;
  migrations get no timeout (`pgcommon.MigrationDSNFromEnv`). An expired lock
  wait (SQLSTATE 55P03) maps to 503 `dependency_unavailable`.
- **System pool metrics:** `SystemPoolConfig` sets `PoolName="system"`, so its
  `platform_db_*` series no longer collide with the app pool's, and drops the
  direct-mode `MinConns` default of 2 when PgBouncer mode is forced (unless
  `PG_MIN_CONNS` is set).
- **`MIGRATION_DATABASE_URL`** is required whenever `PG_BOUNCER_MODE=true`,
  even with `DATABASE_URL` set (that DSN points at PgBouncer too).
- **Helm `env` additions (iam-org-membership's values):** `LOG_LEVEL`,
  `LOG_SAMPLING`, `OTEL_TRACES_SAMPLER_RATIO`, `OTEL_PROPAGATOR_BAGGAGE`,
  `OTEL_TRACES_IGNORE_REMOTE_PARENT_SAMPLED`, `PG_LOCK_TIMEOUT`,
  `DOCS_ENABLED`, and `SQS_DRAIN_TIMEOUT=10s` — the library default (30s)
  pushed the sequential shutdown (HTTP 30s + outbox 30s + SQS) past
  `terminationGracePeriodSeconds: 75`. `SQS_HANDLER_TIMEOUT` stays unset on
  purpose (a large tenant scrub must not be cut off).
- **Removed (read by nothing):** `GLUE_REGISTRY_ARN` (was required in prod by
  `validateRequiredEnv` and a Helm secret; it is only the IAM policy's
  `glue_registry_arn` template input), `OTEL_SERVICE_NAME` (only read by
  `InitTracingFromEnv`, no longer called — `service.name` is `APP_NAME`), and
  Helm's static `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` secrets (deployed
  pods use IRSA; they forced dummy secret values to render the chart).
- The AsyncAPI page's environment label now reads `APP_ENV` (was a
  non-standard `ENV`).

### Added — `docs/observability/` and the observability-standard CI checks (mirrors iam-org-membership)

- **`docs/observability/`**: `README.md` (platform libraries, identity, tiers,
  who counts what, adding a metric, CI enforcement, items awaiting
  ratification, SLOs, HPA), `metric-registry.md` (generated inventory of every
  metric by tier), `migration.md` (renamed and removed metric names, three
  steps), `runbooks.md` (one entry per alert).
- **CI / `make metrics-lint`** (also in `make ci`, and a step in
  `Validate / Quality`): `check-metric-naming.sh` (collectors only from
  gincommon constructors, tier prefixes and suffixes),
  `metrics-registry-lint.sh` (no Proposed Tier 1 candidate queried by a live
  alert while its Tier 3 predecessor exists), `metricslint.sh`
  (platform-gincommon's `metricslint check` on a real scrape, `metricslint refs`
  on `deploy/` and `docs/`, inventory drift). `make metrics-inventory`
  regenerates the inventory (`metrics-inventory.py`).
- **`internal/adapter/outbound/metrics/standard_test.go`**:
  `TestStandard_LibrariesShareRegistryCollectors` moved here (white-box) and
  records one sample on every collector; with `METRICS_SCRAPE_OUT` it writes
  the production `/metrics` scrape the lint and inventory use.
- **Alerts**: every rule carries a `runbook` annotation; the RLS alerts carry
  `metric_status: proposed` (`iam_rls_violations_total` awaits ratification);
  new `IAMUserProfileInboundDeadLettered` on
  `platform_dlq_messages_total{operation="consume"}`; the flat
  `deploy/monitoring/app-alerts.yml` now contains the compliance group it was
  missing, so it and the Helm PrometheusRule hold the same 18 rules
  (`promtool check rules` passes both).

### Fixed — Signature-erasure CronJob metrics never reached Prometheus

- A CronJob pod is never scraped, so
  `iam_user_profile_signature_erasure_failed_total` was never exported and
  `IAMUserProfileSignatureErasureFailing` could not fire. `cmd/reconciler`
  now pushes its metrics to `PROMETHEUS_PUSHGATEWAY_URL` at the end of each
  run (job `iam-user-profile-reconciler`, grouping `cronjob="signature-erasure"`,
  replacing the previous run's group); unset skips the push. Helm `values.yaml`
  and `.env-example` gain the variable.

### Changed — Shared libraries at latest and incorporated through their own APIs (aligned with iam-org-membership)

- **Dependencies.** `platform-gincommon` v1.4.0 → **v1.6.0** (latest).
  `platform-events/v2` v2.0.0 and `platform-pgcommon/v2` v2.0.0 were already
  the latest releases.
- **Metrics through the Platform Observability Registry.** `business.go` now
  builds Tier 1/2 collectors with `gincommon.NewSharedCounterVec`
  (`platform_duplicate_messages_total`, `iam_rls_violations_total` — name,
  help and labels are the registry's) and Tier 3 with `gincommon.NewCounterVec`
  / `NewGauge` (enforces the `iam_user_profile_` prefix, suffixes and
  prohibited labels). `Register()` is a no-op until gincommon's identity is set
  (mutex + done flag instead of `sync.Once`).
- **Removed the shadow consumer-lifecycle metrics.** The hand-built
  `platform_messages_{received,processed,failed}_total` collectors
  (`MessagesReceived`/`MessagesProcessed`/`MessagesFailed`) and
  `handleWithMetrics`/`consumerRegistry`/`queueLabel`/`eventTypeLabel` are
  gone: registered first, they made `events.InitMetrics` return four
  `RegistrationWarning`s and disable platform-events' own copies. The library's
  SQS consumer now records them per message. **Label change:** `queue` is the
  SQS queue name (e.g. `tenant-lifecycle-user-profile-q`), no longer
  `tenant_lifecycle`/`delegation_events`; `platform_messages_failed_total`'s
  `reason` is now `handler_error|handler_panic|malformed|decode_error|dead_letter_error`.
  The alert expressions are label-agnostic and unchanged.
- **`iam_rls_violations_total`** is recorded through the new
  `metrics.AddRLSViolations`, which maps any `violation_type` outside the
  registry set (`cross_tenant_access`, `missing_or_invalid_guc`,
  `missing_primary_email`, `other`) to `other`; all four are pre-warmed.
  `iam_user_profile_processed_events_duplicates_total{consumer}` stays as the
  authoritative duplicate signal until the Proposed Tier 1 name is ratified (no
  longer described as deprecated).
- **Consumer dedup is platform-events' `inbox`.** `port.ProcessedEventsStore`
  and `postgres.ProcessedEventsRepository` are deleted. Each consumer wraps its
  handler in `inbox.Handler` over an `inbox.Store` per consumer name
  (`user_event_consumer`, `delegation_events_consumer`); `consumer/dedup.go`'s
  `countingLedger` also bumps the Tier 3 duplicate counter. Semantics are
  unchanged (check → handle → record after success). `consumer.New` /
  `NewDelegationConsumer` take an `inbox.Ledger` and no longer a `TxRunner`.
  **Behaviour change:** a malformed or missing envelope ID is now returned as an
  error (retried, then dead-lettered by the queue's RedrivePolicy) instead of
  being acked and dropped.
- **`processed_events.event_id` is `uuid`** (was `text`) in migration
  `000001`, matching the inbox package's own schema (service undeployed, so the
  base migration was edited in place). Pruning moved from `MaintenanceSweeper`
  to `inbox.Store.Prune` per consumer in `runMaintenanceSweep`;
  `MaintenanceSweeper.CleanOldRows(ctx, rlsLogTTL)` now prunes only
  `rls_violation_log`.
- **Delegation consumer SQS settings.** It now inherits `eventcfg.LoadSQS()`
  (concurrency, visibility timeout, batch size, wait) with only `QueueURL`
  overridden — previously it set only `QueueURL` and `Region`.
- **Glue decode.** `glueformat.DecodeCodec` is removed; consumers use
  platform-events' `events.GlueDecodeCodec`. `internal/glueformat` keeps
  `PrependHeader`/`StripHeader` for the publish-side `eventbus.GlueCodec`, and
  `adapters_inbound` no longer depends on it (`.go-arch-lint.yml`). A unit test
  pins the round trip `PrependHeader` → `events.GlueDecodeCodec`.
- **DB error classification.** `wrapConnErr` uses
  `pgcommon.IsOperatorIntervention` / `IsQueryCanceled` / `IsSystemError` /
  `IsPoolClosed` (new `isDBUnavailable` helper) instead of string-matching
  `SQLSTATE 57/58` and checking `puddle.ErrClosedPool` directly. The mapping is
  the same (57014 still maps to 503).
- **Tracing.** `cmd/server` and `cmd/reconciler` use
  `gincommon.InitTracingWithConfig` with the full identity (service, version,
  domain, environment); `OTEL_EXPORTER_OTLP_ENDPOINT=none` disables export
  (gincommon v1.6.0). The local `postgres/otel_tracer.go` (`NewOTelTracer`) is
  deleted. `pgCfg.Tracer` is `gincommon.NewSpanTracer`, and the reconciler's
  job span comes from `gincommon.NewTracer`.
- **`/metrics`** is served by `gincommon.MetricsHandler()` (`ContinueOnError`,
  rate-limited error log) instead of `promhttp.HandlerFor`.
- **Reconciler identity.** The `APP_NAME` default changes from
  `iam-user-profile-reconciler` to `iam-user-profile`. gincommon accepts Tier 3
  names only under the service's own `iam_user_profile_` prefix, so the old
  name would have panicked at `Register`. The job is now told apart by its span
  name (`reconciler.signature-erasure`).
- **Tests.** `fixtures.InitMetrics()` / `TestObservabilityConfig()` give each
  test binary its single gincommon identity (`iam-user-profile`, `test`,
  `0.0.1`). The new `TestStandard_LibrariesShareRegistryCollectors` asserts
  that `events.InitMetrics` and `pgmetrics.InitWithIdentity` return zero
  warnings and that the scrape passes `obsregistry.Validate`.
  `test/postgres/inbox_test.go` runs `inbox.Store`/`inbox.Handler` against the
  migrated schema and replaces `processed_events_repository_test.go`.
- **DLQ forwarding through platform-events.** Both consumers are built with
  `events.WithDLQForwarding` over `events.NewSQSDLQPublisherWithClient`: a
  malformed message, or one still failing at `SQS_MAX_RECEIVE_COUNT` (set to
  `4` in Helm and `.env-example`, below the queues' RedrivePolicy
  `maxReceiveCount` of 5), is forwarded to the DLQ resolved from the queue's
  own RedrivePolicy. New `consumer.RequireDLQ` startup preflight: a configured
  queue with no usable RedrivePolicy aborts startup. `SQS_QUEUE_DEPTH_INTERVAL`
  (`60s`) enables `platform_queue_depth`/`platform_dlq_depth` sampling.
- **IAM policy (v1.2):** the SQS statement now covers both inbound queues and
  their DLQs and adds `sqs:GetQueueUrl`/`sqs:SendMessage`. The
  `delegation-ended-user-profile-q` queue was missing entirely, so the
  DelegationEnded consumer had no receive permission. `policy.tf.example`
  passes every placeholder `policy.json` uses (`signatures_replica_bucket` and
  the queue/DLQ ARNs were missing, which Terraform's `templatefile` rejects).
- **Helm:** `DELEGATION_EVENTS_QUEUE_URL` added to `values.yaml` (it was absent,
  so the DelegationEnded consumer could not be enabled in a deployed
  environment); `APP_NAME: iam-user-profile` set explicitly;
  `serviceMonitor.honorLabels: true` so prometheus-operator's `service` target
  label no longer overwrites the app's `service` identity label (renaming it
  `exported_service`); PrometheusRule `service=` selectors use the new
  `iam-user-profile.metricsService` helper (= `APP_NAME`) instead of the
  release fullname, which diverges under `nameOverride`/`fullnameOverride`.
- `inbox.Store.Process` exactly-once is not used: `ScrubTenant` and
  `ClearDelegatePointer` run their own transactions and S3 calls, so there is
  no single projection to make atomic with the claim.

### Changed — BREAKING (ops): migrated to the platform libraries' `platform_*` metrics contract

The platform libraries (platform-gincommon, platform-events, platform-pgcommon;
pinned in the entry above) removed every pre-standard metric name with no
compatibility period, since none had been deployed.

- **Observability identity.** `cmd/server` and `cmd/reconciler` set
  `gincommon.Config{Domain: "iam", Environment: APP_ENV}`; platform-events
  (`events.InitMetrics`) and platform-pgcommon (`pgmetrics.InitWithIdentity`,
  called before any `pgcommon.NewPool` so the pool gauges register) take the
  same identity from `gincommon.MetricsConstLabels()`. Registration warnings
  are logged; an invalid identity aborts startup. Every metric now carries
  `{domain, service, environment}`; `version` is only on `platform_build_info`.
- **APP_ENV vocabulary.** Must be one of `local`, `dev`, `test`, `staging`,
  `prod`. Helm `values.yaml` changes `APP_ENV` from `production` to `prod`
  (and sets `OBSERVABILITY_DOMAIN: iam`); the production checks in
  `validateRequiredEnv` (Valkey TLS) and the docs router (`DocsConfig`) now
  test for `prod`. `.env-example` and docker-compose set `OBSERVABILITY_DOMAIN`.
- **Business metrics** (`internal/adapter/outbound/metrics/business.go`) use
  gincommon's `{domain, service, environment}` const labels for every tier.
  `platform_messages_received_total` drops its `event_type` label (the
  registry approves only `queue`). *(Superseded above: this service no longer
  registers the consumer-lifecycle counters; platform-events records them.)*
- **Monitoring.** Alerts (`deploy/monitoring/app-alerts.yml`, Helm
  `prometheusrule.yaml`), the prometheus-adapter rule and HPA
  (`platform_http_requests_per_second`), and the release health gate query the
  successors: `http_requests_total` → `platform_http_requests_total`,
  `http_request_duration_seconds` → `platform_http_request_duration_seconds`,
  `outbox_dead_letters_total` →
  `platform_dlq_messages_total{operation="outbox_publish"}` (with a
  born-at-1 series guard). Aggregations keep `domain, service, environment`;
  alerts on `proposed` registry metrics carry `metric_status: proposed`.
- **Tests:** `test/dbseed` rows implement `pgx.Rows.TypeMap()` (pgx v5.11,
  via platform-pgcommon).

### Fixed — Docs: tenant offboarding's per-user event fan-out documented as built

- LLD §8.7a, the §14 test matrix and §16 C14 said `TenantOffboarded` emits no
  per-user `UserDeleted` and skips the J1 delegate sweep, contradicting rev
  0.53's changelog and the code. `ScrubTenant` replays the per-user
  `SoftDelete`, so it emits one `UserDeleted` per scrubbed user plus one
  `UserAvailabilityChanged` per still-live delegator cleared — at most 2N
  events for an N-user tenant. Kept deliberately; the LLD (rev 0.54),
  `api/asyncapi.yaml`, `ARCHITECTURE.md` and `.claude/api-and-events.md` now
  match. New unit tests pin both event counts. No behaviour change.

### Fixed — Glue schema versions resolved by definition, not "latest"; refresher removed

- `GlueCodec` now resolves each produced schema's version ID once at startup
  via `glue:GetSchemaByDefinition`, sending the embedded schema in exactly the
  compact form `schema-gov register` uploads (parity-tested against Python),
  and requires `AVAILABLE`. The `GetSchemaVersion(LatestVersion)` prefetch and
  the 5-minute `StartRefresher` stamped events with whatever version was
  newest — wrong during deploy/registration races, after rollbacks, and when a
  schema was registered ahead of deploy. `StartRefresher`,
  `GlueCodec.WithLogger` and `buildGlueCodec`'s logger parameter are removed;
  a definition not registered yet fails startup until `schema-registry.yml`
  registers it (LLD rev 0.53).
- `test/fixtures/floci.go` registered a placeholder definition for all four
  schemas; it now registers the real embedded schemas so the by-definition
  lookup is exercised end to end. New e2e tests cover the rollout case (v1
  still stamped after v2 is registered) and a stale definition failing startup.
- `docs/architecture/mermaid/event-outbox-flow.mmd` failed to render (a `;`
  inside a note is a Mermaid statement separator) — fixed, and its
  `ARCHITECTURE.md` copy re-synced.

### Fixed — Schema governance: delegation_ended.json committed, false-positive Pass 6 warning silenced

- **`internal/eventschema/delegation_ended.json` was never staged after being created locally.**
  The file existed on disk but was untracked — CI's fresh checkout meant it was absent when
  `schema-gov validate` ran its Pass 7 coverage check, causing exit code 1. Committed the file
  (consumer-side governance artifact for `DelegationEnded`, mirroring `tenant_offboarded.json`).
- **`delegation_event_consumer.go` comment triggered a false-positive in schema-gov Pass 6.**
  The comment described the *absence* of strict decoding ("no DisallowUnknownFields") but
  schema-gov's text scan matched the literal string regardless of context. Reworded to
  "lenient (non-strict) mode" — no behaviour change.
- **`Makefile` schema-gov targets now pass `--platform linux/amd64`** to all `docker run`
  invocations. The `platform-schemagov` image is published amd64-only; without the flag the
  schema-pull and validate steps silently chose the wrong architecture on Apple Silicon.

### Added — E2E suite wired into CI

- **`validate-test.yml`'s `test` job now runs `make test-e2e`** (`test/e2e/`, `-tags=e2e`)
  after the existing race+coverage step. Fully self-contained via Postgres/LocalStack
  testcontainers — no external dependency beyond Docker, same as the existing
  postgres/integration suites. A failure here now blocks `trivy`/`smoke`/`push`/release
  exactly like the race detector and coverage gate already do. `TestE2E_EventPublishing_GlueEncoding`
  self-skips (LocalStack Community has no Glue API) — expected, not a failure.
- **Fixed a real bug found while validating this wiring:** `TestE2E_All18APIs_1By1_WithSQSVerification`
  never set `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, unlike its sibling e2e tests
  (`TestE2E_SNSFilterPolicies_QueueRouting`, `TestE2E_DLQ_PoisonMessage_E2E13`). Without
  them the AWS SDK's default credential chain fell through to EC2 IMDS, which timed out
  against `169.254.169.254` on every SNS publish attempt — the outbox runner retried
  silently (no `Warn`/`Error` log, since the runner only logs poll-cycle failures, not
  per-message publish failures) and every step's SQS-delivery assertion failed. Fixed by
  adding the same `t.Setenv` calls. Also switched the test's outbox runner to its own
  pool (no `GUCProvider`) and to polling `runner.Ready()` instead of a fixed sleep before
  issuing requests, matching `TestE2E_SNSFilterPolicies_QueueRouting`'s established
  pattern — belt-and-suspenders, not itself the fix for the credential issue.
- **`README.md`/`.claude/operations.md`/`ARCHITECTURE.md`** updated to describe the new
  CI step and document `TestE2E_All18APIs_1By1_WithSQSVerification` (previously undocumented).

### Fixed — Outbox retention conflated with dedup-ledger TTL; observability/library-boundary gaps

- **Outbox pruning used `PROCESSED_EVENTS_TTL_DAYS` instead of its own retention setting.**
  `runMaintenanceSweep` (`cmd/server/main.go`) called `runner.PrunePublished` with the SQS
  consumer's dedup-ledger TTL — a value with no relationship to how long published
  `outbox_events` rows should be kept. Added a dedicated `OUTBOX_RETENTION_DAYS` env var
  (default `8`, documented in `README.md`/`.claude/operations.md`, wired into
  `.env-example` and `deploy/helm/values.yaml`) and pass it to `PrunePublished` instead.
- **`cmd/reconciler/main.go` never wired Postgres pool/query metrics onto gincommon's
  registerer**, unlike `cmd/server`. Added `pgmetrics.InitWithRegisterer(serviceName,
  buildVersion, gincommon.MetricsRegisterer())` so the reconciler's DB metrics are
  collected the same way the server's are.
- **Logs could silently bypass the gincommon-backed sink.** `internal/core/service/logging.go`'s
  `contextLogger` fell back to `slog.Default()` (writing to stderr via Go's stdlib `log/slog`,
  not through `platform-gincommon`) whenever a service was constructed without `WithLogger`.
  Removed the fallback — a nil logger is now a true no-op, matching `iam-org-membership`'s
  convention. Production wiring always calls `WithLogger` with gincommon's `logger.NewLogger`,
  so this only changes behavior for services built without it (mostly tests).
- **Duplicate local interfaces removed** in favor of the single `internal/core/port` versions:
  `service.TxRunner` (`internal/core/service/helpers.go`) and `postgres.Logger`
  (`internal/adapter/outbound/postgres/logger_adapter.go`) were structurally identical
  to `port.TxRunner`/`port.Logger` and are now just that type directly.
- **`internal/adapter/outbound/eventbus/codec.go` defined its own `NoopCodec`**, duplicating
  `platform-events/pkg/events.NoopCodec` byte-for-byte. Removed the local type; every call
  site (production and tests) now uses `events.NoopCodec` directly.

### Changed — Local dev AWS emulator swapped from LocalStack to floci

- **`docker-compose.yml`'s `localstack` service replaced by `floci` + a new `floci-ui`**
  web console (`http://localhost:4503`), matching the swap `iam-org-membership` and
  `iam-delegation` already made. floci is an open-source (MIT), always-free drop-in
  LocalStack replacement that includes Glue Schema Registry in its free tier — local dev
  now exercises the real `GlueCodec` wire format by default instead of falling back to
  `NoopCodec`. `.env-example` now defaults `GLUE_REGISTRY_NAME=iam-events` /
  `GLUE_REGISTRY_ARN` to real values and no longer has `LOCALSTACK_AUTH_TOKEN`;
  `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` changed from `localstack`/`localstack` to
  `test`/`test` (floci's compat image convention).
- **`docker-compose.pro.yml` deleted** — no longer needed; floci needs no Pro-tier split
  to get Glue.
- **`scripts/init-localstack.sh` renamed to `scripts/init-floci.sh`** and rewritten
  against the plain `aws` CLI (floci's compat image, not `awslocal`) — same S3 bucket,
  SNS topic, fan-out queues, and Glue registry topology as before.
- **`Makefile`'s `docker-up-pro` target removed.** `make docker-up` now starts
  `floci`/`floci-ui` alongside Postgres/PgBouncer/Valkey.
- Not changed: `test/fixtures/localstack.go`/`localstack_snssqs.go` and the e2e/postgres
  testcontainers suites, which pull `localstack/localstack:3` directly via
  testcontainers-go for CI — a separate concern from the `make docker-up` local dev
  stack. No production code, API, or event schema changed.

### Added — Test coverage expansion, internal availability route documented

- **New unit tests raising statement coverage** across several previously-thin packages:
  `WithLogger` setter coverage for `availability_service`, `llm_context_service`,
  `preferences_service`, `provisioning_service`, `signature_erasure_service`, and
  `user_service`; `internal/adapter/inbound/http/middleware_coverage_test.go`; a white-box
  `internal/adapter/outbound/eventbus/validating_codec_internal_test.go`; a white-box
  `internal/adapter/outbound/postgres/scan_helpers_test.go`; and a large new
  `test/unit/handler` suite (`coverage_gaps_zero_percent_test.go`,
  `coverage_remaining_gaps_test.go`) plus a new e2e `test/e2e/all_apis_sqs_test.go`. No
  production behavior changed — test-only additions.
- **`AvailabilityHandler.InternalPutAvailability`** (`internal/adapter/inbound/http/availability_handler.go`)
  — a thin, swaggo-annotated wrapper around the existing `PutAvailability` handler, added
  purely so `PUT /internal/users/{id}/availability` (an iam-system–gated route that already
  existed in `router.go`, wired to `PutAvailability` directly) shows up in the generated
  Swagger docs under the Internal tag — it was previously undocumented there.
  `docs/swagger/*` regenerated to match.
- **`test/unit/s3/lld_v10_test.go` renamed to `object_store_test.go`** — Go test-file naming
  convention, no content change beyond the rename.

### Fixed — go-arch-lint config drift (parallel to the `apispec`/`glueformat` fix below)

- Independently registered the `api` package (as `api_spec`) and `internal/glueformat` as
  `.go-arch-lint.yml` components on this branch, before it merged the equivalent fix already
  on `main` (which named the same package-embed component `apispec`) — the merge kept this
  branch's `api_spec` name; both fixes are functionally identical, just named differently.

### Security

- **`.env-example`'s `LOCALSTACK_AUTH_TOKEN` had a real token value accidentally committed** —
  replaced with an empty placeholder. This only scrubs the current file; the prior value
  remains in git history and should be rotated if it was ever a live token.

### Fixed — schema-gov extract drift (missing consumed-event schema file)

- **`internal/eventschema/tenant_offboarded.json` was missing**, failing CI's
  `schema-gov extract --check`. `schema-gov` extracts a schema file for every message in
  `api/asyncapi.yaml` — published or consumed, no filter — so this service's *consumed*-only
  `TenantOffboardedPayload` (produced by `iam-realm-provisioner`) needed a file too.
- **Widened `TenantOffboardedPayload` in `api/asyncapi.yaml`** to match the real owner's fields
  (`tenant_id`, `realm`, `export_s3_key`, `offboarded_at` — was `tenant_id` only) before
  generating the file, since `schema-registry.yml`'s `register` step pushes every file in
  `internal/eventschema/` to the shared `iam-events` Glue registry unconditionally — an
  as-extracted stub would have pushed an incomplete, competing definition of a schema this
  service doesn't own. Kept `additionalProperties: true` per `schema-gov validate`'s Pass 5
  open-schema guard (platform-wide rule, no `false` allowed) — `iam-realm-provisioner`'s own
  `asyncapi.yaml` currently uses `false` there, which is a bug on their side, not replicated
  here.
- **No Go code changes** — `tenant_offboarded.json` is not `go:embed`'d; `eventschema.ByEventType`
  only covers this service's own four published events. See LLD rev 0.48.

### Fixed — go-arch-lint cross-adapter dependency violations

- **`.go-arch-lint.yml` had drifted from the actual package layout** and CI's `go-arch-lint` job
  started failing: `api/embed.go` was never registered as a component, and two real cross-adapter
  import edges had crept in as the codebase grew (`adapters_inbound` importing `adapters_outbound`,
  and one `adapters_outbound` member importing another — both forbidden by the archfile). Fixed as
  code changes, not linter suppressions, mirroring the equivalent fix already shipped in
  `iam-org-membership`.
- **New `internal/glueformat` package** — the Glue wire-format header logic (`PrependHeader`/
  `StripHeader`) extracted out of `eventbus/codec.go`, plus `glueformat.DecodeCodec` replacing
  `eventbus.GlueDecodeCodec` (see the "Added" entry above). The inbound SQS consumer
  (`user_event_consumer.go`) now depends on this no-internal-deps leaf package instead of the
  outbound `eventbus` package.
- **`internal/core/port/tx_runner.go` now owns `WithTx`/`TxFromContext`** (the `pgx.Tx` context
  accessor), moved out of `internal/adapter/outbound/postgres/db.go` — `postgres.WithTx`/
  `TxFromContext` remain as thin re-exports for existing call sites. `eventbus.Publisher.Enqueue`
  now calls `port.TxFromContext` directly instead of importing the `postgres` package.
- **New `apispec` component** (`in: api`) added to `.go-arch-lint.yml`, matching
  `iam-org-membership`'s naming, so `internal/adapter/inbound/http/asyncapi.go`'s embed of
  `api/embed.go` is a recognized dependency rather than an untracked import.
- No schema/API/event *behavior* changed anywhere in this fix — only package locations. See LLD
  rev 0.47.

### Changed — Event type names migrated to PascalCase (breaking wire-format change)

- **`user.provisioned` → `UserProvisioned`, `user.updated` → `UserUpdated`, `user.availability.changed` → `UserAvailabilityChanged`, `user.deleted` → `UserDeleted`.**
  Closes a divergence from the HLD's own Event Catalog (§9.4), which has always specified
  PascalCase for every event on the platform including this service's own four, and from every
  sibling IAM service's actual convention (`iam-delegation`'s `DelegationStarted`,
  `iam-realm-provisioner`'s `TenantOffboarded`) — all of which use the HLD's PascalCase name
  verbatim, with no translation layer. This service was the only one that deviated, publishing a
  different string as the wire-level `type`/SNS `EventType` value and translating it to PascalCase
  only at the Glue API boundary. Undertaken now, while this service remains undeployed — this
  becomes a breaking change requiring dual-publish/consumer-migration the moment a real deployment
  or a real consumer exists.
- **Removed `domain.GlueSchemaName(eventType)`** (`internal/core/domain/events.go`) — the event
  type constant IS the Glue schema name now, no translation, matching `iam-delegation`'s
  `domain.event.go` convention. `GlueCodec.fetchVersionID` (`internal/adapter/outbound/eventbus/codec.go`)
  passes the event type directly to `SchemaId.SchemaName`.
- **`internal/eventschema/schemas.go`'s `ByEventType` map** re-keyed to the PascalCase constants.
- **`api/asyncapi.yaml`** updated throughout: `info.description`'s naming-convention text, all four
  messages' `EventType` message-attribute `value:` fields, every SNS filter-policy list, the
  `EventEnvelopeBase.type` enum and its `x-enum-descriptions` keys.
- **`scripts/init-localstack.sh`** — SNS subscription filter policies for `user-authz-q`/`user-wf-q`.
- **`scripts/patch-swagger-extensions.py`** — the `x-events` Swagger extension's per-event `type`
  values and cross-referencing filter strings.
- **Tests updated**: every literal event-type-string assertion across
  `test/unit/eventbus/`, `test/unit/events/`, `test/unit/user_service/`, `test/e2e/`, and
  `test/fixtures/` now uses the PascalCase form. `test/unit/domain/glue_schema_name_test.go` deleted
  (tested the now-removed `GlueSchemaName` function).
- **Docs**: LLD rev 0.46, `ARCHITECTURE.md` (including three mermaid diagrams — one of which
  mistakenly conflated this service's own `UserUpdated` event with Keycloak's unrelated external
  webhook naming during a first-pass mechanical find/replace; caught and corrected before commit),
  `README.md`, `.claude/*.md`. No schema/API *payload* shape changed — only the `type` string and
  the Glue schema name.
- **Cross-service audit (follow-up):** checked every sibling IAM repo for a dependency on the old
  wire value. `iam-delegation` hardcoded `domain.EventUserUpdated = "user.updated"` for its
  delegate-disabled cascade (Bug 2/DLG-D26) — updated to `"UserUpdated"` in the same pass (that
  repo's LLD rev 2.11), since its still-unprovisioned SNS subscription would otherwise have gone
  live already broken. `iam-authz-enrichment` already hardcoded PascalCase in its own consumer and
  `api/asyncapi.yaml` — that integration was silently broken *before* this migration (expecting a
  value this service never sent) and is fixed as a side effect; no changes needed there.
  `iam-org-membership`, `iam-realm-provisioner`, `iam-catalog-admin`, `iam-group-mapping`, and
  `iam-tender-acl` have no dependency on any of these event types.

### Added — Multi-consumer idempotency store, inbound Glue decoding, consumer metrics

- **`port.IdempotencyStore` replaced by `port.ProcessedEventsStore`, generalized from a single
  hardcoded consumer to an explicit `consumer` parameter.** `IsProcessed`/`MarkProcessed` now take
  `(ctx, consumer domain.ProcessedEventsConsumer, eventID string)` instead of
  `(ctx, eventID uuid.UUID)` — `event_id` was always stored as `text`, so the UUID typing was never
  load-bearing. New `domain.ProcessedEventsConsumer` string type with
  `ConsumerTenantLifecycle = "user_event_consumer"` (the legacy wire value,
  kept so existing `processed_events` rows stay valid across deploys) and a
  `postgres.DefaultProcessedEventsConsumer()` accessor. New `internal/core/port/tx_runner.go`
  formalizes the `TxRunner` interface `postgres.TxRunner` already implemented informally.
- **New `MarkProcessedInTx(ctx, tx, consumer, eventID)`** — records the
  dedup row inside a caller-supplied transaction, so a future handler that
  needs to commit its dedup marker atomically with a business write (the
  `iam-org-membership` EVT-14 pattern) can join an existing tx instead of
  opening its own. `MarkProcessed` is now a thin wrapper over it. A new
  `internal/adapter/inbound/consumer/dedup.go` extracts this alongside `skipDuplicate`/`ackUnknown`
  as shared helpers so a future second consumer doesn't reimplement the check-then-act,
  mark-last pattern; `user_event_consumer.go` was restructured from a free function into a
  `UserEventConsumer{scrubber, dedup, tx, log}` struct with a `Handle` method built on top of them.
- **New `eventbus.GlueDecodeCodec`** — a decode-only `events.Codec` with no
  Glue client, registry name, or schema names; stripping the 18-byte Glue
  wire header is fully self-describing. Wired into the SQS consumer via
  `events.WithConsumerCodec(eventbus.GlueDecodeCodec{})` so inbound events
  from other Glue-encoding publishers (e.g. `iam-realm-provisioner`'s
  `TenantOffboarded`) decode correctly regardless of this service's own
  publish-side `GLUE_REGISTRY_NAME` configuration. `GlueCodec.Decode` and
  the new codec now share a `stripGlueHeader` helper.
  ***Moved** in a later pass — see "Fixed — go-arch-lint cross-adapter dependency violations"
  below — to `internal/glueformat.DecodeCodec`; same behavior, new package.*
- **Two new Prometheus counters**: `iam_processed_events_duplicates_total{consumer}`
  (incremented when the idempotency pre-check finds an already-processed
  event — IDEMP-4) and `iam_unknown_event_acknowledged_total{consumer, event_type}`
  (incremented when an inbound event has no registered handler and is
  acknowledged without processing, previously logged at `Warn` with no
  metric — the log level for this case is now `Info`, since an
  unrecognised-but-expected event type on a co-produced topic is normal
  forward-compat behavior, not a warning condition).
- **`events.WithConcurrency(concurrency)` and an explicit `Region`** added to
  the SQS consumer's `SQSConfig`.
- **New `internal/adapter/inbound/consumer/guc.go`** — extracts the
  `withTenantGUC` helper (binds a synthetic `iam-system` GUC for a target
  tenant) out of `user_event_consumer.go`, consolidating the pattern for
  reuse by future event handlers on this consumer.
- **New `postgres.SystemPoolConfig(dsn, log)`** helper centralizing the
  BYPASSRLS system-pool config shared by `cmd/server/main.go` and
  `cmd/reconciler/main.go` — forces `PGBouncerMode: true` unconditionally
  (the system pool has no `GUCProvider` and always connects through
  PgBouncer in production; the Go zero-value `false` would silently leave
  it on extended protocol and default `MinConns` to 2, breaking
  transaction-pooling deployments). `cmd/reconciler/main.go` previously
  built this config inline without forcing `PGBouncerMode`.
- **Metrics registry wiring**: `cmd/server/main.go` now explicitly passes
  the same `prometheus.Registerer` gincommon's HTTP metrics use to
  `platform-events`' `events.InitWithRegisterer` and
  `platform-pgcommon/pkg/pgmetrics`' `InitWithRegisterer`, so outbox/consume
  metrics and `pgcommon_*` pool/query instruments land on the same registry
  as gincommon and this service's own business counters instead of an
  implicit/separate one.
- `cmd/reconciler/main.go` now calls `gincommon.Shutdown(log)` on exit. It also defaults `APP_NAME`
  to `iam-user-profile-reconciler` (was `iam-user-profile`, colliding with `cmd/server`'s own
  default) and wraps its run in an OTel span, matching `iam-realm-provisioner`'s reconciler
  convention.
- **`eventbus.Validator` interface and `SchemaValidator` type (`validator.go`) replaced by
  `validating_codec.go`'s `ValidatingCodec`** (type-aliased as `SchemaValidator` so the name stays
  valid in prose/docs). It implements `events.Codec` directly and wraps `inner` (always `NoopCodec`
  at enqueue time), so `eventbus.Publisher.Enqueue` now calls `codec.Encode` purely for its
  validation side effect and discards the returned bytes — the *original* payload is what gets
  marshaled into the envelope. `cmd/server/main.go`'s codec/publisher construction was factored into
  a new `cmd/server/wiring.go` (`buildGlueCodec`, `buildSNSPublisher`); the enqueue-time codec
  (`ValidatingCodec`→`NoopCodec`) and the SNS-publish-time codec (real `GlueCodec` when
  `GLUE_REGISTRY_NAME` is set) are built and passed separately — never to be swapped. New
  `eventschema.ByEventType` map is the single source both codecs' schema lists derive from, so
  adding a new event type no longer needs a second registration step in `eventbus/`.
- **`consumer.New` now takes `eventcfg.SQSConfigEnv`** (`platform-events/pkg/config.LoadSQS()`)
  instead of a bare queue-URL string with hand-parsed `SQS_CONCURRENCY` — `SQS_MAX_MESSAGES`/
  `SQS_WAIT_SECONDS`/`SQS_VISIBILITY_TIMEOUT` are now also env-driven (previously hardcoded
  `MaxMessages: 10, WaitSeconds: 20`, no visibility-timeout override). Added to `.env-example` and
  `deploy/helm/values.yaml`'s `env:` block.

### Changed — Migrations consolidated to a single file

- **`internal/adapter/outbound/postgres/migrations/000002_indexes` through `000006_signature_version_id`
  removed.** The entire schema — extensions, ENUM types, `app_tenant_id()`, all seven tables, every
  index, trigger functions/attachments, RLS (`log_rls_violation`/`rls_check_tenant`/policies), and the
  `admin_readonly` role — now lives in a single `000001_schema.up.sql` / `.down.sql` pair. This service
  has never been deployed, so there was no rolling-upgrade history across the six files worth
  preserving. Verified round-trip (`up` then `down`) against a real PostgreSQL 16 container (clean
  apply, clean teardown, no leftover tables/functions/types) and the full `test/postgres` suite
  (`TestRLSPolicyEnforcement`, `TestRLSOnAvailability*`, `TestRLSForceEnabledOnTenantTables`,
  `TestAppRoleLacksBypassRLS`) passes unchanged against it. `docs/lld/iam-lld-user-profile.md` (rev
  0.40) and every `.claude/`/README/ARCHITECTURE citation of the old per-concern filenames or their
  line numbers were updated to match.

### Fixed — Stale delegation-ownership references (Org & Membership → Delegation Service)

- **`api/asyncapi.yaml`, `ARCHITECTURE.md`, `README.md`, `docs/lld/iam-lld-user-profile.md` (rev 0.41),
  and the `.claude/` reference docs corrected: delegation is owned by the standalone Delegation Service
  (`iam-delegation`), not Org & Membership.** Delegation was extracted from `iam-org-membership` into
  its own service (ADR-0008 Option C) — confirmed against `iam-delegation`'s own README/CLAUDE.md: it
  owns the `delegations`/`delegation_tenant_settings` tables, calls this service's endpoint #18
  (`PUT /internal/users/:id/availability`, DLG-6), and publishes `DelegationStarted`/`DelegationEnded`
  to its own `iam.delegation.events` topic (not `iam.membership.events`) — but several docs in this
  repo still described Org & Membership as the OOO-with-delegation coordinator. No schema/API/event
  *behavior* changed — this service's own endpoint #18 semantics are identical regardless of which
  service calls it; this was a documentation-only correction.

### Fixed — Future-dated OOO no longer activates immediately (cross-service, with `iam-delegation`)

- **`PUT /internal/users/:id/availability` with an `ooo_from` genuinely in the
  future used to flip `status` to `ooo` immediately** — a caller (notably
  the Delegation Service creating a delegation with a future `starts_at`)
  would see the delegator marked OOO, and its delegate start receiving
  routed work, before the leave actually began. `SetAvailability` now keeps
  the caller's *current* status when `ooo_from` is more than clock-skew
  tolerance in the future, persisting the OOO window fields (`ooo_from`,
  `ooo_until`, `delegate_id`, `note`) without flipping `status` yet. A new
  `ActivatePendingOOOAtomic` sweep, run every tick alongside the existing
  `SweepExpiredOOO` (`runOOOSweep` in `cmd/server/main.go`), flips
  `status → ooo` in a single `UPDATE` once `ooo_from` is reached — the same
  statement also handles the case where the service was down through an
  entire OOO window (`ooo_until` already past by the time the row is
  picked up): it clears the stale scheduling fields instead of activating
  a window that already ended. Exposed to the core layer as an optional
  `port.OOOActivator` capability interface (not a new required method on
  `AvailabilityRepository`, to avoid touching every hand-rolled test fake
  that implements it) — `AvailabilityService.ActivatePendingOOO` type-
  asserts for it and no-ops if the repository doesn't implement it. A
  partial index (`user_availability_ooo_activation_idx`, in `000001_schema`) on
  `(ooo_from) WHERE status <> 'ooo' AND ooo_from IS NOT NULL`. This service
  now defers the status flip regardless of what any caller requests — see
  `iam-delegation`'s `CHANGELOG.md`/`ARCHITECTURE.md` (DLG-D25) for the
  counterpart fix, which independently defers `DelegationStarted` and the
  `SetAvailability` call itself until `starts_at` is reached.

### Fixed — Inbound-delegate sweep published a hardcoded `available` status (Bug 2, cross-service with `iam-delegation`)

- **When a delegate was disabled or soft-deleted, the `UserAvailabilityChanged`
  event published for each affected delegator hardcoded `status: "available"`**
  instead of reading the delegator's actual row — an OOO delegator whose
  delegate got disabled was reported as `available` with no `ooo_from`/
  `ooo_until`, even though they were still genuinely OOO and their `delegate_id`
  pointer had simply been cleared. Root cause: `sweepInboundDelegatesTx`
  built the event from a synthetic `domain.Availability{Status:
  AvailabilityAvailable}` rather than the row `ClearInboundDelegates` had
  just updated. Fixed by changing `ClearInboundDelegates`'s `UPDATE ...
  RETURNING` to return each affected delegator's full, actual availability
  (status/ooo_from/ooo_until/note, delegate_id now nil) instead of bare
  `user_id`s — `port.AvailabilityRepository.ClearInboundDelegates` now
  returns `[]*domain.Availability`, not `[]uuid.UUID` — and building the
  event directly from that real data. Affects both call sites that share
  `sweepInboundDelegatesTx`: `PatchIdentity` (status→disabled) and
  `SoftDelete`.
- **`UserUpdatedPayload` gained an optional `status` field** — previously
  `changed_fields` could say status changed but never what it changed *to*,
  which left any consumer needing to react to a specific status value (e.g.
  "disabled") with no way to do so from this event alone. Populated
  conditionally, mirroring the existing `email` field's pattern. Additive
  and backward-compatible (`additionalProperties: true` on
  `UserUpdatedPayload` in both `api/asyncapi.yaml` and
  `internal/eventschema/user_updated.json`). See `iam-delegation`'s
  `CHANGELOG.md`/`ARCHITECTURE.md` for the Delegation Service side of Bug 2,
  which consumes this new field to end delegations for a disabled delegate.
- **Bug 2a follow-up (no further changes needed on this side):** the wider
  "nobody handles the work" scenario (Sharmila OOO, Priya disabled, no valid
  handler) traced to four sub-gaps across three services. The two attributed
  to this service — the incorrect availability status above, and the
  Delegation Service never ending the affected grant — are both closed by
  this fix and `iam-delegation`'s DLG-D26/DLG-D27 (a new
  `DelegationEscalationRequested` event notifying tenant_admin/tenant_owner).
  The remaining gap — Workflow Service has no fallback when a delegate
  becomes unavailable during an active OOO window — is a separate
  repo/team this session has no code access to; it is documented as a known
  cross-team dependency in `iam-delegation`'s LLD §11.5b, not addressed here.

### Test — Cross-service contract guard (`ValidateOOOWindow` requires `ooo_until` whenever `status=ooo`)

- Found during a production-readiness review that `iam-delegation`'s internal call for creating
  an **open-ended** delegation (no `ends_at`, a first-class case — DLG-4 Extend and its
  review-cron exist only to serve open-ended delegations) sent `status: "ooo"` with no
  `ooo_until` at all. `ValidateOOOWindow` (unchanged — this service's contract was always
  correct) unconditionally rejects that combination with 422 on **both** the public and internal
  `PUT .../availability` routes (one shared handler, `availability_handler.go`), so every
  open-ended delegation create was silently failing in production. Confirmed live (not by
  inspection) with a new test,
  `TestPutAvailability_OOO_NoUntil_IamSystemCaller_ReproducesOpenEndedDelegationCreateFailure`,
  which drives the real handler — not a fake — with an `iam-system`-role request shaped exactly
  like `iam-delegation`'s actual HTTP client output, and observes the real 422 before any fix
  existed. The fix landed entirely on `iam-delegation`'s side (see its matching CHANGELOG entry,
  DLG-D29) — this test now stays as a permanent guard on this service's own validation contract,
  not a marker expected to flip.

### Changed — Metrics moved to a dedicated port

- **`/metrics` no longer shares the API's gin router/port (`APP_PORT`, 8080)** — it now serves
  from a second, independent `http.Server` on its own port (`METRICS_PORT`, default `9090`),
  mirroring `iam-org-membership`'s and `iam-tender-acl`'s identical split. Previously a
  `NetworkPolicy` grant for the monitoring namespace (`networkPolicy.metricsIngress`) had to open
  the *same* port the tenant-facing/gateway API used, since NetworkPolicy filters by port, not
  path — meaning any pod matching that selector had L3/L4 reach to the whole API surface, not
  just `/metrics`. The split closes that gap: `networkpolicy.yaml`'s `metricsIngress` rule now
  targets `service.metricsPort` exclusively.
- `deploy/helm/values.yaml`: added `service.metricsPort: 9090` and `env.METRICS_PORT`;
  `deployment.yaml`/`service.yaml` now declare a second `metrics` container/service port;
  `servicemonitor.yaml`'s endpoint now scrapes the `metrics` port instead of `http`.
  `Dockerfile` now `EXPOSE`s both `8080` and `9090`.

### Changed — Glue encoding moved from outbox-enqueue to SNS-publish time

- **Bumped `platform-events` v1.3.x → v1.4.0.** Adopts the new `events.WithCodec` /
  `events.WithConsumerCodec` publisher/consumer hooks (`pkg/events/publisher.go`,
  `pkg/events/codec.go`) so wire-format encoding of an envelope's payload happens
  immediately before SNS publish, not at outbox-enqueue time.
- **Glue Schema Registry encoding now happens at SNS-publish time, not at
  outbox-enqueue time.** `internal/adapter/outbound/eventbus/codec.go`'s
  `GlueCodec` and `NoopCodec` now implement `events.Codec` directly (`Encode` takes
  `json.RawMessage`; both gained a `Decode` method for interface completeness) and
  are wired into `cmd/server/main.go`'s `events.NewSNSPublisher(..., events.WithCodec(rawCodec))`
  call, rather than into the outbox publisher. `outbox_events.payload` now always
  contains plain, schema-validated JSON — never a Glue-encoded binary header —
  regardless of whether `GLUE_REGISTRY_NAME` is set. This resolves the
  architectural limitation where `GlueCodec`'s binary 18-byte header broke
  `outbox_events.payload` (JSONB) under `PGBouncerMode`.
- **Removed the `main.go` startup panic** that forbade `GLUE_REGISTRY_NAME` and
  `PG_BOUNCER_MODE=true` from being set simultaneously — the conflict no longer
  exists, since Glue encoding never touches the transactional outbox.
  `GLUE_REGISTRY_NAME` can now be safely set in every environment, including
  production (where Helm defaults `PG_BOUNCER_MODE=true`).
- **Renamed `ValidatingCodec` → `SchemaValidator`**
  (`internal/adapter/outbound/eventbus/validating_codec.go` →
  `.../validator.go`). It no longer wraps or delegates to a wire-format `Codec` —
  it only validates a payload against its registered JSON Schema via the new
  `Validate(ctx, eventType, payload) error` method (previously a three-return
  `Encode` that delegated to an inner codec). `NewValidatingCodec(inner)` →
  `NewSchemaValidator()` (no `inner` argument).
- **`eventbus.Publisher`** now depends on a narrow `Validator` interface
  (`Validate(ctx, eventType, payload) error`) instead of the local `Codec`
  interface (removed — `Publisher` and `GlueCodec`/`NoopCodec` now use
  `platform-events/pkg/events.Codec` directly where a codec is still needed).
  `Publisher.Enqueue` no longer sets `SchemaID` on the envelope at enqueue
  time — the SNS publisher's configured `events.Codec` sets it at publish time.

## [0.1.0] - 2026-07-29

First tagged release. `v0.1.0` is the first version tag this repo has
actually pushed.

### Changed — dependency bumps & test/tooling fixes

- **`platform-pgcommon` v1.1.1 → v1.1.2, `platform-gincommon` v1.2.0 → v1.2.1,
  `platform-events` v1.3.0 → v1.3.1.** All three close outstanding
  `govulncheck` findings (Go toolchain, `golang.org/x/text`, `grpc`).
  `platform-events` v1.3.1 additionally fixes `OutboxRecord.Payload`'s
  `[]byte`/JSONB encoding mismatch under `PGBouncerMode` (SQLSTATE 22P02) at
  the source.
- **New `test/postgres/outbox_pgbouncer_test.go`** — regression test that
  exercises `eventbus.Publisher.Enqueue` against a real Postgres with
  `PGBouncerMode: true` (`pgx.QueryExecModeSimpleProtocol`), the one protocol
  mode no existing test covered. Verified it reproduces the SQLSTATE 22P02
  failure when `insertEnvelope`'s payload param is reverted to `[]byte`.
- **Fixed `TestE2E_DLQ_PoisonMessage_E2E13`** — LocalStack evaluates a queue's
  `RedrivePolicy` lazily, only when a receive is next attempted against the
  source queue, unlike real AWS SQS's background sweep. The test now resets
  visibility after every attempt (including the last) and issues one explicit
  receive to trigger the evaluation before checking the DLQ.
- **`make test-smoke`** now builds `iam-user-profile-ci-test` locally first
  (mirroring CI's `smoke` job) instead of failing with "No such image" —
  the script only inspects/runs an already-built image, it never makes an
  HTTP request.

Aligns implementation with LLD v10 (iam-lld-user-profile-v10-updated). All
changes are grouped by the LLD sign-off item (§16 C) they resolve, followed by
non-C-item alignment work.

### Added — resolved sign-off items

- **C5 (J1) — inbound delegate-pointer sweep on delete/disable.**
  `AvailabilityRepository.ClearInboundDelegates(tenantID, targetUserID)` walks
  `user_availability` and nulls every `delegate_id` pointing at the target,
  returning the affected user IDs. `ProvisioningService.SoftDelete` and
  `PatchIdentity` (when status transitions to `disabled`) call
  `sweepInboundDelegates`, which emits `UserAvailabilityChanged` per delegator
  and invalidates their `up:user:{tenant}:{delegator}` cache keys. New partial
  index `idx_user_avail_delegate` on `(tenant_id, delegate_id) WHERE
  delegate_id IS NOT NULL` (migration 000023) supports the sweep query.

- **C7 (J3) — provisional-user staleness alert.** New Prometheus gauge
  `iam_provisional_users_stale` + alert `IAMUserProfileProvisionalUsersStale`
  in `deploy/helm/templates/prometheusrule.yaml`. Non-zero for 15 minutes
  → warn.

- **C9 (K1) — delegator cache eviction after sweep.**
  `sweepInboundDelegates` iterates the `RETURNING user_id` result set and
  post-commit issues `cache.Delete(up:user:{tenant}:{delegator},
  up:llmctx:{tenant}:{delegator})` for each delegator — the missing piece from
  the earlier J1 fix that left stale "delegating to Deleted user" projections
  for up to the 300s TTL.

- **C10 (K2) — durable version-complete GDPR signature erasure.** New column
  `users.signature_erasure_pending BOOLEAN` (migration 000023, partial index
  `idx_users_sig_erasure` on `(id, tenant_id) WHERE
  signature_erasure_pending = true`) set transactionally in
  `user_repository.SoftDelete` whenever `signature_key` was non-null. The
  previous best-effort `objectStore.Delete` call is removed. New standalone
  binary `cmd/reconciler` walks the pending set, deletes every S3 version +
  delete marker via `ObjectStore.DeleteAllVersions` (uses
  `ListObjectVersions` + batched `DeleteObjects`), and clears the flag only on
  confirmed erasure. Runs as a Kubernetes CronJob every 5 minutes
  (`deploy/helm/templates/signature-erasure-cronjob.yaml`; the Dockerfile now
  bakes the `reconciler` binary alongside the server). Two new metrics:
  `iam_signature_erasure_pending` (gauge) + `iam_signature_erasure_failed_total`
  (counter), each with a page-level alert.

- **C11 (L1) — field-level phone minimization on cross-user reads.** New
  helper `canSeePhone(rc, targetUserID)` in
  `internal/adapter/inbound/http/user_handler.go`. `toUserResponse` now takes
  a `showPhone bool` parameter; phone is emitted only when the caller is self
  or holds `tenant_admin` / `tenant_owner`. Applied to `GET /users/:id`, the
  self-provision path, `POST /users:batch`, and `PATCH /users/:id`. Internal
  iam-system handlers pass `showPhone=true` since they operate on behalf of
  authorised services.

- **C12 (L2) — IdP recency guard on `PATCH /internal/users/:id`.** New nullable
  column `users.last_idp_sync_at TIMESTAMPTZ` (migration 000023). New DTO field
  `PatchIdentityRequest.event_time`; `PatchIdentityInput` gained a matching
  `EventTime *time.Time`. `ProvisioningService.PatchIdentity` now returns
  `PatchIdentityResult{User, Skipped}` — when `event_time <=
  users.last_idp_sync_at` the request is a 200 no-op and no `UserUpdated`
  event fires. New counter `iam_stale_idp_sync_skipped_total` +
  `IAMUserProfileStaleIdpSyncSpike` alert. Applied event_time is stamped via
  `UserRepository.TouchLastIdpSync` in the same transaction that persists the
  update.

### Added — non-C-item LLD alignment

- **§4.3 RLS hardening (migration 000024).** `rls_check_tenant` now `STRICT`
  + `SET search_path = public`; distinguishes `missing_or_invalid_guc` from
  `cross_tenant_access` (previously both bucketed as `missing_guc`).
  `rls_violation_log` gains forensic columns `user_id`, `session_role`,
  `client_addr`, `application_name`, `query_text` (default via
  `session_user` / `inet_client_addr()` / `current_setting('application_name',
  true)`), plus partial dedup index `idx_rls_violation_log_dedup`.
  `log_rls_violation` captures `current_query()` into the new `query_text`
  column. New metric `iam_rls_violations_total{violation_type}` (counter,
  scraped every 5m by `runRLSViolationExporter` in `cmd/server/main.go`).
  Alerts: `IAMUserProfileRLSCrossTenantAccess` (no `for:` — pages on first
  occurrence), `IAMUserProfileRLSMissingGUC` (warn on 10m sustained rate).

- **§4.5 sync_primary_email trigger.** Now `AFTER INSERT OR UPDATE OF
  is_primary, email, deleted_at` with a `WHEN` guard on
  `IS DISTINCT FROM OLD.*` (migration 000024) so idempotent maintenance
  UPDATEs no longer fire the mirror-to-users write.

- **§4.2 miscellaneous alignments (migration 000023).**
  `user_notification_preferences.created_at` added (LLD §4.2:383).
  `chk_ooo_window` relaxed from `>` to `>=` to permit zero-length windows
  per LLD §4.2:498.

- **§7.3.1 Glue Schema Registry mapping.** Domain event types (dot-notation)
  are translated to PascalCase schema names at the AWS API boundary via
  `domain.GlueSchemaName` (`user.provisioned` → `UserProvisioned`, etc.).
  `GlueCodec.fetchVersionID` uses it before every `GetSchemaVersion` call.
  `scripts/init-localstack.sh` was updated to register under PascalCase too so
  local dev matches production. New `make schema-verify` target checks each
  expected name is present in the target registry pre-deploy.

- **§10.3 presign PUT bound to size.** `ObjectStore.PresignPut` gained a
  `byteSize int64` parameter and binds `ContentLength` into the presigned URL
  so S3 rejects oversized uploads at the edge. `PresignRequest.byte_size`
  (required, 1..1_048_576) added to the DTO.

- **§11.2 metrics catalogue** — five new Prometheus series:
  `iam_stale_idp_sync_skipped_total`, `iam_provisional_users_stale`,
  `iam_signature_erasure_pending`, `iam_signature_erasure_failed_total`,
  `iam_rls_violations_total`. All registered in
  `internal/adapter/outbound/metrics/business.go` with `iam_` prefix
  disambiguated by Prometheus `job` label per C8.

- **§12 configuration.** New documented env vars in `.env-example`:
  `CACHE_TTL_SECONDS`, `OUTBOX_CLAIM_LEASE_DURATION`,
  `PROCESSED_EVENTS_TTL_DAYS`, `SIGNATURE_ERASURE_RECONCILE_BATCH`.

- **`deploy/iam/`** — new IAM policy reference (`policy.json`,
  `policy.tf.example`, `README.md`) documenting the two v1.1 SIDs required for
  the erasure reconciler (`s3:ListBucketVersions` on the bucket,
  `s3:DeleteObjectVersion` + `s3:GetObjectVersion` on objects).

- **`docs/runbook-schema-registry.md`** — operator runbook covering pre-deploy
  `make schema-verify`, CrashLoopBackOff behavior on missing schema, and the
  new-event-type checklist.

### Changed — API (breaking for the two-phase signature flow)

Signature endpoint DTOs updated to match LLD §5.4 (10)(11)(14) verbatim:

| Endpoint | Field change |
|---|---|
| `POST /users/:id/signature` | Request: `byte_size` (int, required) added |
| `POST /users/:id/signature` | Response: `expires_in_seconds` → `expires_in`; `max_file_size_bytes` removed |
| `PUT  /users/:id/signature` | Request: `signature_image_hash` → `sha256` |
| `PUT  /users/:id/signature` | Response: `updated_at` added |
| `GET  /internal/users/:id/signature` | Response: `url` → `signature_url`; `user_id` + `updated_at` added; `expires_in_seconds` removed |
| `GET  /internal/users/:id/llm-context` | Response: `tenant_id` + `availability_status` removed (LLD §5.4 (13) exact field set) |
| `POST /users:batch` | Path: was `POST /users/batch`; now uses Google custom-method colon syntax per LLD §5.4 (2) — httprouter treats the mid-segment `:` as a literal |
| `PATCH /internal/users/:id` | Request: `event_time` (RFC 3339, optional) added — feeds the recency guard |

Swagger regenerated (`docs/swagger/`) to reflect every rename.

### Fixed

- **`LLD §7.3.1` Glue schema names.** Codec was passing dot-notation event
  types (`user.provisioned`) as the Glue schema name; the registry holds
  PascalCase (`UserProvisioned`). Under the previous mapping, the first event
  publish of each type would fail `GetSchemaVersion` and crash the pod
  through the outbox retry loop. Fixed by the explicit switch in
  `domain.GlueSchemaName`.

- **Signature deletion race.** The pre-C10 code deleted the S3 object
  post-commit best-effort inside the SoftDelete goroutine — a version-aware
  reconciler CronJob is now the single authoritative deleter, so a
  simultaneous re-provisioning cannot race against a stale delete.

- **AsyncAPI SNS `EventType` badge never rendered.**
  `internal/adapter/inbound/http/asyncapi.go:snsEventType()` walked the
  bindings tree looking for `sns.messageAttributes.event_type.value` (snake
  case). `api/asyncapi.yaml` declares the attribute under `EventType`
  (PascalCase, per LLD §7.3), so the walker never matched and the branch on
  `renderMessage` line 517 that emits the `event_type: …` HTML badge was
  dead code. Fixed by trying PascalCase first and falling back to snake case
  for backwards compat. Covered by test `TestAsyncAPIHandler_RendersWithoutPanic`.

### Added — post-v10 hardening (migrations 000025–000031)

These landed after the initial v10 sign-off pass and close the residual
compliance / correctness gaps surfaced by three adversarial audits.

**Migrations**

- **000025** — `users_tenant_username_active_idx` refined to exclude
  empty-string usernames (LLD §4.2 partial-unique semantics).
- **000026** — `ALTER TABLE rls_violation_log DISABLE ROW LEVEL SECURITY`
  (+ `NO FORCE ROW LEVEL SECURITY`). LLD §4.3 requires this so
  `log_rls_violation()` — invoked from RLS policy triggers — cannot
  recurse into itself if the table were ever accidentally re-enabled.
- **000027** — `users.username TEXT → citext`. LLD §4.2:452 mandates
  case-insensitive uniqueness (`"Asha"` and `"asha"` must collide within a
  tenant). The partial unique index `users_tenant_username_active_idx` is
  dropped + recreated on the new column type.
- **000028** — `rls_violation_log.logged_at → occurred_at` rename. LLD §4.3
  names the audit timestamp `occurred_at`; the initial migration used
  `logged_at`. Includes rebuild of `idx_rls_violation_log_dedup` and
  `rls_violation_log_logged_at_idx → rls_violation_log_occurred_at_idx`.
  `MaintenanceSweeper.CleanOldRows` / `RLSViolationCounts` updated to
  query the renamed column.
- **000029** — new `admin_readonly` PostgreSQL role (`NOLOGIN BYPASSRLS`)
  with `SELECT` on the five tenant tables plus `rls_violation_log` /
  `processed_events`. LLD §4.3 / §4.4 compliance-support reader; the
  password / IAM mapping is provisioned externally by Terraform.
- **000030** — narrow `idx_users_sig_erasure` from `(id, tenant_id)` to
  `(id)` only. Matches LLD §4.2 partial-index spec; the reconciler scan
  is cross-tenant so tenant_id in the index adds no locality benefit.
- **000031** — `users.job_title DROP NOT NULL`. LLD §8.7 GDPR scrub sets
  `job_title = NULL`; the initial migration declared `NOT NULL DEFAULT ''`
  which forced `SoftDelete` to write an empty string, blurring the
  deleted-vs-empty distinction on dashboards. `scanUser` now reads
  `job_title` via `*string` so pgx can map SQL NULL cleanly.

**Cross-region GDPR erasure (LLD §8.7 K2)**

- New env vars `S3_REPLICA_BUCKET` and `S3_REPLICA_REGION` (see
  `.env-example`, `deploy/helm/values.yaml`).
- `s3.ObjectStore.WithReplica(client, bucket)` — attach a secondary
  BYPASSRLS-scoped client for the replica bucket.
- `s3.ObjectStore.DeleteAllVersions` now sweeps primary AND replica when
  configured; a replica-side failure is wrapped with a
  `"replica bucket %q:"` prefix so the reconciler can classify by
  `error_reason=delete_replica`.
- Deploy plumbing: `deploy/iam/policy.json` adds
  `SignatureReplicaListForGDPRErasure` +
  `SignatureReplicaDeleteForGDPRErasure` SIDs scoped to the replica bucket
  ARN with a `GDPRErasureReplica` tag condition. Deployment +
  signature-erasure CronJob templates surface `signatureErasure.replicaBucket` /
  `.replicaRegion` env vars conditionally.

**BYPASSRLS pool for cross-tenant reads (LLD §4.4)**

- New env var `SYSTEM_DATABASE_URL` — DSN for a privileged
  BYPASSRLS role used by the erasure reconciler, the OOO expiry sweep,
  and the compliance-metric exporters. Falls back to `DATABASE_URL` in
  dev with a `log.Warn` at startup.
- `pgadapter.SystemDSNFromEnv()` + a second `*pgxpool.Pool` (`sysPool`)
  wired in both `cmd/server/main.go` and `cmd/reconciler/main.go`.
- `UserRepository.WithSysPool()` + `MaintenanceSweeper.WithSysPool()` +
  `AvailabilityRepository.NewAvailabilityRepositoryWithSysPool()` route
  cross-tenant queries (`ListSignatureErasurePending`,
  `ClearSignatureErasurePending`, `CountSignatureErasurePending`,
  `CountSignatureErasurePendingStale`, `CountProvisionalStale`,
  `ResetExpiredOOOAtomic`) through the BYPASSRLS pool. Without this
  fix the reconciler and OOO sweep were silent no-ops in production
  because RLS filtered out every row.

**Observability additions**

- New gauge `iam_signature_erasure_pending_stale` — count of rows whose
  `signature_erasure_pending` has been true longer than the LLD §11.1
  SLA (15m). Non-zero on a stable window is a stuck-reconciler signal.
- `iam_signature_erasure_failed_total` gains an `error_reason` label
  (`list_error`, `delete_primary`, `delete_replica`, `clear_flag`).
  Alert authors should split PromQL by reason.
- New background workers in `cmd/server/main.go`:
  `runProvisionalStaleExporter` (5-min tick, populates
  `iam_provisional_users_stale`) and `runSignatureErasurePendingExporter`
  (5-min tick, populates both erasure gauges from the long-running
  pod — the CronJob-only path was unreliable because the reconciler
  pod exits between Prometheus scrapes).

**Wire-contract corrections (LLD §5.5 / §8.8 / §17)**

| Endpoint | Before | After |
|---|---|---|
| `POST /internal/users` | 201 Created | **200 OK** (LLD §8.8.15) |
| `DELETE /internal/users/:id` | 204 No Content | **200 OK** (LLD §8.8.17) |
| `GET /internal/users/:id/llm-context` (missing user) | 404 | **200 with defaults** — "never 404" contract for RAG |
| Content-Type ≠ `application/json` on write | 400 `invalid_content_type` | **415 `unsupported_media_type`** — HTTP-spec status |
| `PATCH /internal/users/:id` with `status: "deleted"` | Silently promoted to deleted | **422 `invalid_status_transition`** — must use DELETE |
| `ErrorResponse` body | `{code, message, details}` | Hybrid: LLD §17 fields `{error, status, trace_id, request_id}` + legacy fields for backwards compatibility |
| Notification prefs responses | `gin.H{}` untyped maps | Typed `NotifPrefsListResponse` |
| Notification prefs with empty `channels[]` | `422 invalid_channel` | **200** — LLD §5.4(9) treats empty as "muted" |

Handler-side changes: `RequireJSONContentType()` middleware
(returns 415), `newErrorResponse()` helper populates every ErrorResponse
call site with LLD fields, `defaultLLMContext()` fallback swallows
`ErrUserNotFound` on the llm-context path, `safeBindErrMessage()`
sanitises `json.Decoder` errors before returning them to the client
(closes a PII leak — raw messages could echo request-body values).

**Provisioning `Upsert` idempotency (LLD §5.4 #15)**

- `provisional = false` on enrichment (one-way flip; a replayed
  provisional=true event cannot re-flag the row).
- `source` one-way promotion: `local → federated`, never reversed.
- Overridden fields (`display_name_overridden`, `job_title_overridden`)
  gate the diff so a replayed IdP event against a locally-overridden
  field is a true no-op, keeping `updated_at` / `record_version` stable.
- `ON CONFLICT WHERE` clause includes `users.deleted_at IS NULL` to
  prevent resurrecting soft-deleted users.

**Delegate sweep now transactional (LLD §8.7 J1)**

- `sweepInboundDelegatesTx` runs INSIDE `RunInTx` — the users UPDATE,
  `ClearInboundDelegates`, and per-delegator `UserAvailabilityChanged`
  events all commit atomically. Previously the sweep ran post-commit
  with the parent `ctx`; the tx-bound publisher was absent from that
  scope so events silently dropped. Cache invalidation stays
  post-commit as `invalidateDelegatorCaches`.

**Shutdown order fix**

- `cmd/server/main.go` orders shutdown as: HTTP `Shutdown` →
  `outboxRunner.Stop()` → `cancelBackgroundWork()` → SQS `Stop()` →
  `cache.Close()`. The previous order cancelled the runner's context
  before calling `Stop()`, turning the `DrainTimeout` into a no-op and
  losing events committed during the HTTP-drain window.

**Domain / repository**

- `NotificationPreference.CreatedAt time.Time` added and scanned from
  the repository. Column already existed via migration 000023; the
  domain struct now exposes it.
- `UserRepository.FindByID` and `FindManyByIDs` filter
  `status <> 'deleted' AND deleted_at IS NULL` (LLD §8.7 GDPR
  invisibility contract). The batch handler surfaces filtered IDs
  through the `missing[]` response array.
- `UserRepository.CountSignatureErasurePendingStale(olderThan)` +
  matching stub in the port interface.

### Test coverage

- **Merged coverage: 100.0%** (2,431 / 2,431 statements, zero uncovered
  blocks) — was 84.5% at the start of the v10 work, 97.2% mid-way, and
  99.5% after the first coverage pass. `make test-ci` runs unit +
  postgres + integration in parallel and merges via
  `scripts/merge_coverage.py`.
- **1,195 automated test cases** across `test/unit/`, `test/integration/`,
  `test/postgres/`, `test/e2e/`, and white-box `internal/…_test.go`.
  ~40 new tests added in the coverage push (validation classifiers, OTel
  span branches, sysPool fallback paths, replica-bucket sweep, error_reason
  classification, PATCH `status=deleted` rejection, hybrid ErrorResponse
  request-id sources, tx-bound EnqueueCtx failures).
- New helpers in `internal/adapter/outbound/postgres/scan_helpers.go`
  extract the four `for rows.Next()` loops and the per-row transaction of
  `ResetExpiredOOOAtomic` into unit-testable functions backed by a minimal
  `scanRows` interface and a `txBeginnerFunc` closure. Every DB-driver error
  branch is now reachable from a unit test without introducing a mock DB
  driver dependency.
- New tests in
  `internal/adapter/outbound/postgres/scan_helpers_test.go` and
  `internal/adapter/outbound/postgres/reset_one_row_test.go` cover every
  `rows.Scan` / `rows.Err` / `BeginTx` / `Commit` / `pgx.ErrNoRows` branch
  via inline fake tx implementations (~40 LOC).
- Cross-repository documentation in Excel workbook
  `Testing/User-Profile-Testing(new).xlsx`, sheet `10-July-2026`: 87 delta
  rows (T-01…T-87), every one green.

### Changed — CI job-minute optimization

- **`ci.yml`: removed the standalone `lint-dockerfile` job** — Hadolint and the
  `.dockerignore` existence check now run as the first two steps of
  `build-image` instead. A lint failure now exits before the (much more
  expensive) build step ever starts, and there's no separate job/job-minute
  spent on a ~15-30s check. `trivy`, `smoke`, and `pr-summary`'s `needs:`
  simplified accordingly (now depend on `build-image` directly).
- Fixed a latent bug this surfaced: `.github/scripts/pr-summary.js`'s `rows`
  still referenced the removed `lint-dockerfile` job key — since `allPassed`
  requires every row's `result === 'success'`, an unresolvable key would have
  permanently forced the "some checks failed" headline even when everything
  passed. Merged into the `build-image` row instead. Also corrected a stale
  "linux/amd64 + linux/arm64" claim in the same file's footer (image caching
  has been amd64-only since an earlier change).
- **`ci.yml`: `paths-ignore: ['**.md', 'docs/architecture/**']`** on `push`/
  `pull_request` — commits that only touch Markdown docs or the mermaid
  diagrams no longer trigger the full pipeline (Postgres/Valkey
  testcontainers, race-detector suite, Docker build, 3 Trivy scans). A commit
  touching both docs and code still runs normally.
- **`freeze-watchdog.yml`: collapsed the `[staging, production]` matrix into
  one sequential job** — same per-environment checks, Step Summary, and
  three-tier alerting, but half the billed job-runs for this cron workflow.
  The job now fails if *any* environment hits the critical tier, after
  checking both (matches the prior `fail-fast: false` behavior); Slack
  escalation now loops over just the critical environment(s).
- **`freeze-watchdog.yml`: cron cadence `every 4h` → `daily` (09:00 UTC)** —
  cuts this workflow from ~180 to ~30 job-minutes/month. Kept daily rather
  than weekly: detection latency goes from ~4h to ~24h (still inside the
  `warn_hours=24` tier, so a warning can still fire before `fail_hours=72`
  escalates to critical) rather than up to 7 days, which would have let a
  forgotten freeze block schema registration silently for most of a week.

### Added — RLS-1 durable schema check

- **`TestRLSForceEnabledOnTenantTables`** (`test/postgres/rls_test.go`) —
  queries `pg_class.relrowsecurity`/`relforcerowsecurity` directly for all 5
  tenant-scoped tables (`users`, `user_availability`, `user_llm_preferences`,
  `user_notification_preferences`, `user_emails`) and asserts both are true,
  plus asserts `rls_violation_log` stays RLS-disabled (recursion guard). The
  existing behavioral RLS tests all run as the app role, so they only prove
  `ENABLE ROW LEVEL SECURITY` works — `ENABLE` alone already blocks a
  non-owner role, so those tests would not notice if a future migration
  silently dropped `FORCE ROW LEVEL SECURITY` (which specifically closes the
  table-owner/superuser bypass). Verified the test actually catches the
  regression: temporarily removed one `FORCE` statement from migration
  000004, confirmed the test failed with a clear message on exactly that
  table (and only that table), then reverted.
- **`TestAppRoleLacksBypassRLS`** (`test/postgres/rls_test.go`) — the
  enforcement gate behind MIG-3/RLS-4: queries `pg_roles` and asserts
  `user_profile_app` (the role serving live multi-tenant traffic) has neither
  `BYPASSRLS` nor `SUPERUSER`. Includes `admin_readonly` as a positive
  control — it legitimately *must* have `BYPASSRLS` (LLD §4.3 compliance
  reader) — so the test provably distinguishes true from false rather than
  passing trivially. Verified the regression path: temporarily added
  `BYPASSRLS` to the test fixture's `CREATE ROLE user_profile_app`
  statement, confirmed the new test failed with a clear message, then
  reverted.
