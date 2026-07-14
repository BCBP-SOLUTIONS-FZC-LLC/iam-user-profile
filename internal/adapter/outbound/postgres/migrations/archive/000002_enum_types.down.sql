-- Migration 002 rollback: revert ENUM columns back to TEXT + CHECK constraints,
-- remove source columns, and drop ENUM types and citext extension.
-- WARNING: running this on production data will convert ENUM values back to TEXT;
-- verify application compatibility before applying.

-- ── user_notification_preferences ────────────────────────────────────────────

ALTER TABLE user_notification_preferences
    ALTER COLUMN channel           TYPE TEXT,
    ALTER COLUMN urgency_threshold TYPE TEXT;

ALTER TABLE user_notification_preferences
    ALTER COLUMN urgency_threshold SET DEFAULT 'any';

DO $$ BEGIN
    ALTER TABLE user_notification_preferences
        ADD CONSTRAINT unp_urgency_threshold_check
        CHECK (urgency_threshold IN ('any','medium','high','critical'));
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- ── user_availability ─────────────────────────────────────────────────────────

ALTER TABLE user_availability
    ALTER COLUMN status TYPE TEXT;

ALTER TABLE user_availability
    ALTER COLUMN status SET DEFAULT 'available';

DO $$ BEGIN
    ALTER TABLE user_availability
        ADD CONSTRAINT ua_status_check
        CHECK (status IN ('available','busy','ooo'));
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- ── users ─────────────────────────────────────────────────────────────────────

ALTER TABLE users
    DROP COLUMN IF EXISTS source,
    ALTER COLUMN status TYPE TEXT;

ALTER TABLE users
    ALTER COLUMN status SET DEFAULT 'active';

DO $$ BEGIN
    ALTER TABLE users
        ADD CONSTRAINT users_status_check
        CHECK (status IN ('active','inactive','deleted'));
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- Re-create the unique partial index that was dropped during the up migration.
-- Predicate matches 000001: allows multiple deleted users with the same email
-- but enforces uniqueness among non-deleted (active + disabled) users.
CREATE UNIQUE INDEX IF NOT EXISTS users_tenant_email_active_idx
    ON users (tenant_id, email)
    WHERE status != 'deleted';

-- ── user_emails ───────────────────────────────────────────────────────────────

ALTER TABLE user_emails
    DROP COLUMN IF EXISTS source,
    ALTER COLUMN email TYPE TEXT;

-- ── ENUM types ────────────────────────────────────────────────────────────────

DROP TYPE IF EXISTS user_status;
DROP TYPE IF EXISTS user_availability_status;
DROP TYPE IF EXISTS urgency_threshold_level;
DROP TYPE IF EXISTS notification_channel;
DROP TYPE IF EXISTS email_source;
DROP TYPE IF EXISTS user_source;

-- ── Extensions ────────────────────────────────────────────────────────────────

DROP EXTENSION IF EXISTS citext;
