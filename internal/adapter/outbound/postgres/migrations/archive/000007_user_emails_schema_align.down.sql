-- Revert migration 007

DROP TRIGGER IF EXISTS user_emails_touch_row ON user_emails;

DROP INDEX IF EXISTS user_emails_primary_idx;

-- Restore (user_id, tenant_id) primary index from migration 006
CREATE UNIQUE INDEX user_emails_primary_idx
    ON user_emails (user_id, tenant_id) WHERE is_primary = true AND deleted_at IS NULL;

ALTER TABLE user_emails DROP CONSTRAINT IF EXISTS user_emails_record_version_check;
ALTER TABLE user_emails DROP COLUMN IF EXISTS record_version;

-- Restore status column and back-fill from verified_at
ALTER TABLE user_emails ADD COLUMN IF NOT EXISTS status TEXT NOT NULL DEFAULT 'active';
UPDATE user_emails SET status = CASE WHEN verified_at IS NOT NULL THEN 'active' ELSE 'inactive' END;

ALTER TABLE user_emails DROP COLUMN IF EXISTS verified_at;
