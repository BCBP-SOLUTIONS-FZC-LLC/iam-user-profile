-- Migration 010 rollback: restore single channel column, drop array constraints,
-- record_version, deleted_at, and touch_row trigger.
-- WARNING: only the first element of each channels array is preserved on rollback.

DROP TRIGGER IF EXISTS user_notification_preferences_touch_row ON user_notification_preferences;

ALTER TABLE user_notification_preferences
    DROP COLUMN IF EXISTS deleted_at,
    DROP COLUMN IF EXISTS record_version;

ALTER TABLE user_notification_preferences
    DROP CONSTRAINT IF EXISTS chk_channels_max_4,
    DROP CONSTRAINT IF EXISTS chk_channels_no_nulls;

-- Restore single channel column using the first element of each channels array.
-- Defaults to 'email' for any row where channels is empty (should not occur in
-- practice, but guards against corrupt state during rollback).
ALTER TABLE user_notification_preferences
    ADD COLUMN channel notification_channel NOT NULL DEFAULT 'email';

UPDATE user_notification_preferences
    SET channel = COALESCE(channels[1]::notification_channel, 'email');

ALTER TABLE user_notification_preferences
    DROP COLUMN channels;
