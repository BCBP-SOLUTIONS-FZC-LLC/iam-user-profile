-- Migration 002: ENUM types, citext extension, source columns
--
-- Replaces TEXT + CHECK constraints with proper PostgreSQL ENUMs for
-- user_status, user_availability_status, urgency_threshold_level,
-- email_source, and user_source.
-- Adds citext extension for case-insensitive email comparisons.
-- Adds source columns to users and user_emails.

-- ── Extensions ────────────────────────────────────────────────────────────────

CREATE EXTENSION IF NOT EXISTS citext;

-- ── ENUM types ────────────────────────────────────────────────────────────────

-- DO blocks make each CREATE TYPE idempotent: safe to replay if schema_migrations
-- is lost (DR scenario). duplicate_object is the correct exception code for PG 9.6+.
DO $$ BEGIN CREATE TYPE user_status              AS ENUM ('active', 'disabled', 'deleted');            EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN CREATE TYPE user_availability_status AS ENUM ('available', 'ooo', 'busy');                 EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN CREATE TYPE urgency_threshold_level  AS ENUM ('any', 'normal', 'high', 'critical');        EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN CREATE TYPE notification_channel     AS ENUM ('email', 'sms', 'in_app', 'push');           EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN CREATE TYPE email_source             AS ENUM ('local', 'sso', 'import', 'admin');          EXCEPTION WHEN duplicate_object THEN NULL; END $$;
DO $$ BEGIN CREATE TYPE user_source              AS ENUM ('local', 'federated');                       EXCEPTION WHEN duplicate_object THEN NULL; END $$;

-- ── users ─────────────────────────────────────────────────────────────────────

-- Migrate 'inactive' → 'disabled' before casting (enum has 'disabled', not 'inactive')
UPDATE users SET status = 'disabled' WHERE status = 'inactive';

-- Drop index that references status BEFORE changing the column type — Postgres
-- validates the index WHERE clause against the column type during ALTER COLUMN.
DROP INDEX IF EXISTS users_tenant_email_active_idx;

-- Drop DEFAULT and CHECK constraint before type change (Postgres cannot auto-cast defaults)
ALTER TABLE users ALTER COLUMN status DROP DEFAULT;
ALTER TABLE users DROP CONSTRAINT IF EXISTS users_status_check;

-- Cast to ENUM, then restore default
ALTER TABLE users ALTER COLUMN status TYPE user_status USING status::user_status;
ALTER TABLE users ALTER COLUMN status SET DEFAULT 'active'::user_status;

-- Migrate email to citext for case-insensitive unique enforcement
ALTER TABLE users ALTER COLUMN email TYPE citext;

-- Recreate index with explicit ENUM cast in WHERE clause
CREATE UNIQUE INDEX users_tenant_email_active_idx
    ON users (tenant_id, email) WHERE status != 'deleted'::user_status;

-- Add source column (how the account was created)
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS source user_source NOT NULL DEFAULT 'local';

-- ── user_availability ─────────────────────────────────────────────────────────

ALTER TABLE user_availability ALTER COLUMN status DROP DEFAULT;
ALTER TABLE user_availability DROP CONSTRAINT IF EXISTS user_availability_status_check;
ALTER TABLE user_availability ALTER COLUMN status TYPE user_availability_status USING status::user_availability_status;
ALTER TABLE user_availability ALTER COLUMN status SET DEFAULT 'available'::user_availability_status;

-- ── user_notification_preferences ────────────────────────────────────────────

ALTER TABLE user_notification_preferences
    ALTER COLUMN urgency_threshold DROP DEFAULT;

ALTER TABLE user_notification_preferences
    ALTER COLUMN channel           TYPE notification_channel    USING channel::notification_channel,
    ALTER COLUMN urgency_threshold TYPE urgency_threshold_level USING urgency_threshold::urgency_threshold_level;

ALTER TABLE user_notification_preferences
    ALTER COLUMN urgency_threshold SET DEFAULT 'any'::urgency_threshold_level;

-- ── user_emails ───────────────────────────────────────────────────────────────

ALTER TABLE user_emails DROP CONSTRAINT IF EXISTS user_emails_status_check;
ALTER TABLE user_emails ALTER COLUMN email TYPE citext;

-- Add source column (how this email was collected)
ALTER TABLE user_emails
    ADD COLUMN IF NOT EXISTS source email_source NOT NULL DEFAULT 'local';

-- Rebuild primary-email unique index on citext column
DROP INDEX IF EXISTS user_emails_primary_idx;
CREATE UNIQUE INDEX user_emails_primary_idx
    ON user_emails (user_id, tenant_id) WHERE is_primary = true AND status = 'active';
