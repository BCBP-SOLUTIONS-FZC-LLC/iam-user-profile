-- LLD §4.2: users.username must be citext so username uniqueness is
-- case-insensitive within a tenant ("Asha" and "asha" collide). The initial
-- migration provisioned it as TEXT; convert in place. citext preserves the
-- original casing on read but compares case-insensitively.
--
-- The dependent index users_tenant_username_active_idx (added in 000020 and
-- refined in 000025) is a partial unique index on (tenant_id, username);
-- ALTER COLUMN TYPE rebuilds it automatically because citext is
-- binary-comparable at the pg level for the purpose of index rewrites, but we
-- drop and recreate it explicitly to keep the collation change observable in
-- schema history and to avoid depending on future PG version behaviour.

DROP INDEX IF EXISTS users_tenant_username_active_idx;

ALTER TABLE users
    ALTER COLUMN username TYPE citext
    USING username::citext;

-- Re-create the partial unique index over the newly typed column. The WHERE
-- clause mirrors the definition set by migration 000025.
CREATE UNIQUE INDEX users_tenant_username_active_idx
    ON users (tenant_id, username)
    WHERE username IS NOT NULL
      AND username <> ''
      AND status <> 'deleted';
