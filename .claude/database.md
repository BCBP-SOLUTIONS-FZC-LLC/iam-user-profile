# Database Schema

**Database:** `user_profile` on shared RDS PostgreSQL Multi-AZ (HLD §7.1), fronted by PgBouncer in transaction-pooling mode.

**Pool configuration:**
```go
pgcommon.NewPool(ctx, pgcommon.Config{
    PGBouncerMode: os.Getenv("PG_BOUNCER_MODE") == "true", // SimpleProtocol + txn-local GUC injection
    GUCProvider: pgcommon.GUCSetFromContext,
    MinConns: 0,                   // required under PgBouncer txn pooling
    MaxConns: 10–20,               // per pod instance (confirmed during load test)
})
```
The Go zero-value of `PGBouncerMode` is `false`, but this repo ships with `PG_BOUNCER_MODE=true` in both `.env-example` and `deploy/helm/values.yaml` — every environment (local dev via docker-compose PgBouncer, staging, production) runs in simple-protocol mode. Set to `false` only for direct-Postgres debugging without PgBouncer in front.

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
- `rls_violation_log` itself has RLS **disabled** (migration 000026 + `NO FORCE ROW LEVEL SECURITY`) so `log_rls_violation()` — invoked from RLS-policy triggers — cannot recurse into itself.

**BYPASSRLS pool for cross-tenant reads (LLD §4.4):**
The service uses a **second** `*pgxpool.Pool` (`sysPool`) built from `SYSTEM_DATABASE_URL` in `cmd/server/main.go` and `cmd/reconciler/main.go`. In production this DSN targets a role with `BYPASSRLS` — either the migrator role or the compliance `admin_readonly` role (see migration 000029). Falls back to `DATABASE_URL` in dev with a startup warning; cross-tenant queries then return zero rows under RLS. The BYPASSRLS pool is used by:

- OOO expiry sweep (`AvailabilityRepository.ResetExpiredOOOAtomic` — needs to see every tenant's expired rows).
- Signature-erasure reconciler (`UserRepository.ListSignatureErasurePending` / `ClearSignatureErasurePending`).
- Compliance-metric exporters (`CountProvisionalStale`, `CountSignatureErasurePending`, `CountSignatureErasurePendingStale`).

The regular `pool` (RLS-enforced) still handles every tenant-scoped request path.

**PostgreSQL roles (LLD §4.3 / §4.4):**
- `user_profile_app` — runtime role, RLS-enforced (no `BYPASSRLS`).
- `user_profile_migrator` — DDL only, `BYPASSRLS` for schema changes.
- `admin_readonly` — compliance/support reader, `NOLOGIN BYPASSRLS`, `SELECT` only on the five tenant tables + `rls_violation_log` + `processed_events` (migration 000029). Terraform provisions the password / IAM mapping externally.

**Migrations:** forward-only, additive where possible. Column drops split across two releases. Run via `platform-pgcommon`'s `migrate.Runner` with `lock_timeout=30s` for rolling-deploy safety.

**Migrations (000001–000031):**

| # | Name | Purpose |
|---|------|---------|
| 001 | `initial` | Core tables: `users`, `user_availability`, `user_llm_preferences`, `user_notification_preferences` |
| 002 | `enum_types` | PostgreSQL enum types: `user_status`, `availability_status` |
| 003 | `ooo_constraints` | OOO window CHECK constraints |
| 004 | `maintenance_indexes` | Partial indexes for soft-delete and outbox queries |
| 005 | `fix_sync_primary_email` | Fix `sync_primary_email` trigger edge case |
| 006 | `user_emails_history` | `user_emails` table for email history |
| 007 | `user_emails_schema_align` | Schema alignment for `user_emails` |
| 008 | `composite_pk_users` | Composite PK `(id, tenant_id)` on `users` and all child tables |
| 009 | `writing_tone_enum` | `writing_tone` enum type |
| 010 | `notif_prefs_schema_align` | Notification preferences schema alignment |
| 011 | `email_nullable` | Make `users.email` nullable (email canonical source is `user_emails`) |
| 012 | `record_version_check` | `CHECK (record_version > 0)` on `users`, `user_availability`, `user_llm_preferences`, `user_notification_preferences` (idempotent — `user_emails` already got it in migration 007) |
| 013 | `email_primary_verified_check` | `CHECK` that at most one row is primary + verified in `user_emails` |
| 014 | `rls_hardening` | Additional `FORCE ROW LEVEL SECURITY` on all tenant-scoped tables |
| 015 | `rls_violation_logging` | `rls_violation_log` table for sampled GUC mismatch events |
| 016 | `touch_row_when_guard` | Add `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard to `touch_row()` trigger — prevents spurious `record_version` bumps on no-op UPDATEs |
| 017 | `llm_prefs_array_checks` | `CHECK` constraints: `chk_context_documents_max_10`, `chk_context_documents_no_nulls`, `chk_templates_max_20`, `chk_templates_no_nulls` on `user_llm_preferences` |
| 018 | `writing_tone_nullable` | Make `user_llm_preferences.writing_tone` nullable (drops `NOT NULL DEFAULT 'neutral'`) — `NULL` now means "preference not set", distinguishable from an explicit choice |
| 019 | `user_emails_touch_row_guard` | Add `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard to `touch_row()` on `user_emails` (parity with migration 016 for the other tables) |
| 020 | `users_tenant_username_unique` | Partial unique index `users_tenant_username_active_idx` on `(tenant_id, username)` — case-sensitive at this point (later relaxed by migration 000027 which converts `username` to `citext`) |
| 021 | `lld_prescribed_indexes` | Add remaining LLD §4.2 partial indexes: `idx_users_tenant_status`, `idx_users_email`, `idx_user_avail_ooo`, `idx_user_notif_active`, `idx_user_llm_prefs_tenant`, `idx_user_emails_primary_lookup` |
| 022 | `sync_primary_email_alerting` | Extend `sync_primary_email` trigger to emit a `missing_primary_email` violation into `rls_violation_log` if the invariant is ever broken |
| 023 | `lld_v10_columns_and_indexes` | LLD v10: adds `users.signature_erasure_pending BOOLEAN NOT NULL DEFAULT false` and `users.last_idp_sync_at TIMESTAMPTZ`; adds partial index `idx_users_sig_erasure` on `(id, tenant_id) WHERE signature_erasure_pending` (later narrowed to `(id)` only in migration 000030); adds partial index `idx_user_avail_delegate` on `(tenant_id, delegate_id) WHERE delegate_id IS NOT NULL` (fast inbound-delegate sweeps); relaxes `chk_ooo_window` from `ooo_until > ooo_from` to `ooo_until >= ooo_from`; adds `user_notification_preferences.created_at TIMESTAMPTZ NOT NULL DEFAULT now()` |
| 024 | `rls_and_trigger_alignment` | LLD v10: rewrites `rls_check_tenant()` as `STRICT` with `SET search_path = public`; distinguishes two violation types (`missing_or_invalid_guc`, `cross_tenant_access`) — logged via a new `violation_type` column on `rls_violation_log`; extends `rls_violation_log` with `user_id`, `session_role`, `client_addr`, `application_name`, `query_text` columns and adds a partial dedup index (one row per `(tenant_id, row_tenant_id, violation_type)` per hour) to bound row growth; adds a `WHEN` guard to `sync_primary_email` so it only fires when the primary email actually changes |
| 025 | `username_index_excludes_empty_string` | Refines `users_tenant_username_active_idx` to exclude empty-string usernames (LLD §4.2 partial-unique semantics — empty string is not a "value" for uniqueness purposes) |
| 026 | `disable_rls_on_violation_log` | `ALTER TABLE rls_violation_log DISABLE ROW LEVEL SECURITY` + `NO FORCE ROW LEVEL SECURITY`. LLD §4.3 explicitly requires this so `log_rls_violation()` — invoked from RLS-policy triggers — cannot recurse if RLS were accidentally re-enabled on the audit table |
| 027 | `username_citext` | `users.username TEXT → citext`. LLD §4.2 mandates case-insensitive uniqueness within a tenant. `users_tenant_username_active_idx` is dropped + recreated on the new column type |
| 028 | `rls_log_occurred_at` | Renames `rls_violation_log.logged_at → occurred_at` to match LLD §4.3 spec. Rebuilds `idx_rls_violation_log_dedup` on the renamed column and renames `rls_violation_log_logged_at_idx → rls_violation_log_occurred_at_idx`. `MaintenanceSweeper` queries `occurred_at` |
| 029 | `admin_readonly_role` | Creates the `admin_readonly` PostgreSQL role: `NOLOGIN BYPASSRLS`, `SELECT` only on the five tenant tables + `rls_violation_log` + `processed_events`. LLD §4.3 / §4.4 compliance-support reader — password / IAM mapping is provisioned externally by Terraform in production. Migration is idempotent |
| 030 | `narrow_sig_erasure_index` | Narrows `idx_users_sig_erasure` from `(id, tenant_id)` to `(id)` only. Matches LLD §4.2 partial-index spec exactly; the reconciler scan is cross-tenant so `tenant_id` in the index adds no locality benefit |
| 031 | `job_title_nullable` | `ALTER TABLE users ALTER COLUMN job_title DROP NOT NULL`. LLD §8.7 GDPR scrub sets `job_title = NULL` (empty string would blur the deleted-vs-empty distinction on dashboards). `scanUser` reads via `*string` so pgx maps SQL NULL cleanly |

**Triggers:**
- `touch_row()` — maintains `updated_at` and `record_version` (monotonic counter, not timestamp) on every genuine UPDATE. Has a `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard (migration 016; extended to `user_emails` in migration 019) to prevent spurious version bumps when no column actually changed.
- `sync_primary_email()` — enforces invariant: `users.email` always equals the active primary row in `user_emails`. Migration 024 attaches a `WHEN` guard so the trigger body only executes when the primary-email set is actually changing.
- `rls_check_tenant()` — RLS violation logger. Migration 024 hardens the function as `STRICT` with `SET search_path = public`, and it now emits one of two violation types into `rls_violation_log.violation_type`: `missing_or_invalid_guc` (Warning; pool misconfiguration) or `cross_tenant_access` (Critical; possible attack or service bug). The extended log columns (`user_id`, `session_role`, `client_addr`, `application_name`, `query_text`) are populated on every violation and are scraped by the RLS violation exporter (see `operations.md`).
