# Database Schema

**Database:** `user_profile` on shared RDS PostgreSQL Multi-AZ (HLD §7.1), fronted by PgBouncer in transaction-pooling mode.

**Pool configuration:**
```go
pgcommon.NewPool(ctx, pgcommon.Config{
    PGBouncerMode: os.Getenv("PG_BOUNCER_MODE") == "true", // SimpleProtocol + txn-local GUC injection; default false
    GUCProvider: pgcommon.GUCSetFromContext,
    MinConns: 0,                   // required under PgBouncer txn pooling
    MaxConns: 10–20,               // per pod instance (confirmed during load test)
})
```
`PG_BOUNCER_MODE=true` in `.env` (local dev via docker-compose PgBouncer) and all deployed environments. Leave `false` only for direct-Postgres debugging without PgBouncer.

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

**Migrations:** forward-only, additive where possible. Column drops split across two releases. Run via `platform-pgcommon`'s `migrate.Runner` with `lock_timeout=30s` for rolling-deploy safety.

**Migrations (000001–000018):**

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
| 012 | `record_version_check` | `CHECK (record_version >= 1)` on `users` |
| 013 | `email_primary_verified_check` | `CHECK` that at most one row is primary + verified in `user_emails` |
| 014 | `rls_hardening` | Additional `FORCE ROW LEVEL SECURITY` on all tenant-scoped tables |
| 015 | `rls_violation_logging` | `rls_violation_log` table for sampled GUC mismatch events |
| 016 | `touch_row_when_guard` | Add `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard to `touch_row()` trigger — prevents spurious `record_version` bumps on no-op UPDATEs |
| 017 | `llm_prefs_array_checks` | `CHECK` constraints: `chk_context_documents_max_10`, `chk_context_documents_no_nulls`, `chk_templates_max_20`, `chk_templates_no_nulls` on `user_llm_preferences` |
| 018 | `writing_tone_nullable` | Make `user_llm_preferences.writing_tone` nullable (drops `NOT NULL DEFAULT 'neutral'`) — `NULL` now means "preference not set", distinguishable from an explicit choice |

**Triggers:**
- `touch_row()` — maintains `updated_at` and `record_version` (monotonic counter, not timestamp) on every genuine UPDATE. Has a `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard (migration 016) to prevent spurious version bumps when no column actually changed.
- `sync_primary_email()` — enforces invariant: `users.email` always equals the active primary row in `user_emails`.
