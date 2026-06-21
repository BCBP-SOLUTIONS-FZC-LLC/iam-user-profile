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

**RLS enforcement (Layer 2, HLD §7.2):**
- Every tenant-scoped table has `tenant_id uuid NOT NULL` and an RLS policy keyed on `app.tenant_id` GUC.
- GUC is injected transaction-locally by `platform-pgcommon` from `gincommon.RequestContext`.
- Service role (`user_profile_app`) lacks `BYPASSRLS`; migrations run as separate `user_profile_migrator` role.
- Fail-closed: missing/malformed GUC → 0 rows returned, no error.

**Migrations:** forward-only, additive where possible. Column drops split across two releases. Run via `platform-pgcommon`'s `migrate.Runner` with `lock_timeout=30s` for rolling-deploy safety.

**Triggers:**
- `touch_row()` — maintains `updated_at` and `record_version` (monotonic counter, not timestamp) on every UPDATE.
- `sync_primary_email()` — enforces invariant: `users.email` always equals the active primary row in `user_emails`.
