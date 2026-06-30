-- Migration 016: add WHEN (OLD.* IS DISTINCT FROM NEW.*) guard to touch_row triggers
--
-- Without this guard every UPDATE fires touch_row regardless of whether any
-- column actually changed.  Idempotent re-provisions and replay upserts therefore
-- bump record_version even when no data is new, causing a concurrent holder of
-- the previous version to receive ErrVersionConflict on their next Update call —
-- the spurious invalidation that §4.5 (optimistic locking) was designed to prevent.
--
-- The WHEN clause is evaluated before the trigger function is called; when it
-- evaluates to FALSE the trigger body is skipped entirely and updated_at /
-- record_version are left unchanged.  Importantly, in a BEFORE UPDATE trigger
-- NEW.updated_at and NEW.record_version are populated from the existing row
-- (neither Upsert nor Update includes those columns in their SET lists), so a
-- no-op upsert produces OLD.* = NEW.* and the guard correctly suppresses the fire.
--
-- PostgreSQL has no ALTER TRIGGER … WHEN, so each trigger is dropped and recreated.

-- ── users ─────────────────────────────────────────────────────────────────────

DROP TRIGGER IF EXISTS users_touch_row ON users;
CREATE TRIGGER users_touch_row
    BEFORE UPDATE ON users
    FOR EACH ROW
    WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION touch_row();

-- ── user_availability ─────────────────────────────────────────────────────────

DROP TRIGGER IF EXISTS user_availability_touch_row ON user_availability;
CREATE TRIGGER user_availability_touch_row
    BEFORE UPDATE ON user_availability
    FOR EACH ROW
    WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION touch_row();

-- ── user_llm_preferences ──────────────────────────────────────────────────────

DROP TRIGGER IF EXISTS user_llm_preferences_touch_row ON user_llm_preferences;
CREATE TRIGGER user_llm_preferences_touch_row
    BEFORE UPDATE ON user_llm_preferences
    FOR EACH ROW
    WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION touch_row();

-- ── user_notification_preferences ────────────────────────────────────────────

DROP TRIGGER IF EXISTS user_notification_preferences_touch_row ON user_notification_preferences;
CREATE TRIGGER user_notification_preferences_touch_row
    BEFORE UPDATE ON user_notification_preferences
    FOR EACH ROW
    WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION touch_row();
