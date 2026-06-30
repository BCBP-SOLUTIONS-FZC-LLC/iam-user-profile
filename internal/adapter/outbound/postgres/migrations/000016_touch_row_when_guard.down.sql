-- Migration 016 rollback: restore touch_row triggers without WHEN guard

DROP TRIGGER IF EXISTS users_touch_row ON users;
CREATE TRIGGER users_touch_row
    BEFORE UPDATE ON users
    FOR EACH ROW EXECUTE FUNCTION touch_row();

DROP TRIGGER IF EXISTS user_availability_touch_row ON user_availability;
CREATE TRIGGER user_availability_touch_row
    BEFORE UPDATE ON user_availability
    FOR EACH ROW EXECUTE FUNCTION touch_row();

DROP TRIGGER IF EXISTS user_llm_preferences_touch_row ON user_llm_preferences;
CREATE TRIGGER user_llm_preferences_touch_row
    BEFORE UPDATE ON user_llm_preferences
    FOR EACH ROW EXECUTE FUNCTION touch_row();

DROP TRIGGER IF EXISTS user_notification_preferences_touch_row ON user_notification_preferences;
CREATE TRIGGER user_notification_preferences_touch_row
    BEFORE UPDATE ON user_notification_preferences
    FOR EACH ROW EXECUTE FUNCTION touch_row();
