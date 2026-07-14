-- Migration 025: repair users_tenant_username_active_idx to exclude empty
-- usernames.
--
-- Migration 020's original predicate — `username IS NOT NULL AND status !=
-- 'deleted'` — treated an empty-string username as a valid indexed value.
-- Lazy self-provisioning (§9.1a EnsureSelfProvisioned) inserts a stub row
-- with `username = ''` before the real username arrives from Keycloak, and
-- multiple such stubs in the same tenant are legitimate — they should not
-- collide on this unique index.
--
-- Any environment that already applied migration 020 with the buggy
-- predicate carries an index that will spuriously reject a second
-- concurrent lazy stub. This migration is a no-op on that environment
-- (DROP + CREATE with the correct predicate) but MUST run before any
-- traffic that would create the second stub. It is also safe to run on
-- environments where 020 hasn't been applied yet (DROP IF EXISTS is a
-- no-op; the fresh predicate is created from scratch).
--
-- The migration is idempotent — DROP IF EXISTS then CREATE IF NOT EXISTS.
-- The name of the recreated index is unchanged so no downstream tool needs
-- an update.

DROP INDEX IF EXISTS users_tenant_username_active_idx;

CREATE UNIQUE INDEX IF NOT EXISTS users_tenant_username_active_idx
    ON users (tenant_id, username)
    WHERE username IS NOT NULL AND username <> '' AND status != 'deleted';
