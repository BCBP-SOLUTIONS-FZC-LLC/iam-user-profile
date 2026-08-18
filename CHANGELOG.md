# Changelog

All notable changes to `iam-user-profile` are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

---

## [Unreleased]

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

Note on numbering: `CHANGELOG.md` already documented a `[1.0.0]` section below
(dated 2026-07-08) as the "first tagged release," but no `v1.0.0` git tag was
ever actually pushed. `v0.1.0` is the first version tag this repo has
actually created; the `[1.0.0]` entry remains below as historical record of
work done prior to this tag.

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

## [1.0.0] - 2026-07-08

First tagged release.

### Added

- **`platform-schemagov v0.3.0`** — `schema-gov prune` command available: identifies and
  removes orphaned Glue schemas (exist in registry but not in repo). Dry-run by default;
  `--execute` archives all version definitions to `docs/schema-archive/` before deleting.
  `schema-gov validate` now runs 8 passes (added Pass 7: AsyncAPI↔schema coverage;
  Pass 8: AsyncAPI structure). New flag `--warn-days` controls deprecation warning window;
  `SCHEMA_FREEZE_EXPIRES_AT` env var enables automatic freeze expiry in `register`.
- **Cosign keyless signing** — CI `push` job and `release.yml` `docker` job both sign the
  pushed image via Sigstore OIDC (`cosign sign --yes IMAGE@DIGEST`) and immediately
  self-verify with an anchored `--certificate-identity-regexp`. No long-lived key required.
- **PR summary comment** — `pr-summary` CI job posts or updates a single Markdown table
  on every PR push, showing each check's status and the live coverage %. Implemented via
  `actions/github-script` + `.github/scripts/pr-summary.js`; uses `always()` so the
  comment is updated even when upstream jobs fail.
- **Registry cache for Docker builds** — `build-image` job uses
  `type=registry,ref=IMAGE:buildcache,mode=max` alongside the GHA cache. Fork-safe: the
  `CAN_PUSH` expression suppresses the registry write on fork PRs where `packages: write`
  is blocked by GitHub.
- **`SOURCE_DATE_EPOCH`** wired into Docker `build-args` in both `ci.yml` and `release.yml`
  for reproducible layer hashes.
- **`go-arch-lint` binary caching** — cached under `~/go/bin` keyed to `v1.15.0`; a
  `command -v` guard skips reinstall on cache hit.
- **Coverage output in PR summary** — `coverage-gate.sh` emits `pct=<value>` to
  `$GITHUB_OUTPUT` before the gate check so the percentage is available to `pr-summary`
  even on gate failure.
- **`schema-prune` Makefile target** — dry-run scan for orphaned Glue schemas locally;
  pass `EXECUTE=true` to archive and delete.
- **`freeze-watchdog.yml`** — runs every 4 hours on a cron; queries the GitHub Actions API
  for `SCHEMA_FREEZE` state, computes freeze age from `updated_at`, and escalates through
  three tiers (note → `::warning` → `::error` + exit 1). Optional Slack escalation via
  `SLACK_WEBHOOK_URL` secret.
- **`go mod verify`** added to both `validate-test` and `validate-quality` jobs after
  module download, guarding against tampered module zips.

### Changed

- **`platform-schemagov` bumped `v0.2.0` → `v0.3.0`** across all workflow files and
  Makefile (`SCHEMA_GOV_IMAGE`).
- **"Detect orphaned schemas" steps** in `schema-registry.yml` (staging and production)
  replaced: the 35-line `aws glue list-schemas` + bash block is now a single
  `schema-gov prune` dry-run call — same warnings, no bash complexity, zero `aws` CLI
  invocations outside schema-gov.
- **`schema-prune.yml`** — previously broken (referenced non-existent
  `scripts/prune-glue-schemas.sh`); now wired to `schema-gov prune [--execute]`.
- **`schema-registry.yml`** — `SCHEMA_FREEZE_EXPIRES_AT` passed through to `register`
  steps so the freeze watchdog auto-expires stale freezes.
- **Release asset naming** standardised to `iam-user-profile_{version}_{os}_{arch}[.exe]`
  (goreleaser convention); `.exe` suffix added automatically for Windows future builds.
- **`checksums.txt`** — consolidated checksum file attached to GitHub Releases, replacing
  the per-binary `.sha256` asset. Format is `sha256sum --check`-compatible.
- **Trivy DB cache key** changed from `trivy-db-${{ runner.os }}-${{ github.run_id }}`
  to `trivy-db-${{ runner.os }}` in both `ci.yml` and `release.yml` so the DB is reused
  across runs, not re-downloaded every time.
- **Action versions** pinned to full three-part patch versions across all workflow files
  for supply-chain hygiene.
- **Validate comment** in `schema-registry.yml` header updated: "6 passes" → "8 passes".
- **`schema-health-quarterly.yml`** Step Summary: stale reference to `check-event-usage.py`
  replaced with `schema-gov usage-check`.

### Previously added (schema governance — v0.2.0 batch)

- `platform-schemagov v0.2.0` integration — all schema governance runs via
  `docker run ghcr.io/bcbp-solutions-fzc-llc/platform-schemagov:v0.2.0 <command>`.
- Makefile targets: `extract-schemas`, `schema-pull`, `schema-validate`, `schema-diff`,
  `schema-register`.
- `SCHEMA_GOV_IMAGE` variable in `.env-example`.
- `.github/workflows/schema-registry.yml` — staging and production Glue registration,
  changelog generation, metrics, fully driven by `schema-gov` CLI.
- `internal/eventschema/` — JSON Schema data directory derived by `make extract-schemas`.
- `validate.yml` refactored into `validate-test.yml` + `validate-quality.yml` (parallel).

### Previously removed (v0.2.0 batch)

- `scripts/extract-asyncapi-schemas.py` → `schema-gov extract`
- `scripts/update-schema-changelog.py` → `schema-gov changelog`
- `scripts/check-schema-lifecycle.py` → `schema-gov validate` (Pass 4)
- `scripts/check-enum-semantics.py` → `schema-gov validate` (Pass 3)
- `scripts/diff-glue-schemas.py` → `schema-gov diff`
- `scripts/register-glue-schemas.sh` → `schema-gov register`
- `scripts/emit-schema-metrics.sh` → `schema-gov metrics`

### Added (post-v0.2.0)

- **`ValidatingCodec`** (`internal/adapter/outbound/eventbus/validating_codec.go`) —
  wraps the inner `GlueCodec`/`NoopCodec` and validates every event payload against its
  registered draft-07 JSON Schema before encoding. Fail-closed: an invalid payload or an
  unregistered event type is rejected before anything reaches the outbox, so the whole
  transaction (business row + event) rolls back together. Covered by
  `test/unit/events/event_contract_test.go`.
- **`.githooks/pre-commit`** + `make install-hooks` — local commit gate running `make tidy`,
  `fmt-check`, `lint`, and `swag-check`; installed automatically by `make setup`.
- **`.github/scripts/check-swagger-stale.sh`** — swagger-staleness check extracted from an
  inline `validate-test.yml` script into its own file; backs the new `make swag-check`
  Makefile target.

### Changed (post-v0.2.0)

- **Coverage gate raised from ≥70% to ≥95%** (combined unit + postgres + integration
  statement coverage).
- **`platform-schemagov` bumped `v0.3.0` → `0.4`** across `schema-registry.yml`,
  `validate-test.yml`, and the Makefile; inline CloudWatch usage-check support removed —
  `usage-check` now only supports `--source prometheus` (via `PROMETHEUS_URL`) or
  `--source disabled`.
- **CI: redundant `coverage` job removed from `ci.yml`** — it re-ran the entire
  `make test-ci` suite a second time after `validate-test.yml` already ran it with `-race`
  and gated on coverage. The gate, `coverage.out` artifact upload, and the `pct` output
  consumed by `pr-summary` now live in `validate-test.yml`'s `test` job; `pr-summary` and
  `push` depend on `validate-test` directly.
- **CI: `build-image`** now always builds `linux/amd64` only — it exists solely to warm
  the cache for the `trivy`/`smoke` load steps, both of which use amd64, so building
  arm64 there too paid for QEMU emulation with no consumer (a contributor to timeouts on
  `main`). The real multi-arch (`amd64`+`arm64`) image is still built and published by the
  separate `push` job. Job timeout raised 15m → 25m.
- **`internal/eventschema/*.json` renamed** from dot-notation (`user.provisioned.json`) to
  underscore-notation (`user_provisioned.json`) to match `schema-gov validate`'s Pass 7
  (AsyncAPI↔schema coverage) file-naming convention.
- **`api/asyncapi.yaml`** — `user.updated`'s `changed_fields` enum gained `status` (already
  emitted by `provisioning_service.go` and already present in the JSON schema, just
  undocumented in the contract); `additionalProperties: true` now declared explicitly on
  all four payload schemas; `minItems: 1` / `uniqueItems: true` added to `changed_fields`
  now that the publisher guarantees it's never empty (see Fixed).

### Fixed (post-v0.2.0)

- **`UpdateUser` could publish `user.updated` with an empty `changed_fields`** — the event
  publish was guarded by a broader `changed` flag that included internal-only fields
  (`DisplayNameOverridden`, `JobTitleOverridden`); an override-flag-only PATCH would
  enqueue an event with `changed_fields: []`. Now guarded by `len(changedFields) > 0`,
  matching the equivalent `PatchIdentity` path. The DB write still happens; only the
  now-pointless event publish is skipped.
- **`scripts/patch-swagger-extensions.py`** — `patch_docs_go()` dropped the trailing
  newline from `docs/swagger/docs.go` on every run (unlike the JSON/YAML patchers), making
  `make swag`/`swag-check` non-idempotent.
- **Go 1.26.4 → 1.26.5** — resolves CVE-2026-39822 (root escape via symlink + trailing
  slash in `os`) and CVE-2026-42505 (ECH privacy leak in `crypto/tls`), flagged by Trivy in
  the built binary. Dockerfile builder image re-pinned to the matching digest.
- **`aws-sdk-go-v2/service/s3` bumped to v1.97.3** to resolve a `govulncheck` finding.
- **`.go-arch-lint.yml`** schema corrected and a Clean Architecture violation in the
  signature flow closed.
- **`schema-registry.yml`**: `--namespace` removed from the `schema-gov metrics` call — a
  missing `AWS_REGION` in that step's context was producing an invalid CloudWatch endpoint
  (`https://monitoring..amazonaws.com`) and failing the job.
- Various CI/Docker hardening: private-module auth (`GO_PRIVATE_TOKEN` + credential store),
  BuildKit secret layering (separate module download from build), digest-pinned base image
  checks, and reusable-workflow `packages: read`/`secrets: inherit` wiring.

### Previously removed (v0.2.0 batch, corrected)

- `internal/adapter/outbound/eventbus/validating_codec.go` and `test/unit/events/` were
  never actually removed — the prior entry describing their removal was incorrect.
  `ValidatingCodec` was added afterward (see Added, above) and both are active.

### Changed (pre-release hardening)

- **GitHub Actions dependency bumps** (Dependabot): `docker/login-action` 4.2.0 → 4.4.0,
  `docker/build-push-action` 7.2.0 → 7.3.0, `github/codeql-action` 4.36.2 → 4.37.0,
  `azure/setup-helm` 4.2.0 → 5.0.1, `aws-actions/configure-aws-credentials` 4.3.1 → 6.2.2
  (major version bump — verify behavior on the next `schema-prune`/`schema-health-quarterly`
  run, both of which use this action).

### Fixed (pre-release hardening)

- **`ci.yml`'s `pr-summary` job had zero repo-read access** — its `permissions:` block
  declared only `pull-requests: write`; once a job declares its own `permissions`,
  everything unlisted defaults to `none`. `Checkout` failed with "repository not found"
  regardless of any `CI_REPO_READ_TOKEN` fallback, since `GITHUB_TOKEN` itself had no
  `contents` scope for that job. Every other job already declared `contents: read`
  explicitly or inherited it from the workflow-level default. Added `contents: read`.
- **`schema-registry.yml`'s `pr-check` job failed outright** when AWS credentials weren't
  configured for the `staging` environment (e.g. repos where they haven't been set up
  yet). The `Configure AWS credentials` and `Diff schemas against staging registry` steps
  now check a preceding step's output and skip cleanly instead — `secrets.*` cannot be
  referenced directly in `if:` conditions, so the secrets are piped into `env` first.
  Schema validation (no AWS needed) still always runs.
- **Dependabot couldn't resolve the Go module graph at all** — `git_dependencies_not_reachable`
  on every `gomod` update, including unrelated public dependencies, because it had no
  credentials for the private `platform-events`/`platform-gincommon`/`platform-pgcommon`
  modules and Go module resolution needs the full build list to succeed. Added a `git`
  registry entry to `.github/dependabot.yml` using a `GO_PRIVATE_TOKEN` secret — this must
  be added under **Settings → Secrets and variables → Dependabot** (a separate store from
  Actions secrets, even when reusing the same name/value).
