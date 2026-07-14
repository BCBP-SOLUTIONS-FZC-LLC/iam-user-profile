-- Migration 011: make users.email nullable
--
-- users.email becomes NULL when a user has no active primary email address.
-- The sync_primary_email trigger now has two responsibilities:
--   1. Set users.email when a row becomes the active primary (existing behaviour).
--   2. Clear users.email (→ NULL) when the current primary is soft-deleted or
--      demoted, provided no other active primary row exists for that user.
--
-- The down migration re-adds NOT NULL, so any NULL rows are filled with a
-- sentinel before the constraint is restored.

ALTER TABLE users ALTER COLUMN email DROP NOT NULL;

CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
BEGIN
    -- Primary email promoted / inserted → mirror to users.email.
    IF NEW.is_primary = true AND NEW.deleted_at IS NULL THEN
        UPDATE users SET email = NEW.email
        WHERE id = NEW.user_id AND email IS DISTINCT FROM NEW.email;

    -- Primary email demoted or soft-deleted → clear users.email when no
    -- other active primary exists, so the column reflects the true state.
    ELSIF OLD.is_primary = true AND (NEW.deleted_at IS NOT NULL OR NEW.is_primary = false) THEN
        UPDATE users SET email = NULL
        WHERE id = NEW.user_id
          AND NOT EXISTS (
              SELECT 1 FROM user_emails
              WHERE user_id = NEW.user_id
                AND is_primary = true
                AND deleted_at IS NULL
                AND id != NEW.id
          );
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
