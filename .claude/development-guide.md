# Key Design Decisions

1. **Composite FK `(user_id, tenant_id)` on child tables** — ensures child rows can never reference a user in a different tenant; closes a cross-tenant gap that a plain `REFERENCES users(id)` FK leaves open.

2. **Per-field `_overridden` flags** (`display_name_overridden`, `job_title_overridden`) — for federated users, allow the user to "lock" their chosen value against IdP overwrites on next login.

3. **Lazy self-provisioning (9.1a)** — close the window where user has a valid JWT but row doesn't exist yet; `GET /users/:id` (self) creates a minimal row.

4. **Delegation Service (`iam-delegation`) is OOO-with-delegate coordinator** (§2.3) — splits availability (presentation) from delegations (authoritative rerouting). User Profile holds only the display pointer; the Delegation Service owns the full delegation grant and hard time bounds (the fourth O&M extraction, ADR-0008 Option C — Org & Membership itself no longer owns delegation).

5. **Transactional outbox** — business row + event row commit atomically; no dual-write risk; at-least-once delivery.

6. **`record_version` not `updated_at` for concurrency** — timestamps collide under sub-millisecond concurrent writes; monotonic counter is reliable.

7. **POST (not GET) for batch reads** — 200 UUIDs × 37 chars each ≈ 7,400-char query string exceeds practical safe limits for browsers, proxies, CDNs.

8. **Signature presign constraints bound by S3 at upload time** — `Content-Type`, `content-length-range`, `SSE-KMS` are enforced at S3, not advisory checks by the service.

9. **Short cache TTL + tombstone invalidation** — post-commit `Invalidate` writes a 60 s tombstone and read-through back-fills use `Fill` (`SET NX`), so an in-flight read cannot re-cache pre-write data; a failed invalidation self-heals at TTL expiry (≤ 330 s: 300 s ± 30 s jitter).

10. **GUC-scoped RLS, not row-level trigger** — GUC is transaction-local so it cannot leak across pooled backend connections between unrelated requests.

# Extending the Service

- **New endpoint:** Register it in `internal/adapter/inbound/http/router.go` (`NewRouter`; public `u` group or internal `i` group, which is `RequireInternalCaller()`-gated; add a route to `llmSystemAllowedRoutes` / `notificationSystemAllowedRoutes` in `middleware.go` only if the llm-workers / Notification must call it) → handler in `adapter/inbound/http/` → service method → repository method. Per-user writes take `UserRepository.LockLive(txCtx, tenant, user, true)` as the first statement of their `RunInTx` (see `flows-and-concurrency.md`). When constructing user response DTOs, `toUserResponse(user, showPhone bool)` takes a `showPhone` parameter (LLD v10 phone gating) — pass `canSeePhone(rc, targetID)` for public endpoints (self / `tenant_admin` / `tenant_owner` only), `true` for internal handlers.
- **IdP-derived patches:** `PatchIdentity` returns `PatchIdentityResult{User *domain.User, Skipped bool}`. When `Skipped=true` the service rejected the patch as stale (event_time older than `last_idp_sync_at`). Handlers must emit the `metrics.StaleIdpSyncSkipped` counter and return the current record with HTTP 200 (idempotent no-op) — do NOT surface a 4xx.
- **Signature presign wiring:** `s3.ObjectStore.PresignPut(ctx, key, contentType, byteSize int64)` now takes an explicit `byteSize` parameter (LLD v10). Handlers must pass `req.ByteSize` (validated as required) so S3 enforces `content-length-range=byteSize,byteSize` on the presigned PUT.
- **Signature erasure reconciler:** Do not delete S3 versions inline in the soft-delete path. Set `signature_erasure_pending=true` in the same transaction; `cmd/reconciler/` (CronJob every 5 min, invokes `signature_erasure_service.go`) will delete versions and clear the flag out-of-band.
- **New cache key:** Add a key method to `port.Cache` + `internal/adapter/outbound/valkey/cache.go` (tenant-prefixed `up:…:{tenant}:{user}`); back-fill with `Fill`, invalidate post-commit in the **service** with `Invalidate` — never `Set`/`Delete` for entity entries.
- **New notification type:** Add `event_type` string to open vocabulary; validated against an allow-list (no CHECK constraint — allows new types without migration).
- **LLM array field limits:** **`ValidateContextDocuments`** (≤ 10 items × ≤ 1000 chars) and **`ValidateTemplates`** (≤ 20 items × ≤ 500 chars) enforce LLD array limits. Both are called in `preferences_handler.go` `PutLLMPrefs`. DB-level `CHECK` constraints (`chk_context_documents_max_10`, `chk_templates_max_20`, etc.) are in `000001_schema.up.sql` as defense-in-depth.
- **New data field on user:** Add column to `users` table migration → domain entity → DTOs → endpoint response → tests.
- **New outbound event type:** Add struct to `internal/core/domain/events.go` → build in service → enqueue in transaction via `port.EventPublisher` → add the schema JSON file and register it in `eventschema.ByEventType` (`internal/eventschema/schemas.go`) — both the enqueue-time `ValidatingCodec` and the SNS-time `GlueCodec`'s by-definition resolve list (it sends that file's contents to `glue:GetSchemaByDefinition`, so `schema-registry.yml` must register it before a pod built from that commit can start) (`cmd/server/main.go`'s `schemaNames`) derive from this one map, so there's no second registration step in `codec.go` anymore → add message + payload schema to `api/asyncapi.yaml` → run `make extract-schemas` and commit the resulting `internal/eventschema/*.json` → update the event table in [api-and-events.md](api-and-events.md#events).
- **Logging / tracing:** both come from platform-gincommon — the Zap logger satisfies `port.Logger` directly; tracing is `gincommon.InitTracingWithConfig` in each binary, `gincommon.NewTracer` for job spans and `gincommon.NewSpanTracer` for pgx `db.query` spans (`pgcommon.Config.Tracer`). Do not add a local OTel tracer (the old `postgres/otel_tracer.go` was removed).
- **New metric or alert:** follow `docs/observability/README.md` → "Adding a metric": Tier 3 via gincommon's constructors in `registerServiceMetrics` (never `prometheus.New*`), a sample in `exerciseEveryCollector` (`metrics/standard_test.go`), `make metrics-inventory`, and for an alert the rule in **both** `deploy/monitoring/app-alerts.yml` and the Helm `prometheusrule.yaml` with a `runbook` annotation plus a `docs/observability/runbooks.md` entry. `make metrics-lint` must pass.
- **New env var read by a shared library:** check the library's own env reader first (`pgcommon.ConfigFromEnv`, `eventcfg.LoadSQS/LoadSNS/LoadOutbox`, gincommon `LOG_*`/`OTEL_*`) — never re-parse it locally (the removed DSN-option `ApplyStatementTimeout` duplicated `PG_STATEMENT_TIMEOUT`). Add it to `.env-example`, docker-compose `app`, Helm `values.yaml` `env` (or `envFromSecret` for secrets) and the README / `operations.md` tables.
- **Add another queue subscription:** Implement handler in `adapter/inbound/consumer/`, wire in `main.go`, add idempotency via `processed_events (id, consumer)` — add a new `domain.ProcessedEventsConsumer` value, build its `inbox.Store` in `main.go` (`mustInbox`), and wrap the handler with `dedup.go`'s `withDedup` (platform-events `inbox.Handler`) and `newSQSConsumer` (`events.GlueDecodeCodec`, `events.WithDLQForwarding`); use `ackUnknown` for unwired types. Add the store to `runMaintenanceSweep`'s prune list, add the queue URL to the `RequireDLQ` preflight loop, and grant the queue + its DLQ in `deploy/iam/policy.json`.

# Development Workflow

1. **New feature:** Write failing test in `test/unit/` or `test/postgres/` → implement in service → wire in handler → update swaggo annotations + `make swag` → ensure RLS tests pass.
2. **DB schema change:** while the service is undeployed, **fold the change into `000001_schema.up.sql`/`.down.sql`** (there is deliberately one migration — do not add `000002_*`) → `make docker-reset && make docker-up` locally (an existing volume has the old schema recorded as version 1) → `make test-postgres` → verify RLS tests. Once a real deployment exists, go back to new forward-only, expand/contract migrations (`VERSIONING.md`).
3. **Cache invalidation change:** Update both the cache writer (handler post-commit) and the cache expiry key in `Valkey` → check cache tests.
4. **Endpoint change:** Add/update swaggo annotations in the handler first → run `make swag` to regenerate `docs/swagger/` (checked in) → implement handlers + tests → ensure backwards compatibility or mint new `/api/v2` path.
5. **Event schema change:** Additive fields only (no removal); bump `WithSchemaVersion("1")` → "2" only for breaking changes (rare).

# Troubleshooting

**RLS test failure:** Run `test/postgres/rls_test.go` in isolation; check that `current_setting('app.tenant_id', true)` can cast to UUID and that the policy function uses `missing_ok=true`.

**Cache stampede:** Jitter (±30 s) is added to TTL on back-fill to prevent synchronized expiry. If cache hits drop suddenly, check Valkey connectivity and availability.

**Optimistic lock conflict (409):** Only when the client pinned `expected_version` and it no longer matches (also on a no-op request); re-read `record_version` and retry. Without a pinned version the service retries itself (`retryOnVersionConflict`, 3 attempts) — a 409 there means three concurrent writers won in a row. A user deleted mid-request is a 404, not a 409 (`Update` checks the 0-rows case in the same tx).

**409 `signature_erasure_pending` on presign/confirm:** the user's previous signature is still flagged for erasure (`users.signature_erasure_pending`); the key is per user, so a new upload would be erased with it. Wait for the next reconciler run (≤ 5 min); if it persists, the reconciler is failing — see the signature-erasure runbook (`docs/observability/runbooks.md`).

**`/readyz` shows `cache: degraded` or `sys_database: degraded` but the pod is Ready:** intended — Valkey and the BYPASSRLS pool no longer gate readiness (one failing used to pull every replica). Fix the dependency; requests keep working (cache misses go to Postgres; only background sweeps/exporters need the sysPool).

**`helm upgrade`/`helm template` fails with `env.<KEY> is required when env.APP_ENV=prod`:** the prod/staging render guard (`iam-user-profile.validateProdValues`). It requires `GLUE_REGISTRY_NAME` and `RAG_SERVICE_URL` (the pod would crash-loop without them), plus `SQS_QUEUE_URL`, `DELEGATION_EVENTS_QUEUE_URL` and — while `signatureErasure.enabled` — `PROMETHEUS_PUSHGATEWAY_URL` (empty, the work they drive silently never happens). Set them in the environment's values file.

**Release job: `Set the HELM_EXISTING_SECRET repository/environment variable`:** `release.yml` deploys with `--set existingSecret=$HELM_EXISTING_SECRET` (CI has no `secretValues`); set the variable to the Secret holding the `envFromSecret` keys, and optionally `HELM_VALUES_FILE` to the environment's values file.

**Older pod logs `database schema is newer than this image's migrations — continuing (rollback)`:** expected after `helm rollback` — migrations are expand/contract, so the previous image runs on the newer schema. A *foreign* or *dirty* version still fails startup.

**OOO not expiring:** Check `runOOOSweep` background goroutine is running and `OOO_SWEEP_INTERVAL_SECONDS` is set; check `rls_violation_log` for GUC injection errors. `SweepExpiredOOO` calls `ResetExpiredOOOAtomic` (RETURNING clause) then enqueues `UserAvailabilityChanged` per expired row.

**OOO not activating (a `PUT .../availability` or a delegation with a future `ooo_from`/`starts_at` never flips to `ooo` once that time arrives):** cross-service future-OOO bug fix, DLG-D25 — check the same `runOOOSweep` goroutine (it runs `ActivatePendingOOO` before `SweepExpiredOOO` every tick, not a separate schedule) and `sysPool`/`SYSTEM_DATABASE_URL`, same as above. `ActivatePendingOOO` calls `ActivatePendingOOOAtomic`, gated behind the optional `port.OOOActivator` type assertion — if a repository substitute doesn't implement it, this silently no-ops with a log line rather than erroring, which is the usual cause in a misconfigured test/staging wiring. Also check `user_availability_ooo_activation_idx` exists (`000001_schema`) — that partial index is what keeps the candidate SELECT from a full scan.

**Cross-tenant access alert:** Check `rls_violation_log` for the specific `row_tenant_id` and `app_tenant_id` (1% sample, so actual count ≈ 100×). Indicates either a service bug or an attack.

**Signature hash mismatch (422):** Client-supplied SHA-256 does not match server's recompute; client must re-presign, re-upload, and re-confirm with correct hash.

**SQS consumer idle at startup (dev):** in dev/local/test an empty `SQS_QUEUE_URL` / `DELEGATION_EVENTS_QUEUE_URL` means that consumer's goroutine is never started, so nothing is consumed and nothing is logged (in prod/staging an empty value panics at startup); a URL whose queue does not exist yet idles it with one WARN (`SQS queue does not exist — consumer idle`). To activate, create the queue / set the URL and restart. Outside dev both URLs are required (`validateRequiredEnv`).

**Startup panic `DLQ preflight: queue … has no usable RedrivePolicy`:** a configured inbound queue has no DLQ. Every consumed queue must have a RedrivePolicy (`scripts/init-floci.sh` creates one with `maxReceiveCount=5`), and `SQS_MAX_RECEIVE_COUNT` (4) must stay below it. A *transient* resolution error is only logged; forwarding failures then show as `platform_dependency_request_seconds_count{dependency="sqs",operation="send_message",outcome="error"}` (usually missing `sqs:SendMessage`/`GetQueueUrl` on the DLQ — `deploy/iam/policy.json` statement `ForwardToDLQ`, v1.4).

**Inbound message in a DLQ (`IAMUserProfileInboundDeadLettered`):** read its `DLQReason` attribute — this service's own rejects are `invalid_tenant_id`, `consumed_schema_violation`, `tenant_id_mismatch` (a TenantOffboarded whose payload tenant ≠ envelope tenant: the scrub did **not** run); otherwise `max_receive_count` (handler kept failing), `malformed` / `decode_error` (producer bug), or a non-UUID envelope id (the inbox cannot dedup it). Fix, then redrive to the source queue; the inbox never recorded it, so it is processed normally.

**Startup panic from `validateRequiredEnv`:** the message names each variable. Always: `VALKEY_URL`, `S3_BUCKET`, a DB DSN (`DATABASE_URL` or `PG_HOST`+`PG_USER`+`PG_PASSWORD`). Outside dev (`local`/`dev`/`test`) also `SYSTEM_DATABASE_URL`, `SNS_TOPIC_ARN`, `GLUE_REGISTRY_NAME`, `RAG_SERVICE_URL`, `SQS_QUEUE_URL`, `DELEGATION_EVENTS_QUEUE_URL`; `MIGRATION_DATABASE_URL` whenever `PG_BOUNCER_MODE=true` (even with `DATABASE_URL` set). In `prod`/`staging`: a `rediss://` `VALKEY_URL`, `sslmode=require|verify-ca|verify-full` on every Postgres DSN, and a TLS `PG_SSLMODE`.

**Startup panic `system database role "…" lacks UPDATE` / `cannot bypass row-level security`:** `checkPoolRoles` (server) or the reconciler's own check — `SYSTEM_DATABASE_URL` points at a read-only or RLS-bound role (e.g. `admin_readonly`). Point it at the BYPASSRLS migrator role. In dev with `SYSTEM_DATABASE_URL` unset this is only a warning.

**Local errors after pulling (missing column/relation, or the log line `database schema is newer than this image's migrations` on a dev volume):** the migrations were consolidated into one `000001_schema` while the service is undeployed, so an existing local volume can carry an old schema. Run `make docker-reset` (drops local data) then `make docker-up`.

**`make docker-up` — floci exits or stays unhealthy:** `scripts/init-floci.sh` runs as a floci ready hook (~40 sequential AWS CLI calls); floci kills itself when a hook outlives `FLOCI_INIT_HOOKS_TIMEOUT_SECONDS` (docker-compose sets `180`, floci's default is 30 s). The healthcheck waits for the last resource (the `UserDeleted` Glue schema), so the app's `depends_on` is not released before GlueCodec's startup lookup can succeed. If you changed the script and it got slower, raise the timeout (and the healthcheck `retries`).

**503 `dependency_unavailable` under load:** besides an outage (SQLSTATE 08/53/57/58, closed pool) this is also a statement timeout (57014, `PG_STATEMENT_TIMEOUT` 5 s) or lock timeout (55P03, `PG_LOCK_TIMEOUT` 2 s). Check slow-query logs and lock contention before scaling.

**Test panics `metrics: already initialized with a different identity` / `service-specific metrics must be named iam_user_profile_…`:** gincommon accepts one identity per test binary and validates Tier 3 names against it — use `fixtures.InitMetrics()` / `fixtures.TestObservabilityConfig()` (service `iam-user-profile`) everywhere a test builds a router or registers metrics.

**Startup panic `app database role "…" bypasses row-level security`:** the app pool connects as a superuser or `BYPASSRLS` role, so the tenant RLS policies would not apply. Locally this is a Postgres volume created before the role split (docker-compose used to make the app role the superuser): run `make docker-reset` once (drops local data), then `make docker-up`. Elsewhere: point `DATABASE_URL` / `PG_USER` at a `NOSUPERUSER NOBYPASSRLS` role. `make rls-check` verifies the local setup.

**Cross-tenant reads return 0 rows:** `SYSTEM_DATABASE_URL` is unset or points at a role without `BYPASSRLS`. Outside dev both binaries now refuse to start without it; in dev they fall back to the app pool (RLS-enforced, no tenant GUC) and log `"SYSTEM_DATABASE_URL not set — sysPool reuses app DSN; cross-tenant queries will be RLS-filtered"`. Point it at a `BYPASSRLS` role that can write (`user_profile_migrator` locally, as `.env-example`/docker-compose do — never the read-only `admin_readonly`); in Helm it is an `envFromSecret` key.

**`/readyz` OK but GDPR erasure never alerts:** the reconciler pushes metrics to `PROMETHEUS_PUSHGATEWAY_URL`; outside dev it refuses to start without it. Check the CronJob's env and that the NetworkPolicy egress allows the Pushgateway port (`httpEgressPorts` includes 9091).

**Erasure reconciler failing on the replica bucket:** Check `iam_user_profile_signature_erasure_failed_total{error_reason="delete_replica"}`. Root cause is usually IAM — the **reconciler's** role (`iam-user-profile-reconciler`, not the server's) needs `SignatureReplicaVersionList` + `SignatureReplicaVersionDelete` scoped to the replica bucket ARN, and the bucket must carry `GDPRErasureReplica=true`. See `deploy/iam/reconciler-policy.json`; also check the CronJob's ServiceAccount carries that role's ARN (`signatureErasure.serviceAccount.annotations`).

---

# Design patterns to follow

**Adding a nullable column for GDPR scrub.** LLD §8.7 requires PII fields scrubbed to NULL (not empty string). If the column was originally `NOT NULL DEFAULT ''`, ship a `DROP NOT NULL` migration (historically `000031_job_title_nullable`, now folded into the consolidated `000001_schema`; once deployed, add a new forward migration) and update `scanUser` to read via `*string` so pgx can map SQL NULL cleanly.

**Split tx / post-commit pattern.** For any operation that:
1. Writes across an aggregate boundary (e.g. the inbound-delegate sweep clears delegate pointers on OTHER users' rows during a target user's delete).
2. Emits multiple events for the affected rows.
3. Needs to invalidate multiple cache keys.

Put steps 1+2 inside `RunInTx` using the tx-bound publisher (`port.EventPublisherFromContext(txCtx)`). Put step 3 **after** the tx commits — cache invalidation before commit races with concurrent reads and would repopulate stale data. See `sweepInboundDelegatesTx` + `invalidateDelegatorCaches` in `provisioning_service.go`.

**Compliance / cross-tenant reads.** Route through the `sysPool` (BYPASSRLS). Add a `WithSysPool()` method on the repository, prefer sysPool in every cross-tenant method with a fallback to `withPool(ctx, r.pool, ...)` — the fallback returns 0 rows under RLS but doesn't error, keeping dev environments quiet.

---

# Appendix — Error Codes

| Code | Error | Status | Meaning |
|------|-------|--------|---------|
| `user_not_found` | User not found in tenant | 404 | User `id` does not exist or is cross-tenant |
| `signature_not_found` | User has no signature | 404 | `GET /internal/users/:id/signature` when `signature_key IS NULL` |
| `user_already_exists` | User already provisioned | 409 | `POST /internal/users` for an id/email that already exists in this tenant |
| `version_conflict` | Optimistic lock conflict | 409 | pinned `expected_version` mismatch (also on a no-op); client must re-read + retry. Unpinned conflicts are retried by the service |
| `signature_erasure_pending` | Previous signature still being erased | 409 | signature presign/confirm while `signature_erasure_pending=true`; retry after the reconciler run |
| `duplicate_request` | Idempotency-Key already in-flight | 409 | `POST /internal/users` with a key another concurrent request holds |
| `invalid_version` | Version expected but missing | 422 | Endpoint requires `expected_version` field |
| `invalid_delegate` | Delegate user not active or cross-tenant | 422 | Availability endpoint delegate validation failed |
| `invalid_timezone` | Unknown IANA timezone | 422 | `timezone` not in IANA database |
| `invalid_locale` | Invalid BCP-47 locale tag | 422 | `locale` failed BCP-47 parsing |
| `unknown_model` | LLM model not in allow-list | 422 | `preferred_model` not fetched from RAG & Generation Service |
| `invalid_channel` | Notification channel not in {email, push, slack, teams} | 422 | Notification pref validation failed |
| `invalid_urgency_threshold` | Urgency not in {any, normal, high, critical} | 422 | Notification pref validation failed |
| `invalid_content_type` | Content-Type not image/png or image/jpeg | 422 | Signature upload content-type rejected (body-level) |
| `unsupported_media_type` | Content-Type not application/json | 415 | `RequireJSONContentType` middleware — HTTP-level protocol error |
| `validation_failed` | Field validation failed | 422 | Envelope for `respondValidationErrors`; per-field codes in `details[]` — e.g. `invalid_status_transition` (PATCH `status=deleted`; deletion must use the DELETE endpoint, LLD v10), `duplicate_event_type` (notification prefs) |
| `invalid_size` | Signature image exceeds 1 MB | 413 | Signature upload size exceeded (Payload Too Large) |
| `hash_mismatch` | SHA-256 mismatch on signature confirm | 422 | Server-computed hash ≠ client-supplied hash |
| `invalid_ooo_window` | `ooo_until` before `ooo_from`, or an incomplete future window | 422 | Availability OOO window inverted / half window |
| `ooo_window_conflict` | Later separate future window while an absence is in progress | 409 | End the current absence first (an overlapping window extends it) |
| `tenant_mismatch` | Provision body `tenant_id` ≠ `x-tenant-id` | 400 | Send the same tenant in both |
| `idempotency_key_reuse` | Idempotency-Key reused with a different body | 422 | Use a new key per distinct request |
| `insufficient_permissions` | Caller lacks role to write this resource | 403 | AuthZ check failed |
| `missing_context` / `invalid_identity` | Missing or malformed identity headers | 401 | GUC bridge middleware rejection |
| `invalid_request` / `invalid_id` / `empty_batch` / `empty_patch` / `invalid_idempotency_key` / `too_many_ids` / `bad_request` | Malformed body / bad UUID / etc. | 400 | Specific 400 codes per failure mode |
| `rate_limited` | Request limit exceeded | 429 | Presign (10/min/user, Valkey window with per-replica fallback) or `POST /users:batch` (20 rps, burst 5 per caller per replica) |
| `dependency_unavailable` | Required downstream is down | 503 | Database unavailable (SQLSTATE 08/53/57/58, closed pool) or too slow (statement timeout 57014, lock timeout 55P03 — `wrapConnErr`/`isDBUnavailable`), RAG allow-list not yet fetched, or a transient AWS/S3/Valkey failure on a hard-dependency path |

Every error response uses RFC 9457 `application/problem+json` via `gincommon.AbortWithProblem` (platform-gincommon). The 42 problem types are registered at startup in `internal/adapter/inbound/http/problem_types.go` via `problem.MustType`; `handleError` in `errors.go` maps `*domain.DomainError` codes to those types. Any unmapped error becomes a generic 500 `INTERNAL_ERROR` with no internal detail exposed.

---

**Document version:** 0.11 (aligned with platform-gincommon v2.9.0, platform-pgcommon/v2 v2.2.0 and platform-events/v2 v2.4.0; LLD rev 0.76; PostgreSQL 19)

**Date:** October 2026

**Audience:** Platform engineering, SRE, developers contributing to this service
