-- Revert migration 006: drop deleted_at column and restore status-based indexes

DROP INDEX IF EXISTS uq_user_emails_active;
DROP INDEX IF EXISTS user_emails_primary_idx;

-- Restore status-based primary index from migration 002
CREATE UNIQUE INDEX user_emails_primary_idx
    ON user_emails (user_id, tenant_id) WHERE is_primary = true AND status = 'active';

ALTER TABLE user_emails DROP COLUMN IF EXISTS deleted_at;

-- Revert trigger to migration 005 version (IS DISTINCT FROM, status = 'active')
CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
BEGIN
    IF NEW.is_primary = true AND NEW.status = 'active' THEN
        UPDATE users SET email = NEW.email
        WHERE id = NEW.user_id AND email IS DISTINCT FROM NEW.email;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
