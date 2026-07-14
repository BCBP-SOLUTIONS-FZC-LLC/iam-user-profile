-- Migration 012 rollback: remove CHECK (record_version > 0) constraints

ALTER TABLE users                       DROP CONSTRAINT IF EXISTS users_record_version_check;
ALTER TABLE user_availability           DROP CONSTRAINT IF EXISTS user_availability_record_version_check;
ALTER TABLE user_llm_preferences        DROP CONSTRAINT IF EXISTS user_llm_preferences_record_version_check;
ALTER TABLE user_notification_preferences DROP CONSTRAINT IF EXISTS user_notification_preferences_record_version_check;
