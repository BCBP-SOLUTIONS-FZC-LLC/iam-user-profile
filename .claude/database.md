# Database Schema

**Database:** `user_profile` on shared RDS PostgreSQL Multi-AZ (HLD §7.1), fronted by PgBouncer in transaction-pooling mode.

**Pool configuration** (`cmd/server/main.go`):
```go
pgCfg, warnings := pgcommon.ConfigFromEnv() // reads PG_BOUNCER_MODE, PG_MAX_CONNS, PG_MIN_CONNS, PG_STATEMENT_TIMEOUT, PG_LOCK_TIMEOUT, etc.
pgCfg.DSN = pgadapter.DSNFromEnv()          // = ConfigFromEnv().DSN verbatim
pgCfg.GUCProvider = pgcommon.GUCSetFromContext
pgCfg.Logger = pgadapter.NewLoggerAdapter(log)
pgCfg.Tracer = gincommon.NewSpanTracer(serviceName) // db.query spans through gincommon's TracerProvider
pool, err := pgcommon.NewPool(ctx, pgCfg)
```
**Timeouts:** `PG_STATEMENT_TIMEOUT` (Helm/`.env-example` `5s`) and `PG_LOCK_TIMEOUT` (`2s`) are platform-pgcommon's `Config.StatementTimeout` / `LockTimeout`, applied to every transaction with `SET LOCAL` — unlike a DSN `options=-c …` startup parameter (the removed local `ApplyStatementTimeout`), that holds behind PgBouncer transaction pooling. Migrations (`pgcommon.MigrationDSNFromEnv`) get no statement timeout — only `migrate.Runner`'s own 30 s `lock_timeout`. A statement timeout (57014) or lock timeout (55P03) surfaces as 503 `dependency_unavailable` (`wrapConnErr` → `isDBUnavailable`).
`PGBouncerMode` is env-driven via `ConfigFromEnv` (not hand-rolled in main). This repo ships with `PG_BOUNCER_MODE=true` in both `.env-example` and `deploy/helm/values.yaml` — every environment (local dev via docker-compose PgBouncer, staging, production) runs in simple-protocol mode. Set to `false` only for direct-Postgres debugging without PgBouncer in front.

**PgBouncer simple-protocol JSONB caveat:** `PGBouncerMode: true` sets `pgx.QueryExecModeSimpleProtocol`. In this mode pgx cannot encode Go types (e.g. `map[string]string`) as JSONB using the binary protocol — it falls back to `fmt.Sprintf("%v", ...)` which produces `"map[]"`, causing a PostgreSQL parse error. Any JSONB column must be pre-serialized with `json.Marshal` and passed as `string`. See `user_repository.go` `Upsert`/`Update` for the pattern. **Test pool in `test/fixtures/db.go` uses `PGBouncerMode: false`** (extended protocol), so integration tests will not catch this class of bug.

**Per-user row lock:** `UserRepository.LockLive(tenant, user, forUpdate)` runs `SELECT status FROM users WHERE id=$1 AND tenant_id=$2 AND deleted_at IS NULL FOR NO KEY UPDATE` (or `FOR SHARE` when `forUpdate=false`, used for a delegate being referenced) as the first statement of every per-user write transaction; no row → `ErrUserNotFound`. See `flows-and-concurrency.md` → *Per-user write serialisation*.

**Core tables:**

| Table | Purpose | Tenant-scoped | RLS |
|-------|---------|----------------|-----|
| `users` | Core identity record (Keycloak `sub` = `id`) | Yes | Yes |
| `user_availability` | OOO/busy status + delegate pointer | Yes | Yes |
| `user_llm_preferences` | Model, tone, templates, context docs | Yes | Yes |
| `user_notification_preferences` | Channel + urgency per event type | Yes | Yes |
| `user_emails` | Email addresses (primary + history) | Yes | Yes |
| `processed_events` | SQS consumer idempotency — platform-events' `inbox` ledger; `event_id uuid` (UUID envelope ids only), PK `(event_id, consumer)`, pruned by `inbox.Store.Prune` | No | No |
| `rls_violation_log` | Sampled GUC mismatch events for RLS violation monitoring | No | No |

**RLS enforcement (Layer 2, HLD §7.2):**
- Every tenant-scoped table has `tenant_id uuid NOT NULL` and an RLS policy keyed on `app.tenant_id` GUC.
- GUC is injected transaction-locally by `platform-pgcommon` from `gincommon.RequestContext`.
- Service role (`user_profile_app`) lacks `BYPASSRLS`; migrations run as separate `user_profile_migrator` role.
- Fail-closed: missing/malformed GUC → 0 rows returned, no error.
- `rls_violation_log` itself has RLS **disabled** (`ALTER TABLE ... DISABLE ROW LEVEL SECURITY` + `NO FORCE ROW LEVEL SECURITY` in `000001_schema.up.sql`) so `log_rls_violation()` — invoked from RLS-policy triggers — cannot recurse into itself.

**BYPASSRLS pool for cross-tenant reads (LLD §4.4):**
The service uses a **second** `*pgcommon.Pool` (`sysPool`) built from `SYSTEM_DATABASE_URL` via `pgadapter.SystemPoolConfig` in `cmd/server/main.go` and `cmd/reconciler/main.go`:
```go
sysPool, err := pgcommon.NewPool(ctx, pgadapter.SystemPoolConfig(pgadapter.SystemDSNFromEnv(), log))
```
`SystemPoolConfig` copies `ConfigFromEnv` (sizing, lifetimes, timeouts) and forces `PGBouncerMode: true` unconditionally — the sysPool still routes through PgBouncer in production even though it deliberately omits `GUCProvider` (BYPASSRLS role). A bare `pgcommon.Config{DSN, Logger}` literal would leave `PGBouncerMode` at the Go zero-value `false`, breaking transaction-pooling deployments. It also sets `PoolName = "system"` (`SystemPoolName`) so its `platform_db_*` series stay separate from the app pool's `"default"`, and zeroes `MinConns` unless `PG_MIN_CONNS` is set (PgBouncer manages backends).

In production `SYSTEM_DATABASE_URL` targets a `BYPASSRLS` role that can also write — the migrator role — because the reconciler, the OOO sweeps and the RLS-violation export UPDATE through it. **Not `admin_readonly`**: that role is NOLOGIN and SELECT-only; both binaries refuse to start on a system role without UPDATE (`PoolRolePosture.CanWrite`; server `checkPoolRoles`, reconciler startup). **Required outside dev:** `validateRequiredEnv` (server) and `cmd/reconciler` refuse to start without it; in dev it falls back to `DSNFromEnv()` with a startup warning, and cross-tenant queries then return zero rows under RLS. Helm passes it from the Secret; locally `.env-example`/docker-compose point it at `user_profile_migrator`. `/readyz` reports it as `sys_database`. The BYPASSRLS pool is used by:

- OOO expiry sweep (`AvailabilityRepository.ResetExpiredOOOAtomic` — needs to see every tenant's expired rows).
- Signature-erasure reconciler (`UserRepository.ListSignatureErasurePending` / `ClearSignatureErasurePending`).
- Compliance-metric exporters (`CountProvisionalStale`, `CountSignatureErasurePending`, `CountSignatureErasurePendingStale`).
- RLS-violation export (`MaintenanceSweeper.ClaimRLSViolations` stamps `exported_at` — prefers the sysPool, falls back to the app pool, which then needs UPDATE on `rls_violation_log`).

The regular `pool` (RLS-enforced) still handles every tenant-scoped request path.

**PostgreSQL roles (LLD §4.3 / §4.4):**
- `user_profile_app` — runtime role, RLS-enforced (`NOSUPERUSER NOBYPASSRLS`). `cmd/server` panics at startup if the app pool's role is a superuser or `BYPASSRLS` (`checkPoolRoles` → `pgadapter.PoolRolePosture`).
- `user_profile_migrator` — runs migrations (owns the schema) and is the `BYPASSRLS` system-pool role. Outside dev both binaries refuse a system pool that cannot bypass RLS.
- **Local = production.** docker-compose's `POSTGRES_USER` is a separate bootstrap superuser (`postgres`) used only by `scripts/init-db.sql`, which creates the two roles and `ALTER DEFAULT PRIVILEGES FOR ROLE user_profile_migrator` grants (DML, sequences, function EXECUTE) to the app. `make rls-check` proves RLS is enforced locally. A volume from before this split has a superuser app role — `make docker-reset` once.
- `admin_readonly` — compliance/support reader, `NOLOGIN BYPASSRLS`, `SELECT` only on the five tenant tables + `rls_violation_log` + `processed_events` (provisioned in `000001_schema.up.sql`). Terraform provisions the password / IAM mapping externally.

**Migrations:** `internal/adapter/outbound/postgres/migrations/000001_schema.up.sql` / `.down.sql` — a consolidated pair containing the base schema: extensions, ENUM types, `app_tenant_id()`, all seven tables (`users`, `user_availability`, `user_llm_preferences`, `user_notification_preferences`, `user_emails`, `processed_events`, `rls_violation_log`) with every column/default/PK/CHECK, every index, the trigger functions (`touch_row`, `sync_primary_email`) and their attachments, RLS (`log_rls_violation`, `rls_check_tenant`, policies), and the `admin_readonly` role — in that order. It is the only migration (the service has never been deployed; later changes were folded in). Besides the base schema it carries: the partial index `user_availability_ooo_activation_idx ON user_availability (ooo_from) WHERE status <> 'ooo' AND ooo_from IS NOT NULL` (candidate rows for `ActivatePendingOOOAtomic`); `rls_violation_log.exported_at` + `rls_violation_log_unexported_idx` (`ClaimRLSViolations` stamps rows with `FOR UPDATE SKIP LOCKED`, so each violation is counted by exactly one replica); `users.signature_erasure_requested_at`, stamped/cleared by the `users_track_signature_erasure` trigger (the stale-erasure gauge measures from it); `search_path = public, pg_temp` on the SECURITY DEFINER functions; and no EXECUTE on `log_rls_violation` for PUBLIC or `user_profile_app` (only the definer-rights `rls_check_tenant` calls it). Run via `platform-pgcommon`'s `migrate.Runner` with `lock_timeout=30s` for rolling-deploy safety.

This service has never been deployed, so there is no rolling-upgrade history across incremental migration files worth preserving — one file is the whole schema, verified round-trip (`up` then `down`) against a real Postgres container. Once a real deployment exists, future schema changes should go back to the normal forward-only, additive-where-possible discipline (column drops split across two releases to stay compatible with rolling deploys) — see [`VERSIONING.md`](../VERSIONING.md).

**Triggers:**
- `touch_row()` — maintains `updated_at` and `record_version` (monotonic counter, not timestamp) on every genuine UPDATE. Has a `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard on every table it's attached to, including `user_emails`, to prevent spurious version bumps when no column actually changed.
- `sync_primary_email()` — enforces invariant: `users.email` always equals the active primary row in `user_emails`. A `WHEN` guard on the `UPDATE` trigger means the body only executes when the primary-email set is actually changing (a separate `AFTER INSERT` trigger handles the no-`OLD`-row case).
- `track_signature_erasure()` — `BEFORE UPDATE OF signature_erasure_pending` on `users` (`users_track_signature_erasure`): stamps `signature_erasure_requested_at = now()` when the flag flips true (SoftDelete, signature removal) and clears it with the flag; the stale-erasure gauge measures from it.
- `rls_check_tenant()` — the RLS policy predicate. `STABLE STRICT SECURITY DEFINER` with `SET search_path = public, pg_temp`; on a failed check it calls `log_rls_violation()` (SECURITY DEFINER, **1 % sampled** insert, EXECUTE revoked from PUBLIC and `user_profile_app`) and logs one of two violation types into `rls_violation_log.violation_type`: `missing_or_invalid_guc` (Warning; pool misconfiguration) or `cross_tenant_access` (Critical; possible attack or service bug). A third type, `missing_primary_email`, is written by the primary-email invariant check. `iam_rls_violations_total{violation_type}` uses the registry's fixed set (these three plus `other`). The extended log columns (`user_id`, `session_role`, `client_addr`, `application_name`, `query_text`) are populated on every violation and are scraped by the RLS violation exporter (see `operations.md`).
