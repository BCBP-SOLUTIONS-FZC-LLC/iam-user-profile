-- Migration 020: enforce per-tenant username uniqueness on users
--
-- LLD §4.2 A1 requires UNIQUE (tenant_id, username) so two active users in the
-- same tenant cannot share a username. Prior migrations added a partial unique
-- index for email (users_tenant_email_active_idx, migration 001) but the
-- corresponding username constraint was never applied.
--
-- Partial index rather than a plain UNIQUE constraint because:
--   1. username is nullable — treating NULLs as distinct is the desired Postgres
--      default, but the partial predicate makes the intent explicit.
--   2. Soft-deleted rows retain their username (scrubbed to NULL by user
--      repository SoftDelete but historically some tests keep it) — excluding
--      status='deleted' avoids collisions with future re-provisioning.
--   3. Empty-string usernames are treated as "no username" (same semantic as
--      NULL). Lazy self-provisioning writes an empty stub before Keycloak
--      completes VERIFY_EMAIL and the real username arrives; multiple
--      such stubs in the same tenant are legal and must NOT collide on
--      this index. Excluding username = '' alongside username IS NULL
--      mirrors the domain rule that "unnamed users are distinct".

CREATE UNIQUE INDEX IF NOT EXISTS users_tenant_username_active_idx
    ON users (tenant_id, username)
    WHERE username IS NOT NULL AND username <> '' AND status != 'deleted';
