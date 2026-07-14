-- Migration 006: user_emails history tracking and tenant-scoped unique active email
--
-- Replaces status-based email uniqueness with deleted_at soft-delete, enabling:
--   • History retention: old addresses kept as non-primary history rows.
--   • Tenant uniqueness: uq_user_emails_active prevents duplicate active emails
--     within a tenant; an address can be reused only after its row is soft-deleted.
--   • Sync trigger updated to fire on deleted_at IS NULL (supersedes migration 005).

-- Add soft-delete column for history retention
ALTER TABLE user_emails ADD COLUMN IF NOT EXISTS deleted_at TIMESTAMPTZ;

-- Drop status-based primary index (replaced below with deleted_at-based index)
DROP INDEX IF EXISTS user_emails_primary_idx;

-- Unique active email per tenant — rejects duplicate active addresses at DB level
CREATE UNIQUE INDEX IF NOT EXISTS uq_user_emails_active
    ON user_emails (tenant_id, email) WHERE deleted_at IS NULL;

-- One active primary email per user
CREATE UNIQUE INDEX IF NOT EXISTS user_emails_primary_idx
    ON user_emails (user_id, tenant_id) WHERE is_primary = true AND deleted_at IS NULL;

-- Update sync trigger: fire only for active (non-deleted) primary rows;
-- IS DISTINCT FROM guard prevents spurious record_version bumps when email is unchanged.
CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
BEGIN
    IF NEW.is_primary = true AND NEW.deleted_at IS NULL THEN
        UPDATE users SET email = NEW.email
        WHERE id = NEW.user_id AND email IS DISTINCT FROM NEW.email;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
