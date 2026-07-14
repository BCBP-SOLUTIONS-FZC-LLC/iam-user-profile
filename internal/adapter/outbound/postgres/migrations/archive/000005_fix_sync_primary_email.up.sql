-- Migration 005: fix sync_primary_email trigger to avoid spurious record_version bumps
--
-- Previously the trigger always issued UPDATE users SET email = ... even when
-- the email had not changed, causing touch_row to fire and bump record_version.
-- The IS DISTINCT FROM guard makes the UPDATE a no-op when email is unchanged.

CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
BEGIN
    IF NEW.is_primary = true AND NEW.status = 'active' THEN
        UPDATE users SET email = NEW.email
        WHERE id = NEW.user_id AND email IS DISTINCT FROM NEW.email;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
