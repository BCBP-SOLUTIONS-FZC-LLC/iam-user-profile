-- Migration 019: add WHEN (OLD.* IS DISTINCT FROM NEW.*) guard to user_emails.touch_row
--
-- Migration 016 added the no-op guard to touch_row on users, user_availability,
-- user_llm_preferences, and user_notification_preferences, but omitted user_emails.
-- Without the guard, every UPDATE on user_emails bumps record_version regardless
-- of whether any column actually changed — spurious ErrVersionConflict responses
-- for callers holding the previous version, contradicting §4.5 optimistic locking.
--
-- PostgreSQL has no ALTER TRIGGER ... WHEN, so the trigger is dropped and recreated.

DROP TRIGGER IF EXISTS user_emails_touch_row ON user_emails;
CREATE TRIGGER user_emails_touch_row
    BEFORE UPDATE ON user_emails
    FOR EACH ROW
    WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION touch_row();
