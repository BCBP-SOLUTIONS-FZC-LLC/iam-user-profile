# Key Request Flows

## Provisioning (Endpoints 15–16)

1. **Event Consumer** (after HMAC verify + dedupe of Keycloak webhook) calls `POST /internal/users` with Keycloak `sub`, tenant, email, username, SAML attributes (optional `event_time` seeds `last_idp_sync_at`). A body `tenant_id` ≠ `x-tenant-id` is 400 `tenant_mismatch`; see `api-and-events.md` for the tenant-scoped `Idempotency-Key` (body fingerprint → 422 `idempotency_key_reuse`).
2. **`ProvisioningService.Provision`** reads the row first:
   - **soft-deleted** → 404 (never resurrected; `Upsert`'s conflict branch also has `WHERE users.deleted_at IS NULL`);
   - **fully provisioned** (`provisional=false`) → idempotent replay: returns the row, writes nothing, emits nothing;
   - **missing** → `UserRepository.Insert` (`ON CONFLICT DO NOTHING`). Only the inserter seeds defaults (`user_llm_preferences`, `user_availability`, primary email), touches `last_idp_sync_at` and enqueues `UserProvisioned` in the **same transaction**; a lost insert race falls through to enrichment;
   - **provisional stub** (lazy self-provision) → `LockLive(forUpdate)` + re-read inside the tx, then `Upsert` — enriches identity, flips `provisional=false` (one-way), one-way `source` promotion (`local → federated`), overridden fields (`display_name_overridden`, `job_title_overridden`) gate the diff. **`Upsert` never writes `status`** (a stub disabled by an IdP PATCH that overtook the create webhook stays disabled). Emits `UserUpdated` with the changed fields — never a second `UserProvisioned` — and does not reseed availability/LLM prefs.
3. On **subsequent** federated logins, Event Consumer calls `PATCH /internal/users/:id` to refresh SAML attributes (email always follows IdP; `display_name`/`job_title` respect per-field `_overridden` flags).
4. **Response is `200 OK`** (LLD §8.8.15) — 200 whether the row was created, enriched or replayed. `POST` does not return 201 for this endpoint.

### PATCH `status=deleted` rejection (LLD v10)

`PATCH /internal/users/:id` with `{"status": "deleted"}` is rejected with **422 `invalid_status_transition`**. Deletion must go through `DELETE /internal/users/:id` which runs the PII scrub + inbound-delegate sweep in a single transaction. A PATCH would flip the flag without scrubbing, leaving the row identifiable and other users still delegated to it.

## PatchIdentity recency guard (LLD v10)

`PATCH /internal/users/:id` accepts an optional `event_time` (RFC 3339) representing when the IdP produced the change. `PatchIdentity` returns `PatchIdentityResult{User, Skipped}`:

1. Load the current row (RLS-scoped).
2. **Terminal-state guard (EC-Q10 follow-up fix):** if the loaded row's `status == 'deleted'`, return `ErrUserNotFound` (404) — same idiom as `UserService.GetUser` (see "Soft-deleted user reads" below). `FindByID` returns soft-deleted rows by design (§5.4), and `PatchIdentity` previously had no check for this, unlike `Provision`'s explicit resurrection guard and `SoftDelete`'s own idempotency check. Without it, a reordered/replayed webhook — e.g. a stale `{"status":"active"}` PATCH delivered after the delete — would flip `status` away from `'deleted'` in `Update` while `deleted_at` stayed set, producing a partially-undead row. Fixed at two layers: the service-layer check here, plus a defense-in-depth `AND deleted_at IS NULL` added to `Update`'s SQL `WHERE` clause (mirroring `Upsert`'s existing resurrection guard) — a concurrent `SoftDelete` landing between `FindByID` and `Update` now makes `Update` a no-op (0 rows affected) that surfaces as the existing `ErrUserNotFound` ("user not found or already deleted") rather than silently reactivating the row.
3. If `event_time` is present AND `event_time < users.last_idp_sync_at`, return `{User: current, Skipped: true}` — the patch is stale (out-of-order Keycloak webhook delivery).
4. Otherwise apply the patch and `TouchLastIdpSync` (bumps `last_idp_sync_at`) in the same transaction.
5. Handler translates `Skipped=true` into HTTP 200 with the current record and increments `iam_user_profile_stale_idp_sync_skipped_total`; the client sees an idempotent no-op, not an error.

## Inbound-delegate sweep — transactional (LLD v10)

Whenever a user becomes non-usable as a delegate — soft-delete (endpoint 17) **and** status → `disabled` (via PATCH) — the service calls `sweepInboundDelegatesTx` **inside** the same `RunInTx` block that owns the users UPDATE. Everything commits atomically:

1. `availabilityRepo.ClearInboundDelegates(txCtx, tenantID, userID)` — UPDATEs every `user_availability` row where `delegate_user_id = userID` to `NULL` (partial index `idx_user_avail_delegate` scopes the scan) and returns each affected delegator's **full, actual availability row** (`status`/`ooo_from`/`ooo_until`/`note`, `delegate_user_id` now nil) via `RETURNING user_id, status, ooo_from, ooo_until, note` — `[]*domain.Availability`, not bare user IDs (`port.AvailabilityRepository.ClearInboundDelegates`'s return type, changed from `[]uuid.UUID`).
2. For each affected delegator, `pub.EnqueueCtx(txCtx, UserAvailabilityChanged)` built directly from that returned row — enqueued via the **tx-bound publisher** so events commit atomically with the write. **Bug fix (Bug 2):** this used to build the event from a synthetic `domain.Availability{Status: available}` regardless of the delegator's real status — an OOO delegator whose delegate got disabled was wrongly reported as `available` with no `ooo_from`/`ooo_until`. Fixed by reading the actual row (step 1's widened `RETURNING`) instead of hardcoding it.
3. Only after the tx commits: `invalidateDelegatorCaches(ctx, ...)` tombstones (`Cache.Invalidate`) `up:user:{tenant}:{delegator}` and `up:llmctx:{tenant}:{delegator}` for each affected delegator. Post-commit is deliberate — cache invalidation before commit could cache stale reads.

A crash between the primary write and the sweep is impossible: they're the same transaction. The old design ran the sweep post-commit with the parent `ctx` (no tx-bound publisher), silently dropping events.

## Lazy self-provisioning (Endpoint 1, 9.1a)

When user requests `GET /api/v1/users/:id` (self) before Event Consumer has run:
1. `UserService.EnsureSelfProvisioned` (best-effort `SetNX` on `provision:lock:{user}`, 30 s) creates a minimal row from trusted identity headers (`id`, `tenant_id`, `email`) with `provisional=true`, via `Insert` (`ON CONFLICT DO NOTHING`) — of two concurrent creates only the inserter proceeds.
2. The inserter seeds defaults and enqueues `UserProvisioned`.
3. Event Consumer's later `POST /internal/users` enriches the stub (`LockLive` + `Upsert`, clears `provisional=false`) and emits `UserUpdated`, not a second `UserProvisioned`.
4. Request for someone else's not-yet-provisioned id returns `404` (lazy creation is self-only).

## OOO with delegate (Endpoint 18, Delegation Service coordinator)

1. **User** → Delegation Service (`iam-delegation`) `POST /delegations`.
2. **Delegation Service (pre-flight):** Validate delegate active + same tenant (fails fast → 422).
3. **Delegation Service** → User Profile `PUT /internal/users/:id/availability` with OOO details — **skipped entirely if `starts_at` is genuinely in the future** (DLG-D25 cross-service future-OOO bug fix): Delegation Service creates the row `scheduled` instead and its own `delegation-activation` cron makes this call later, once `starts_at` is reached.
4. **User Profile:** Re-validate delegate (defense-in-depth); fail 422 if race detected. **`SetAvailability` also guards on its own side**: even when called immediately, if the request's `ooo_from` is in the future (more than clock-skew tolerance), the row keeps the caller's *current* status — the OOO window fields are persisted, but `status` only flips to `ooo` once User Profile's own forward sweep (`ActivatePendingOOO`, see below) reaches `ooo_from`. Belt-and-suspenders with step 3: this guard holds regardless of what any caller sends. Scheduling rules (`SetAvailability` / `scheduleFutureOOO` / `validateOOOWindow`): status `ooo` — and any future window kept under another status — needs both `ooo_from` and `ooo_until` (until > from, ≤ 180 days) or 422 `invalid_ooo_window`; a **non-`ooo` status with a window that has already started drops that window** (otherwise the activation sweep would flip the user straight back to `ooo`), while a future window is kept as a scheduled absence; while an absence is in progress, a new future window starting no later than the current end **extends** it (status stays `ooo`), and one starting after the current end is **409 `ooo_window_conflict`** until the current absence ends. The write takes `LockLive(forUpdate)` on the user and `LockLive(FOR SHARE)` on the delegate, which must be `active` (else 422 `invalid_delegate`).
5. **User Profile:** `RunInTx{ UPSERT user_availability; Enqueue UserAvailabilityChanged }`.
6. **Delegation Service (only if step 5 succeeded):** `RunInTx{ INSERT delegations; Enqueue DelegationStarted }`.

**Order matters:** User Profile is called *before* the Delegation Service commits its delegation row. This guarantees no `DelegationStarted` without a matching `user_availability` record.

**Delegate disabled while a delegation is active (Bug 2/2a):** `PatchIdentity(status=disabled)` runs the inbound-delegate sweep above (clears the pointer, publishes an accurate `UserAvailabilityChanged`) — but ending the now-orphaned `delegations` row is Delegation Service's job, not User Profile's: it consumes this service's `UserStatusChanged{new_status:disabled}` event on `iam.user.events` (a second SNS subscription onto its `delegation-cascade-q`, filtered `EventType=UserStatusChanged`; LLD rev 0.65 — previously `UserUpdated`) and calls `EndForDisabledDelegate`, which ends the delegation (`ended_reason=delegate_disabled`) and emits `DelegationEscalationRequested` to `tenant_admin`/`tenant_owner`. See `iam-delegation`'s LLD §11.5a/§11.5b for the full cascade — this service's only role is publishing the transition: `UserStatusChanged{previous_status, new_status}`, plus the `status` field on the co-emitted `UserUpdated`, which iam-delegation's pre-cutover build still reads (hence the two-type cutover filter on `delegation-cascade-q`, see `api-and-events.md`).

## OOO expiry sweep (background, runOOOSweep)

`runOOOSweep` runs on `OOO_SWEEP_INTERVAL_SECONDS` (default 60 s) in a background goroutine started by `main.go`. **Requires the `sysPool` (BYPASSRLS)** — `SYSTEM_DATABASE_URL` is required outside dev (`validateRequiredEnv` panics at startup without it); in dev the fallback app DSN makes the sweep see no rows. Each tick calls **both** sweeps below, in order — activation first, then expiry — every tick, not on separate schedules.

1. `availSvc.ActivatePendingOOO(ctx)` calls `repo.ActivatePendingOOOAtomic(ctx, enqueueFn)` first (cross-service future-OOO bug fix, DLG-D25) — the forward direction, activating a row whose `ooo_from` has been reached but whose `status` isn't `ooo` yet (deferred there by `SetAvailability`'s future-`ooo_from` guard above). A single `UPDATE ... RETURNING` handles two outcomes: if `ooo_until` is still ahead (or unset), it activates (`status → ooo`); if `ooo_until` has *also* already elapsed (the service was down through the whole window), it clears the stale scheduling fields instead of activating a window that's already closed. Type-asserted via the optional `port.OOOActivator` capability interface, not a required method on `AvailabilityRepository` — avoids touching the many hand-rolled test fakes that implement only the core interface; no-ops with a log if the injected repo doesn't implement it (the real `*postgres.AvailabilityRepository` always does).
2. `availSvc.SweepExpiredOOO(ctx)` calls `repo.ResetExpiredOOOAtomic(ctx, enqueueFn)` second — the expiry direction:
   - Uses `sysPool.Query` to SELECT expired candidates cross-tenant.
   - Opens a per-row `sysPool.BeginTx`, UPDATEs the row with a CAS predicate that re-checks expiry (so a concurrent user PUT flipping back to `available` doesn't double-emit), then invokes `enqueueFn(ctx, tx, &Availability{})` — publisher enqueues the event on the same transaction, commits together.
3. Each row (in either sweep) is processed independently — one failing publish does not block the others.
4. Both return the count of successfully processed rows plus the first error (if any); `runOOOSweep` aggregates both errors for its shared exponential backoff (up to 10 min on repeated failures of either sweep).

**Event envelope fields emitted (both sweeps):** `id` (UUID), `type` = `"UserAvailabilityChanged"`, `time`, `specversion` = `"1"`, `actor` (system), `tenant_id`, `subject` (user_id). The partial index `user_availability_ooo_activation_idx` in `000001_schema` (`CREATE INDEX user_availability_ooo_activation_idx ON user_availability (ooo_from) WHERE status <> 'ooo' AND ooo_from IS NOT NULL`) keeps the activation sweep's candidate SELECT cheap, mirroring `idx_user_avail_ooo`'s role for expiry.

## GDPR soft-delete (Endpoint 17, 8.7)

Reached only after HLD §8.9 active-workflow reconciliation passes upstream. Returns **200 OK** (LLD §8.8.17) — idempotent, so repeated deletes for the same user id also return 200.

1. `ProvisioningService.SoftDelete` checks if `status='deleted'` already; if so, 200 no-op (idempotent, replay-safe).
2. `RunInTx{`
   - `LockLive(forUpdate)` — locks the live row and returns the **previous status** (read inside the tx, so a disable committing after the pre-tx snapshot yields disabled→deleted, not active→deleted). A concurrent delete that committed first makes this `ErrUserNotFound` → treated as idempotent success, no second `UserDeleted`.
   - `UPDATE users SET status='deleted', deleted_at=now(), email='deleted+{id}@invalid', username=NULL, display_name='Deleted user', display_name_overridden=false, job_title=NULL, job_title_overridden=false, timezone='UTC', locale='en-US', credentials='{}', signature_erasure_pending=(signature_key IS NOT NULL), phone=NULL` — full PII scrub (see `user_repository.go:SoftDelete`; GDPR Art. 17). **`job_title` is scrubbed to `NULL` per LLD §8.7 (the column is nullable). `signature_key`/`signature_image_hash` are deliberately NOT nulled here (correction, LLD rev 0.31) — they are preserved while `signature_erasure_pending=true` so the reconciler knows which S3 object to version-erase, and only nulled later by `ClearSignatureErasurePending` on confirmed erasure; do not call S3 inline.**
   - `DELETE user_availability, user_llm_preferences, user_notification_preferences, user_emails` (explicit; triggers don't fire on soft-delete). Scoped by `(user_id, tenant_id)` because `user_id` is not globally unique — the composite `(id, tenant_id)` primary key allows the same `id` to exist in more than one tenant.
   - `Enqueue UserDeleted` and `UserStatusChanged{previous_status, new_status=deleted}` via the tx-bound publisher.
   - `sweepInboundDelegatesTx(txCtx, tenantID, userID, "soft_delete")` — clears every row where this user was someone else's delegate + enqueues `UserAvailabilityChanged` per affected delegator (LLD v10; see "Inbound-delegate sweep" above). ALL of this commits atomically.
   `}`
3. Post-commit: `invalidateDelegatorCaches` for affected delegators; `Invalidate` (tombstone) all cache keys for the deleted user (`up:user`, `up:llmctx`, `up:sig`, `up:notif`).
4. User `id` retained for audit FK; PII scrubbed.
5. **S3 signature erasure runs out-of-band** — see next flow.

## Signature erasure reconciler (LLD v10)

The signature S3 bucket has versioning enabled; deleting every historic version can require dozens of `DeleteObjectVersion` calls per user. Doing this inside the soft-delete transaction extends the request tail latency and couples DB commit to S3 availability. The LLD v10 design moves it to an out-of-band CronJob and — since LLD §8.7 K2 requires cross-region erasure — sweeps both primary and replica buckets:

1. **SoftDelete (in transaction):** sets `signature_erasure_pending=true` on `users` when the row had a `signature_key`.
2. **Reconciler CronJob** (`cmd/reconciler/`, every 5 minutes; see `deploy/helm/templates/signature-erasure-cronjob.yaml`) — **uses the sysPool (`SYSTEM_DATABASE_URL`, BYPASSRLS) for the cross-tenant enumeration**:
   1. `ListSignatureErasurePending(ctx, batch=SIGNATURE_ERASURE_RECONCILE_BATCH)` returns `[]port.PendingErasure{UserID, TenantID, SignatureKey}` from `sysPool`.
   2. For each row: `objectStore.DeleteAllVersions(ctx, signatureKey)` — walks `s3.ListObjectVersions(prefix=signatureKey)` (paginated), issues `DeleteObjects` per page against the **primary** bucket. When `S3_REPLICA_BUCKET` is set, repeats against the **replica** bucket. A replica-side failure is wrapped with the prefix `"replica bucket %q:"` so the reconciler classifies by `error_reason=delete_replica`.
   3. On both-buckets success: `ClearSignatureErasurePending(tenantID, userID, erasedKey)` via `sysPool` — clears the flag and the key/hash/version **only while the row is still pending on the key it erased** (a row whose key changed after the list keeps it). A version S3 refuses inside a successful `DeleteObjects` (per-object `Errors`) fails the erasure, so the flag stays set.
   4. On any failure: leave the flag set; the next tick retries. `iam_user_profile_signature_erasure_failed_total{error_reason=...}` is incremented with the reason label (`list_error`, `delete_primary`, `delete_replica`, `clear_flag`).
   5. At the end of every run `pushMetrics` pushes the registry to `PROMETHEUS_PUSHGATEWAY_URL` (job `iam-user-profile-reconciler`, grouping `cronjob="signature-erasure"`, replacing the previous run's group) — a CronJob is never scraped, so this is the only way the failure counter (and `IAMUserProfileSignatureErasureFailing`) reaches Prometheus. Unset URL skips the push (dev only — see below).

   Before any of this the binary exits outside dev (`APP_ENV` not `local`/`dev`/`test`) if `SYSTEM_DATABASE_URL` or `PROMETHEUS_PUSHGATEWAY_URL` is unset, or if the system role cannot bypass RLS or lacks UPDATE — the RLS-scoped fallback would list zero pending rows and silently never erase anything, and unpushed failures would never alert.
3. **Server-side gauge exporter** (`runSignatureErasurePendingExporter` in `cmd/server/main.go`, 5-min tick): scrapes `CountSignatureErasurePending` → sets `iam_user_profile_signature_erasure_pending` gauge, and `CountSignatureErasurePendingStale` (default 15 min threshold) → sets `iam_user_profile_signature_erasure_pending_stale` gauge. Both run from long-running server pods so Prometheus always sees a live series (the reconciler pod exits between scrapes, so scraping it directly would leave gaps).

The reconciler runs under its own least-privilege IRSA role (`iam-user-profile-reconciler`, `deploy/iam/reconciler-policy.json`, its own ServiceAccount): `s3:ListBucketVersions`/`s3:ListBucket` and `s3:DeleteObjectVersion` on the **primary** signature bucket, and the same on the **replica** bucket ARN (scoped by the `GDPRErasureReplica` tag condition). The API server's role cannot delete or list versions.

## Soft-deleted user reads (LLD §5.4 + §8.7 GDPR Art. 17)

`FindByID` and `FindManyByIDs` **return** soft-deleted users with their scrubbed row (`status='deleted'`, `email='deleted+<id>@invalid'`, `display_name='Deleted user'`, `phone`/`job_title`/`credentials` null). LLD §5.4 mandates this: dashboards and audit views reference historical assignees (e.g. `"Approved by <deleted user>"`), so omitting deleted rows would break those surfaces. The `email` sentinel is a non-null value so historical audit views can distinguish a scrubbed row from a live user with no primary email.

Endpoint behavior:
- **`GET /users/:id`** (directory read, LLD §5.4): returns `200 OK` with the scrubbed row and `status="deleted"`. `availability` is omitted (`user_availability` is hard-deleted per LLD §8.7). Uses `UserService.GetUserForDirectory`.
- **`POST /users:batch`**: deleted users appear in the `users` array with scrubbed fields; only truly-absent IDs land in `missing[]`.
- **Child endpoints** (`/llm-preferences`, `/notification-preferences`, `/availability`, `/signature` mutations): still return `404 user_not_found` for deleted users. Their child rows are hard-deleted (LLD §8.7), so there is nothing to operate on. These endpoints use `UserService.GetUser` which converts `status='deleted'` → `ErrUserNotFound`.

The reconciler bypasses even the LLD §5.4 read path — it uses `ListSignatureErasurePending` (a dedicated method that reads the pending set directly on the BYPASSRLS `sysPool`).

## Maintenance sweep (background, runMaintenanceSweep)

`runMaintenanceSweep` runs a first pass 1–5 min (jittered) after start, then every 24 hours (`runMaintenancePass`):

1. `sweeper.CleanOldRows(ctx, rlsLogTTL)` deletes `rls_violation_log` rows older than 30 days (the **`occurred_at`** column), then each consumer's `inbox.Store.Prune(ctx, processedEventsTTL, 1000)` (platform-events) deletes that consumer's `processed_events` rows older than `PROCESSED_EVENTS_TTL_DAYS` (default 8 days, PE-1).
2. `runner.PrunePublished(ctx, outboxRetention, 1000)` deletes rows from `outbox_events` where `published_at IS NOT NULL` and the row is older than `OUTBOX_RETENTION_DAYS` (default 8 days) — a dedicated retention knob, **not** `processedEventsTTL`/`PROCESSED_EVENTS_TTL_DAYS` (an earlier revision conflated the two; fixed — see CHANGELOG). 1000 rows per call (short lock hold), looped until a short batch (caught up) or 1000 batches per pass.

## Compliance-metric exporters (background)

Three server-side goroutines populate the compliance gauges from the long-running pods so Prometheus sees stable series:

- `runProvisionalStaleExporter` (5-min tick, 15-min staleness threshold) → `iam_user_profile_provisional_users_stale`.
- `runSignatureErasurePendingExporter` (5-min tick, 15-min stale threshold) → `iam_user_profile_signature_erasure_pending` + `iam_user_profile_signature_erasure_pending_stale`.
- `runRLSViolationExporter` (every 1 min, claims unexported rows exactly once across replicas) → `iam_rls_violations_total{violation_type}` counter.

The provisional-stale and erasure-pending exporters use the `sysPool` (`SYSTEM_DATABASE_URL`, BYPASSRLS role) so the queries see every tenant. The RLS-violation exporter's `ClaimRLSViolations` (batches of 5000, `FOR UPDATE SKIP LOCKED`, stamps `exported_at`) also prefers the sysPool — `rls_violation_log` is owned by the migrator role — falling back to the app pool, which then needs UPDATE on it; counts are recorded through `metrics.AddRLSViolations`.

# Concurrency & Consistency

## Optimistic concurrency (9.1)

All mutable endpoints use `record_version` (monotonic counter, not timestamp) for version control:
```go
UPDATE ... SET ... WHERE id=$1 AND deleted_at IS NULL AND record_version=$2
// $2 = the caller's expected_version, else the version of the snapshot the
// service read. 0 rows → re-checked in the same tx: live row, version moved →
// version_conflict (pinned: 409, no version in the body; unpinned: the service
// re-reads and re-applies, retryOnVersionConflict); missing or soft-deleted
// row → user_not_found (404)
```

The version is optional for the client, but `UserRepository.Update` (a full-row write from a pre-tx snapshot) always compare-and-swaps: without a pinned version the service retries on a fresh snapshot (up to 3 attempts), so a PATCH never reverts a concurrent commit — an IdP disable, a signature-erasure request. A pinned stale version fails even on a no-op. `PatchIdentity` (recency guard re-evaluated on retry), signature confirm/delete use the same loop; `ClearDelegatePointer` CASes the availability row. Reads return the current version so clients can round-trip it.

**Delegation clear.** `ClearDelegatePointer(ctx, tenant, user, endedDelegate)` clears only while the pointer still names `endedDelegate` (the `DelegationEnded.delegate_user_id` (falling back to `delegate_id`, which iam-delegation still sends); `nil` from DEL-6 clears whatever is set), writes nothing when the pointer is empty or the user is soft-deleted, and CASes the row — a late event for an old delegation cannot wipe a newer delegate.

**Soft-deleted users.** Every write path returns 404 for a soft-deleted user (also via the cache-hit path of `GetUser`), so GDPR-erased child rows are never recreated; `SoftDelete` itself is guarded by `deleted_at IS NULL` (a concurrent second delete emits no second `UserDeleted`).

## Transaction discipline (9.2)

All writes that emit an event use `pgcommon.RunInTx` → atomicity (business row + outbox row commit together, no dual-write risk). Contended paths may use `pgcommon.RunInTxWithRetry` for `40001`/`40P01` retries.

**Split tx / post-commit pattern.** For cross-aggregate side effects (like the inbound-delegate sweep), the correctness-critical work happens inside `RunInTx`:

- DB writes across the aggregate boundary (`ClearInboundDelegates`).
- Outbox event enqueues via the tx-bound publisher (`port.EventPublisherFromContext(txCtx)`).

Cache invalidation happens **after** `RunInTx` returns successfully, because:

- Cache invalidation before commit would race with concurrent reads and re-populate stale data.
- Even post-commit, a reader that loaded the row before the commit could back-fill afterwards. So `Invalidate` writes a 60 s tombstone (not `DEL`), and back-fills use `Fill` (`SET NX`), which cannot overwrite it (LLD rev 0.63).
- Cache invalidation failures are recoverable (next TTL expiry heals) and must not roll back the primary write.

Callers use two symmetric methods: `sweepInboundDelegatesTx(txCtx, ...)` inside the tx returns the affected delegator IDs; `invalidateDelegatorCaches(ctx, ..., affected, op)` runs after commit.

## Shutdown ordering (LLD §15.3, corrected)

`cmd/server/main.go` orders shutdown deliberately:

1. `srv.Shutdown(shutdownCtx)` — stop accepting new HTTP requests, drain in-flight (30 s max).
2. `outboxRunner.Stop()` — publishes events committed before shutdown; honours `OUTBOX_DRAIN_TIMEOUT` (30 s).
3. `cancelBackgroundWork()` — cancels the ctx used by OOO sweep, model fetcher, exporters, SQS consumer.
4. `sqsConsumer.Stop()` / `delegationConsumer.Stop()` — wait for in-flight handlers, bounded by `SQS_DRAIN_TIMEOUT` (Helm `10s`; library default 30 s would overrun the grace period); the two consumers stop **in parallel**. An interrupted handler is redelivered.
5. `cache.Close()` — after every HTTP-driven cache read has completed.
6. `pool.DrainAndClose` / `sysPool.DrainAndClose` — wait for in-flight `WithConn`/`RunInTx`, then close, on their **own 5 s deadline** (`poolDrainCtx`; step 1's `shutdownCtx` has normally expired by then). Budget: 85 s grace = 5 preStop + 30 HTTP + 30 outbox + 10 SQS + 5 pool drain + 5 buffer.
7. Flush tracing and logs.

Budget: 5 s preStop + 30 s HTTP + 30 s outbox + 10 s SQS + 5 s pool drain + 5 s buffer = `terminationGracePeriodSeconds: 85`.

Step 2 MUST come before step 3. The outbox Runner respects the ctx passed to `Start()`, so cancelling before `Stop()` would make the runner exit its poll loop immediately and turn `DrainTimeout` into a no-op — events committed during HTTP drain would be lost on pod rollover.

## Per-user write serialisation (LLD rev 0.66)

Every per-user write takes `UserRepository.LockLive(txCtx, tenant, user, forUpdate=true)` — `SELECT … FOR NO KEY UPDATE` on the live `users` row — as the first statement of its transaction: `SetAvailability`, `ClearDelegatePointer`, `UpdateLLMPrefs` (which now reads and merges inside the tx), `ReplaceNotifPrefs` (`PreferencesService.WithUserLock`), `SoftDelete` (reads `previous_status` from it) and `Provision`'s enrichment path. A soft-deleted or missing row returns `ErrUserNotFound`, so no write re-creates child rows a GDPR delete erased. A delegate being set is locked `FOR SHARE` and must be active, so a concurrent disable either wins first (→ 422 `invalid_delegate`) or waits and then its inbound-delegate sweep clears the new pointer. The lock also gives the outbox's per-user ordering key a single row to serialise on across tables. Lazy self-provision and new-user `Provision` use `Insert` (ON CONFLICT DO NOTHING) — the row that exists wins, and only the inserter emits `UserProvisioned`.

