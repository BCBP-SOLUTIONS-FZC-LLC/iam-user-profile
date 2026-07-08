# Key Design Decisions

1. **Composite FK `(user_id, tenant_id)` on child tables** — ensures child rows can never reference a user in a different tenant; closes a cross-tenant gap that a plain `REFERENCES users(id)` FK leaves open.

2. **Per-field `_overridden` flags** (`display_name_overridden`, `job_title_overridden`) — for federated users, allow the user to "lock" their chosen value against IdP overwrites on next login.

3. **Lazy self-provisioning (9.1a)** — close the window where user has a valid JWT but row doesn't exist yet; `GET /users/:id` (self) creates a minimal row.

4. **Org & Membership is OOO-with-delegate coordinator** (§2.3) — splits availability (presentation) from delegations (authoritative rerouting). User Profile holds only the display pointer; Org & Membership owns the full delegation grant and hard time bounds.

5. **Transactional outbox** — business row + event row commit atomically; no dual-write risk; at-least-once delivery.

6. **`record_version` not `updated_at` for concurrency** — timestamps collide under sub-millisecond concurrent writes; monotonic counter is reliable.

7. **POST (not GET) for batch reads** — 200 UUIDs × 37 chars each ≈ 7,400-char query string exceeds practical safe limits for browsers, proxies, CDNs.

8. **Signature presign constraints bound by S3 at upload time** — `Content-Type`, `content-length-range`, `SSE-KMS` are enforced at S3, not advisory checks by the service.

9. **Short cache TTL + best-effort invalidation** — correctness does not depend on invalidation being perfect, only timely; missed invalidation self-heals in ≤ 10 min.

10. **GUC-scoped RLS, not row-level trigger** — GUC is transaction-local so it cannot leak across pooled backend connections between unrelated requests.

# Extending the Service

- **New endpoint:** Add to route group in `main.go` → handler in `adapter/inbound/http/` → service method → repository method.
- **New cache key:** Add to `internal/adapter/outbound/valkey/`, update invalidation logic in handlers.
- **New notification type:** Add `event_type` string to open vocabulary; validated against an allow-list (no CHECK constraint — allows new types without migration).
- **LLM array field limits:** **`ValidateContextDocuments`** (≤ 10 items × ≤ 1000 chars) and **`ValidateTemplates`** (≤ 20 items × ≤ 500 chars) enforce LLD array limits. Both are called in `preferences_handler.go` `PutLLMPrefs`. DB-level `CHECK` constraints are in migration 017 as defense-in-depth.
- **New data field on user:** Add column to `users` table migration → domain entity → DTOs → endpoint response → tests.
- **New outbound event type:** Add struct to `internal/core/domain/events.go` → build in service → enqueue in transaction → document in §7.3.
- **Replace logger/tracer:** Implement `port.Logger`/`port.Tracer` in `internal/adapter/outbound/`, inject via `Config`.
- **Add another queue subscription:** Implement handler in `adapter/inbound/consumer/`, wire in `main.go`, add idempotency via `processed_events (id, consumer)`.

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

**OOO not expiring:** Check `runOOOSweep` background goroutine is running and `OOO_SWEEP_INTERVAL_SECONDS` is set; check `rls_violation_log` for GUC injection errors. `SweepExpiredOOO` calls `ResetExpiredOOO` (RETURNING clause) then enqueues `user.availability.changed` per expired row.

**Cross-tenant access alert:** Check `rls_violation_log` for the specific `row_tenant_id` and `app_tenant_id` (1% sample, so actual count ≈ 100×). Indicates either a service bug or an attack.

**Signature hash mismatch (422):** Client-supplied SHA-256 does not match server's recompute; client must re-presign, re-upload, and re-confirm with correct hash.

**SQS consumer idle at startup:** If `SQS_QUEUE_URL` points to a queue that does not exist yet, the startup probe catches the `QueueDoesNotExist` error and logs one WARN (`SQS queue does not exist — consumer idle; restart service to activate`), then starts the consumer with an empty URL (effectively idle). This prevents continuous error spam at MVP. To activate, create the queue and restart the service.

---

# Appendix — Error Codes

| Code | Error | Status | Meaning |
|------|-------|--------|---------|
| `user_not_found` | User not found in tenant | 404 | User `id` does not exist or is cross-tenant |
| `version_conflict` | Optimistic lock conflict | 409 | `record_version` mismatch; client must re-read + retry |
| `invalid_version` | Version expected but missing | 422 | Endpoint requires `expected_version` field |
| `invalid_delegate` | Delegate user not active or cross-tenant | 422 | Availability endpoint delegate validation failed |
| `invalid_timezone` | Unknown IANA timezone | 422 | `timezone` not in IANA database |
| `invalid_locale` | Invalid BCP-47 locale tag | 422 | `locale` failed BCP-47 parsing |
| `unknown_model` | LLM model not in allow-list | 422 | `preferred_model` not fetched from RAG & Generation Service |
| `invalid_channel` | Notification channel not in {email, sms, in_app, push} | 422 | Notification pref validation failed |
| `invalid_urgency_threshold` | Urgency not in {any, normal, high, critical} | 422 | Notification pref validation failed |
| `invalid_content_type` | Content-Type not image/png or image/jpeg | 422 | Signature upload content-type rejected |
| `invalid_size` | Signature image exceeds 1 MB | 422 | Signature upload size exceeded |
| `hash_mismatch` | SHA-256 mismatch on signature confirm | 422 | Server-computed hash ≠ client-supplied hash |
| `invalid_ooo_window` | `ooo_until` before `ooo_from` | 422 | Availability OOO window inverted |
| `insufficient_permissions` | Caller lacks role to write this resource | 403 | AuthZ check failed |
| `rate_limited` | Presign request limit exceeded | 429 | Too many presign requests (10/min/user) |

---

**Document version:** 0.6 (aligned with platform-pgcommon v1.1.1 and platform-events v1.3.0)

**Date:** June 2026

**Audience:** Platform engineering, SRE, developers contributing to this service
