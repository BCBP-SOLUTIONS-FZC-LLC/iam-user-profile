-- Rollback of 000023_lld_v10_alignment.

-- Restore strict `>` variant of chk_ooo_window.
DO $$ BEGIN
    ALTER TABLE user_availability DROP CONSTRAINT IF EXISTS chk_ooo_window;
    ALTER TABLE user_availability
        ADD CONSTRAINT chk_ooo_window CHECK (
            status != 'ooo'
            OR (
                ooo_from  IS NOT NULL
                AND ooo_until IS NOT NULL
                AND ooo_until > ooo_from
            )
        );
END $$;

ALTER TABLE user_notification_preferences
    DROP COLUMN IF EXISTS created_at;

DROP INDEX IF EXISTS idx_user_avail_delegate;

DROP INDEX IF EXISTS idx_users_sig_erasure;

ALTER TABLE users
    DROP COLUMN IF EXISTS signature_erasure_pending,
    DROP COLUMN IF EXISTS last_idp_sync_at;
