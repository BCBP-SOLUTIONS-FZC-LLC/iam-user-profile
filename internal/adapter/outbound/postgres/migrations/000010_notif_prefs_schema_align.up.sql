-- Migration 010: align user_notification_preferences with LLD
--
-- Replaces the single channel column with a channels text[] array, adds the
-- chk_channels_max_4 and chk_channels_no_nulls array constraints, and brings
-- the table to parity with every other preference table:
--   • record_version BIGINT (bumped by touch_row trigger on every UPDATE)
--   • deleted_at TIMESTAMPTZ (soft-delete; FindNotifPrefs filters deleted_at IS NULL)
--   • touch_row trigger

-- ── 1. Add channels array, populate from existing single column ───────────────

ALTER TABLE user_notification_preferences
    ADD COLUMN IF NOT EXISTS channels text[] NOT NULL DEFAULT '{}';

-- Copy the existing single channel value into the first array slot.
UPDATE user_notification_preferences
    SET channels = ARRAY[channel::text];

ALTER TABLE user_notification_preferences
    DROP COLUMN channel;

-- ── 2. Array constraints ──────────────────────────────────────────────────────

ALTER TABLE user_notification_preferences
    ADD CONSTRAINT chk_channels_max_4
        CHECK (cardinality(channels) <= 4),
    ADD CONSTRAINT chk_channels_no_nulls
        CHECK (array_position(channels, NULL) IS NULL);

-- ── 3. record_version + deleted_at ───────────────────────────────────────────

ALTER TABLE user_notification_preferences
    ADD COLUMN IF NOT EXISTS record_version BIGINT      NOT NULL DEFAULT 1,
    ADD COLUMN IF NOT EXISTS deleted_at     TIMESTAMPTZ;

-- ── 4. touch_row trigger ──────────────────────────────────────────────────────

DROP TRIGGER IF EXISTS user_notification_preferences_touch_row ON user_notification_preferences;
CREATE TRIGGER user_notification_preferences_touch_row
    BEFORE UPDATE ON user_notification_preferences
    FOR EACH ROW EXECUTE FUNCTION touch_row();
