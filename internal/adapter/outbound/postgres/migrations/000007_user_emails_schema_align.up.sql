-- Migration 007: user_emails schema alignment
--
-- • verified_at TIMESTAMPTZ replaces status TEXT — NULL = unverified,
--   non-NULL = Keycloak verification timestamp.
-- • record_version BIGINT with touch_row trigger (mirrors all other tables).
-- • is_primary unique index narrowed to (user_id) — user_id is a globally
--   unique UUID v4, so tenant_id was redundant in the constraint.

-- ── verified_at ───────────────────────────────────────────────────────────────

ALTER TABLE user_emails ADD COLUMN IF NOT EXISTS verified_at TIMESTAMPTZ;

-- Treat all existing active rows as already verified (they came from Keycloak).
UPDATE user_emails SET verified_at = now() WHERE status = 'active' AND verified_at IS NULL;

-- ── record_version ────────────────────────────────────────────────────────────

ALTER TABLE user_emails
    ADD COLUMN IF NOT EXISTS record_version BIGINT NOT NULL DEFAULT 1;

DO $$ BEGIN
    ALTER TABLE user_emails
        ADD CONSTRAINT user_emails_record_version_check CHECK (record_version > 0);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- touch_row bumps record_version + updated_at on every UPDATE (soft-delete,
-- verified_at stamp, etc.)
DROP TRIGGER IF EXISTS user_emails_touch_row ON user_emails;
CREATE TRIGGER user_emails_touch_row
    BEFORE UPDATE ON user_emails
    FOR EACH ROW EXECUTE FUNCTION touch_row();

-- ── drop status column (superseded by verified_at) ────────────────────────────

ALTER TABLE user_emails DROP COLUMN IF EXISTS status;

-- ── narrow is_primary unique index ───────────────────────────────────────────
-- user_id is globally unique (UUID v4), so (user_id, tenant_id) was redundant.

DROP INDEX IF EXISTS user_emails_primary_idx;

CREATE UNIQUE INDEX IF NOT EXISTS user_emails_primary_idx
    ON user_emails (user_id) WHERE is_primary = true AND deleted_at IS NULL;
