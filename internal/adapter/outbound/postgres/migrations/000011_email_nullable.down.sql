-- Migration 011 rollback: restore users.email NOT NULL
--
-- Any rows where email is NULL (no active primary) receive a sentinel value
-- before the constraint is restored, because NOT NULL cannot be re-added while
-- NULL rows exist. These sentinels are indistinguishable from the GDPR-scrub
-- pattern used by SoftDelete, so they are safe to leave in place.

CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
BEGIN
    IF NEW.is_primary = true AND NEW.deleted_at IS NULL THEN
        UPDATE users SET email = NEW.email
        WHERE id = NEW.user_id AND email IS DISTINCT FROM NEW.email;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

UPDATE users SET email = 'noaddr+' || id::text || '@invalid' WHERE email IS NULL;

ALTER TABLE users ALTER COLUMN email SET NOT NULL;
