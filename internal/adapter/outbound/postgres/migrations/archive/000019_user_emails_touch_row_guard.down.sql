-- Revert migration 019: drop the WHEN guard, restoring the unguarded trigger.

DROP TRIGGER IF EXISTS user_emails_touch_row ON user_emails;
CREATE TRIGGER user_emails_touch_row
    BEFORE UPDATE ON user_emails
    FOR EACH ROW
    EXECUTE FUNCTION touch_row();
