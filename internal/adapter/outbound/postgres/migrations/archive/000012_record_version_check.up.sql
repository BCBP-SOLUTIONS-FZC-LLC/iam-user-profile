-- Migration 012: add CHECK (record_version > 0) to all tables that were missing it
--
-- user_emails already has this constraint (added in migration 007).
-- All other tables that carry record_version received the column without the
-- guard. Every existing row satisfies the constraint (DEFAULT 1, touch_row
-- only ever increments), so no backfill is needed.

DO $$ BEGIN
    ALTER TABLE users
        ADD CONSTRAINT users_record_version_check CHECK (record_version > 0);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DO $$ BEGIN
    ALTER TABLE user_availability
        ADD CONSTRAINT user_availability_record_version_check CHECK (record_version > 0);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DO $$ BEGIN
    ALTER TABLE user_llm_preferences
        ADD CONSTRAINT user_llm_preferences_record_version_check CHECK (record_version > 0);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DO $$ BEGIN
    ALTER TABLE user_notification_preferences
        ADD CONSTRAINT user_notification_preferences_record_version_check CHECK (record_version > 0);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;
