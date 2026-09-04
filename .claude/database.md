# Database Schema

**Database:** `user_profile` on shared RDS PostgreSQL Multi-AZ (HLD §7.1), fronted by PgBouncer in transaction-pooling mode.

**Pool configuration** (`cmd/server/main.go`):
```go
pgCfg, warnings := pgcommon.ConfigFromEnv() // reads PG_BOUNCER_MODE, PG_MAX_CONNS, PG_MIN_CONNS, etc.
pgCfg.DSN = pgadapter.DSNFromEnv()
pgCfg.GUCProvider = pgcommon.GUCSetFromContext
pgCfg.Logger = pgadapter.NewLoggerAdapter(log)
pool, err := pgcommon.NewPool(ctx, pgCfg)
```
`PGBouncerMode` is env-driven via `ConfigFromEnv` (not hand-rolled in main). This repo ships with `PG_BOUNCER_MODE=true` in both `.env-example` and `deploy/helm/values.yaml` — every environment (local dev via docker-compose PgBouncer, staging, production) runs in simple-protocol mode. Set to `false` only for direct-Postgres debugging without PgBouncer in front.

**PgBouncer simple-protocol JSONB caveat:** `PGBouncerMode: true` sets `pgx.QueryExecModeSimpleProtocol`. In this mode pgx cannot encode Go types (e.g. `map[string]string`) as JSONB using the binary protocol — it falls back to `fmt.Sprintf("%v", ...)` which produces `"map[]"`, causing a PostgreSQL parse error. Any JSONB column must be pre-serialized with `json.Marshal` and passed as `string`. See `user_repository.go` `Upsert`/`Update` for the pattern. **Test pool in `test/fixtures/db.go` uses `PGBouncerMode: false`** (extended protocol), so integration tests will not catch this class of bug.

**Core tables:**

| Table | Purpose | Tenant-scoped | RLS |
|-------|---------|----------------|-----|
| `users` | Core identity record (Keycloak `sub` = `id`) | Yes | Yes |
| `user_availability` | OOO/busy status + delegate pointer | Yes | Yes |
| `user_llm_preferences` | Model, tone, templates, context docs | Yes | Yes |
| `user_notification_preferences` | Channel + urgency per event type | Yes | Yes |
| `user_emails` | Email addresses (primary + history) | Yes | Yes |
| `processed_events` | SQS consumer idempotency | No | No |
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
`SystemPoolConfig` forces `PGBouncerMode: true` unconditionally — the sysPool still routes through PgBouncer in production even though it deliberately omits `GUCProvider` (BYPASSRLS role). A bare `pgcommon.Config{DSN, Logger}` literal would leave `PGBouncerMode` at the Go zero-value `false`, breaking transaction-pooling deployments.

In production `SYSTEM_DATABASE_URL` targets a role with `BYPASSRLS` — either the migrator role or the compliance `admin_readonly` role (provisioned in `000001_schema.up.sql`). Falls back to `DSNFromEnv()` in dev with a startup warning; cross-tenant queries then return zero rows under RLS. The BYPASSRLS pool is used by:

- OOO expiry sweep (`AvailabilityRepository.ResetExpiredOOOAtomic` — needs to see every tenant's expired rows).
- Signature-erasure reconciler (`UserRepository.ListSignatureErasurePending` / `ClearSignatureErasurePending`).
- Compliance-metric exporters (`CountProvisionalStale`, `CountSignatureErasurePending`, `CountSignatureErasurePendingStale`).

The regular `pool` (RLS-enforced) still handles every tenant-scoped request path.

**PostgreSQL roles (LLD §4.3 / §4.4):**
- `user_profile_app` — runtime role, RLS-enforced (no `BYPASSRLS`).
- `user_profile_migrator` — DDL only, `BYPASSRLS` for schema changes.
- `admin_readonly` — compliance/support reader, `NOLOGIN BYPASSRLS`, `SELECT` only on the five tenant tables + `rls_violation_log` + `processed_events` (provisioned in `000001_schema.up.sql`). Terraform provisions the password / IAM mapping externally.

**Migrations:** `internal/adapter/outbound/postgres/migrations/000001_schema.up.sql` / `.down.sql` — a consolidated pair containing the base schema: extensions, ENUM types, `app_tenant_id()`, all seven tables (`users`, `user_availability`, `user_llm_preferences`, `user_notification_preferences`, `user_emails`, `processed_events`, `rls_violation_log`) with every column/default/PK/CHECK, every index, the trigger functions (`touch_row`, `sync_primary_email`) and their attachments, RLS (`log_rls_violation`, `rls_check_tenant`, policies), and the `admin_readonly` role — in that order. `000002_ooo_activation_sweep_index.up.sql`/`.down.sql` (cross-service future-OOO bug fix) adds one partial index, `CREATE INDEX CONCURRENTLY user_availability_ooo_activation_idx ON user_availability (ooo_from) WHERE status <> 'ooo' AND ooo_from IS NOT NULL` — the candidate-row index for `AvailabilityRepository.ActivatePendingOOOAtomic`'s forward sweep, mirroring `idx_user_avail_ooo`'s role for the expiry direction. Run via `platform-pgcommon`'s `migrate.Runner` with `lock_timeout=30s` for rolling-deploy safety.

This service has never been deployed, so there is no rolling-upgrade history across incremental migration files worth preserving — one file is the whole schema, verified round-trip (`up` then `down`) against a real Postgres container. Once a real deployment exists, future schema changes should go back to the normal forward-only, additive-where-possible discipline (column drops split across two releases to stay compatible with rolling deploys) — see [`VERSIONING.md`](../VERSIONING.md).

**Triggers:**
- `touch_row()` — maintains `updated_at` and `record_version` (monotonic counter, not timestamp) on every genuine UPDATE. Has a `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard on every table it's attached to, including `user_emails`, to prevent spurious version bumps when no column actually changed.
- `sync_primary_email()` — enforces invariant: `users.email` always equals the active primary row in `user_emails`. A `WHEN` guard on the `UPDATE` trigger means the body only executes when the primary-email set is actually changing (a separate `AFTER INSERT` trigger handles the no-`OLD`-row case).
- `rls_check_tenant()` — RLS violation logger. `STRICT` with `SET search_path = public`; emits one of two violation types into `rls_violation_log.violation_type`: `missing_or_invalid_guc` (Warning; pool misconfiguration) or `cross_tenant_access` (Critical; possible attack or service bug). The extended log columns (`user_id`, `session_role`, `client_addr`, `application_name`, `query_text`) are populated on every violation and are scraped by the RLS violation exporter (see `operations.md`).
