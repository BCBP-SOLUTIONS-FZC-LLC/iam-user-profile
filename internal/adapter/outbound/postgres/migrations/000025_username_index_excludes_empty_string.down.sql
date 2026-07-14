-- Rollback of 000025. Restore migration 020's original (buggy) predicate.
DROP INDEX IF EXISTS users_tenant_username_active_idx;

CREATE UNIQUE INDEX IF NOT EXISTS users_tenant_username_active_idx
    ON users (tenant_id, username)
    WHERE username IS NOT NULL AND status != 'deleted';
