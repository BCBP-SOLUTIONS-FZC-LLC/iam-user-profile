# Key Request Flows

## Provisioning (Endpoints 15–16)

1. **Event Consumer** (after HMAC verify + dedupe of Keycloak webhook) calls `POST /internal/users` with Keycloak `sub`, tenant, email, username, SAML attributes.
2. **User Profile:** `ON CONFLICT (id) DO UPDATE` — enriches lazily-created rows, clears `provisional` flag.
3. Seeds defaults: `user_llm_preferences`, `user_availability`.
4. Enqueues `user.provisioned` in **same transaction**.
5. On **subsequent** federated logins, Event Consumer calls `PATCH /internal/users/:id` to refresh SAML attributes (email always follows IdP; `display_name`/`job_title` respect per-field `_overridden` flags).

## Lazy self-provisioning (Endpoint 1, 9.1a)

When user requests `GET /api/v1/users/:id` (self) before Event Consumer has run:
1. Handler creates minimal row from trusted identity headers (`id`, `tenant_id`, `email`) with `provisional=true`.
2. Seeds defaults; enqueues `user.provisioned`.
3. Event Consumer's later `POST /internal/users` enriches the row via `DO UPDATE`.
4. Request for someone else's not-yet-provisioned id returns `404` (lazy creation is self-only).

## OOO with delegate (Endpoint 18, Org & Membership coordinator)

1. **User** → Org & Membership `POST /delegations`.
2. **Org & Membership (pre-flight):** Validate delegate active + same tenant (fails fast → 422).
3. **Org & Membership** → User Profile `PUT /internal/users/:id/availability` with OOO details.
4. **User Profile:** Re-validate delegate (defense-in-depth); fail 422 if race detected.
5. **User Profile:** `RunInTx{ UPSERT user_availability; Enqueue user.availability.changed }`.
6. **Org & Membership (only if step 5 succeeded):** `RunInTx{ INSERT delegations; Enqueue DelegationStarted }`.

**Order matters:** User Profile is called *before* Org & Membership commits its delegation row. This guarantees no `DelegationStarted` without a matching `user_availability` record.

## OOO expiry sweep (background, runOOOSweep)

`runOOOSweep` runs on `OOO_SWEEP_INTERVAL_SECONDS` (default 60 s) in a background goroutine started by `main.go`.

1. `availSvc.SweepExpiredOOO(ctx)` calls `repo.ResetExpiredOOO(ctx)`, which atomically sets `status='available'` for all rows where `status='ooo' AND ooo_until < now()`, returning the affected `(user_id, tenant_id)` pairs via `RETURNING`.
2. For each returned row, `SweepExpiredOOO` opens a new transaction and enqueues `user.availability.changed` (status=available, no delegate).
3. Each row is processed independently — one failing publish does not block the others.

**Event envelope fields emitted:** `id` (UUID), `type` = `"user.availability.changed"`, `time`, `specversion` = `"1"`, `actor` (system), `tenant_id`, `subject` (user_id).

## GDPR soft-delete (Endpoint 17, 8.7)

Reached only after HLD §8.9 active-workflow reconciliation passes upstream.

1. Handler checks if `status='deleted'` already; if so, 200 no-op (idempotent, replay-safe).
2. `RunInTx{`
   - `UPDATE users SET status='deleted', deleted_at=now(), email='deleted+{id}@invalid', username=NULL, display_name='Deleted user', credentials='{}', signature_key=NULL, phone=NULL`.
   - `DELETE user_availability, user_llm_preferences, user_notification_preferences, user_emails` (explicit; triggers don't fire on soft-delete).
   - `Enqueue user.deleted`.
3. Delete S3 signature object (best-effort, post-commit).
4. `DEL` all cache keys for the user.
5. User `id` retained for audit FK; PII scrubbed.

## Soft-deleted user visibility (LLD §5.4)

`FindByID` and `FindManyByIDs` both return soft-deleted users with `status: "deleted"`. Callers decide what to show — e.g. `GET /users/:id` returns the scrubbed record (`display_name = "Deleted user"`, `email = "deleted+{id}@invalid"`) so downstream callers can distinguish "not found" from "deleted". `user_not_found` is returned only when the record does not exist at all (cross-tenant or never provisioned).

## Maintenance sweep (background, runMaintenanceSweep)

`runMaintenanceSweep` runs once every 24 hours:

1. `sweeper.CleanOldRows(ctx, processedEventsTTL, rlsLogTTL)` deletes rows from `processed_events` older than `PROCESSED_EVENTS_TTL_DAYS` (default 7 days) and rows from `rls_violation_log` older than 30 days.
2. `runner.PrunePublished(ctx, processedEventsTTL, 1000)` deletes rows from `outbox_events` where `published_at IS NOT NULL` and the row is older than `PROCESSED_EVENTS_TTL_DAYS`. Deletes at most 1000 rows per call to keep lock hold time bounded.

# Concurrency & Consistency

## Optimistic concurrency (9.1)

All mutable endpoints use `record_version` (monotonic counter, not timestamp) for version control:
```go
UPDATE ... SET ... WHERE id=$1 AND record_version=$2
// 0 rows affected → 409 version_conflict with current version
```

Version is optional; omitting it is last-writer-wins. Reads return current version so clients can round-trip it.

## Transaction discipline (9.2)

All writes that emit an event use `pgcommon.RunInTx` → atomicity (business row + outbox row commit together, no dual-write risk). Contended paths may use `pgcommon.RunInTxWithRetry` for `40001`/`40P01` retries.
