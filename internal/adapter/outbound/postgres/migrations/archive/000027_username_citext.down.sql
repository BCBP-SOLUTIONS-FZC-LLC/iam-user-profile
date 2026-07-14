-- Reverse of 000027: revert username back to TEXT. WARNING — if two rows have
-- collided case-insensitively while username was citext, this rollback will
-- succeed but subsequent inserts may violate uniqueness against those legacy
-- rows. Investigate before running in production.

DROP INDEX IF EXISTS users_tenant_username_active_idx;

ALTER TABLE users
    ALTER COLUMN username TYPE text
    USING username::text;

CREATE UNIQUE INDEX users_tenant_username_active_idx
    ON users (tenant_id, username)
    WHERE username IS NOT NULL
      AND username <> ''
      AND status <> 'deleted';
