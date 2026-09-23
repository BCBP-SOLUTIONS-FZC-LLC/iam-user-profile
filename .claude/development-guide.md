# Key Design Decisions

1. **Composite FK `(user_id, tenant_id)` on child tables** — ensures child rows can never reference a user in a different tenant; closes a cross-tenant gap that a plain `REFERENCES users(id)` FK leaves open.

2. **Per-field `_overridden` flags** (`display_name_overridden`, `job_title_overridden`) — for federated users, allow the user to "lock" their chosen value against IdP overwrites on next login.

3. **Lazy self-provisioning (9.1a)** — close the window where user has a valid JWT but row doesn't exist yet; `GET /users/:id` (self) creates a minimal row.

4. **Delegation Service (`iam-delegation`) is OOO-with-delegate coordinator** (§2.3) — splits availability (presentation) from delegations (authoritative rerouting). User Profile holds only the display pointer; the Delegation Service owns the full delegation grant and hard time bounds (the fourth O&M extraction, ADR-0008 Option C — Org & Membership itself no longer owns delegation).

5. **Transactional outbox** — business row + event row commit atomically; no dual-write risk; at-least-once delivery.

6. **`record_version` not `updated_at` for concurrency** — timestamps collide under sub-millisecond concurrent writes; monotonic counter is reliable.

7. **POST (not GET) for batch reads** — 200 UUIDs × 37 chars each ≈ 7,400-char query string exceeds practical safe limits for browsers, proxies, CDNs.

8. **Signature presign constraints bound by S3 at upload time** — `Content-Type`, `content-length-range`, `SSE-KMS` are enforced at S3, not advisory checks by the service.

9. **Short cache TTL + best-effort invalidation** — correctness does not depend on invalidation being perfect, only timely; missed invalidation self-heals in ≤ 10 min.

10. **GUC-scoped RLS, not row-level trigger** — GUC is transaction-local so it cannot leak across pooled backend connections between unrelated requests.

# Extending the Service

- **New endpoint:** Add to route group in `main.go` → handler in `adapter/inbound/http/` → service method → repository method. When constructing user response DTOs, `toUserResponse(user, showPhone bool)` takes a `showPhone` parameter (LLD v10 phone gating) — pass `canSeePhone(rc, targetID)` for public endpoints (self / `tenant_admin` / `tenant_owner` only), `true` for internal handlers.
- **IdP-derived patches:** `PatchIdentity` returns `PatchIdentityResult{User *domain.User, Skipped bool}`. When `Skipped=true` the service rejected the patch as stale (event_time older than `last_idp_sync_at`). Handlers must emit the `metrics.StaleIdpSyncSkipped` counter and return the current record with HTTP 200 (idempotent no-op) — do NOT surface a 4xx.
- **Signature presign wiring:** `s3.ObjectStore.PresignPut(ctx, key, contentType, byteSize int64)` now takes an explicit `byteSize` parameter (LLD v10). Handlers must pass `req.ByteSize` (validated as required) so S3 enforces `content-length-range=byteSize,byteSize` on the presigned PUT.
- **Signature erasure reconciler:** Do not delete S3 versions inline in the soft-delete path. Set `signature_erasure_pending=true` in the same transaction; `cmd/reconciler/` (CronJob every 5 min, invokes `signature_erasure_service.go`) will delete versions and clear the flag out-of-band.
- **New cache key:** Add to `internal/adapter/outbound/valkey/`, update invalidation logic in handlers.
- **New notification type:** Add `event_type` string to open vocabulary; validated against an allow-list (no CHECK constraint — allows new types without migration).
- **LLM array field limits:** **`ValidateContextDocuments`** (≤ 10 items × ≤ 1000 chars) and **`ValidateTemplates`** (≤ 20 items × ≤ 500 chars) enforce LLD array limits. Both are called in `preferences_handler.go` `PutLLMPrefs`. DB-level `CHECK` constraints (`chk_context_documents_max_10`, `chk_templates_max_20`, etc.) are in `000001_schema.up.sql` as defense-in-depth.
- **New data field on user:** Add column to `users` table migration → domain entity → DTOs → endpoint response → tests.
- **New outbound event type:** Add struct to `internal/core/domain/events.go` → build in service → enqueue in transaction via `port.EventPublisher` → add the schema JSON file and register it in `eventschema.ByEventType` (`internal/eventschema/schemas.go`) — both the enqueue-time `ValidatingCodec` and the SNS-time `GlueCodec`'s by-definition resolve list (it sends that file's contents to `glue:GetSchemaByDefinition`, so `schema-registry.yml` must register it before a pod built from that commit can start) (`cmd/server/main.go`'s `schemaNames`) derive from this one map, so there's no second registration step in `codec.go` anymore → add message + payload schema to `api/asyncapi.yaml` → run `make extract-schemas` and commit the resulting `internal/eventschema/*.json` → update the event table in [api-and-events.md](api-and-events.md#events).
- **Replace logger/tracer:** Implement `port.Logger`/`port.Tracer` in `internal/adapter/outbound/`, inject via `Config`.
- **Add another queue subscription:** Implement handler in `adapter/inbound/consumer/`, wire in `main.go`, add idempotency via `processed_events (id, consumer)` — reuse `dedup.go`'s `skipDuplicate`/`ackUnknown`/`markProcessedInTx` helpers and a new `domain.ProcessedEventsConsumer` value rather than duplicating the check-then-act pattern per consumer.

# Development Workflow

1. **New feature:** Write failing test in `test/unit/` or `test/postgres/` → implement in service → wire in handler → update swaggo annotations + `make swag` → ensure RLS tests pass.
2. **DB schema change:** Write migration SQL in `internal/adapter/outbound/postgres/migrations/` → run `make test-postgres` → verify RLS tests.
3. **Cache invalidation change:** Update both the cache writer (handler post-commit) and the cache expiry key in `Valkey` → check cache tests.
4. **Endpoint change:** Add/update swaggo annotations in the handler first → run `make swag` to regenerate `docs/swagger/` (checked in) → implement handlers + tests → ensure backwards compatibility or mint new `/api/v2` path.
5. **Event schema change:** Additive fields only (no removal); bump `WithSchemaVersion("1")` → "2" only for breaking changes (rare).

# Troubleshooting

**RLS test failure:** Run `test/postgres/rls_test.go` in isolation; check that `current_setting('app.tenant_id', true)` can cast to UUID and that the policy function uses `missing_ok=true`.

**Cache stampede:** Jitter (±30 s) is added to TTL on back-fill to prevent synchronized expiry. If cache hits drop suddenly, check Valkey connectivity and availability.

**Optimistic lock conflict (409):** Concurrent edit detected; client must re-read current `record_version` and retry.

**OOO not expiring:** Check `runOOOSweep` background goroutine is running and `OOO_SWEEP_INTERVAL_SECONDS` is set; check `rls_violation_log` for GUC injection errors. `SweepExpiredOOO` calls `ResetExpiredOOOAtomic` (RETURNING clause) then enqueues `UserAvailabilityChanged` per expired row.

**OOO not activating (a `PUT .../availability` or a delegation with a future `ooo_from`/`starts_at` never flips to `ooo` once that time arrives):** cross-service future-OOO bug fix, DLG-D25 — check the same `runOOOSweep` goroutine (it runs `ActivatePendingOOO` before `SweepExpiredOOO` every tick, not a separate schedule) and `sysPool`/`SYSTEM_DATABASE_URL`, same as above. `ActivatePendingOOO` calls `ActivatePendingOOOAtomic`, gated behind the optional `port.OOOActivator` type assertion — if a repository substitute doesn't implement it, this silently no-ops with a log line rather than erroring, which is the usual cause in a misconfigured test/staging wiring. Also check migration `000002_ooo_activation_sweep_index` actually applied — its partial index is what keeps the candidate SELECT from a full scan.

**Cross-tenant access alert:** Check `rls_violation_log` for the specific `row_tenant_id` and `app_tenant_id` (1% sample, so actual count ≈ 100×). Indicates either a service bug or an attack.

**Signature hash mismatch (422):** Client-supplied SHA-256 does not match server's recompute; client must re-presign, re-upload, and re-confirm with correct hash.

**SQS consumer idle at startup:** If `SQS_QUEUE_URL` is empty or points to a queue that does not exist yet, the SQS consumer goroutine is **not started** and a single WARN is logged. To activate, set the URL and restart the service.

**Cross-tenant reads return 0 rows in prod:** `SYSTEM_DATABASE_URL` is unset. The reconciler, OOO expiry sweep, and compliance-metric exporters use the BYPASSRLS `sysPool` from that DSN. Without it they fall back to the app pool (RLS-enforced, no tenant GUC set) and return 0 rows. Startup logs `"SYSTEM_DATABASE_URL not set — sysPool reuses app DSN; cross-tenant queries will be RLS-filtered"` — set it to a role with `BYPASSRLS` (e.g. `user_profile_migrator` or `admin_readonly`).

**Erasure reconciler failing on the replica bucket:** Check `iam_user_profile_signature_erasure_failed_total{error_reason="delete_replica"}`. Root cause is usually IAM — the pod role needs `SignatureReplicaListForGDPRErasure` + `SignatureReplicaDeleteForGDPRErasure` scoped to the replica bucket ARN with `aws:ResourceTag/GDPRErasureReplica=true`. See `deploy/iam/policy.json`.

---

# Design patterns to follow

**Adding a nullable column for GDPR scrub.** LLD §8.7 requires PII fields scrubbed to NULL (not empty string). If the column was originally `NOT NULL DEFAULT ''`, ship a `DROP NOT NULL` migration (see `000031_job_title_nullable`) and update `scanUser` to read via `*string` so pgx can map SQL NULL cleanly.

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
| `version_conflict` | Optimistic lock conflict | 409 | `record_version` mismatch; client must re-read + retry |
| `duplicate_request` | Idempotency-Key already in-flight | 409 | `POST /internal/users` with a key another concurrent request holds |
| `invalid_version` | Version expected but missing | 422 | Endpoint requires `expected_version` field |
| `invalid_delegate` | Delegate user not active or cross-tenant | 422 | Availability endpoint delegate validation failed |
| `invalid_timezone` | Unknown IANA timezone | 422 | `timezone` not in IANA database |
| `invalid_locale` | Invalid BCP-47 locale tag | 422 | `locale` failed BCP-47 parsing |
| `unknown_model` | LLM model not in allow-list | 422 | `preferred_model` not fetched from RAG & Generation Service |
| `invalid_channel` | Notification channel not in {email, sms, in_app, push} | 422 | Notification pref validation failed |
| `invalid_urgency_threshold` | Urgency not in {any, normal, high, critical} | 422 | Notification pref validation failed |
| `invalid_content_type` | Content-Type not image/png or image/jpeg | 422 | Signature upload content-type rejected (body-level) |
| `unsupported_media_type` | Content-Type not application/json | 415 | `RequireJSONContentType` middleware — HTTP-level protocol error |
| `invalid_status_transition` | PATCH cannot set status to deleted | 422 | LLD v10 — deletion must use DELETE endpoint |
| `invalid_size` | Signature image exceeds 1 MB | 413 | Signature upload size exceeded (Payload Too Large) |
| `hash_mismatch` | SHA-256 mismatch on signature confirm | 422 | Server-computed hash ≠ client-supplied hash |
| `invalid_ooo_window` | `ooo_until` before `ooo_from` | 422 | Availability OOO window inverted |
| `insufficient_permissions` | Caller lacks role to write this resource | 403 | AuthZ check failed |
| `missing_context` / `invalid_identity` | Missing or malformed identity headers | 401 | GUC bridge middleware rejection |
| `invalid_request` / `invalid_id` / `empty_batch` / `empty_patch` / `invalid_idempotency_key` / `too_many_ids` | Malformed body / bad UUID / etc. | 400 | Specific 400 codes per failure mode |
| `rate_limited` | Presign request limit exceeded | 429 | Too many presign requests (10/min/user) |
| `dependency_unavailable` | Required downstream is down | 503 | RAG allow-list not yet fetched, or transient AWS/S3/Valkey failure surfaced from a hard-dependency path |

Every error response uses the hybrid `ErrorResponse` shape (LLD §17 fields `{error, status, trace_id, request_id}` + legacy `{code, message, details}`). `code == error` always. Status mapping is enforced by `domainErrorStatus` in `internal/adapter/inbound/http/middleware.go` — any code not listed there falls through to 500.

---

**Document version:** 0.8 (aligned with platform-pgcommon v1.2.1, platform-gincommon v1.3.0, and platform-events v1.4.0; post-v10 hardening pass)

**Date:** June 2026

**Audience:** Platform engineering, SRE, developers contributing to this service
