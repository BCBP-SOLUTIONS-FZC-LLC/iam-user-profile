-- Revert migration 022: restore the migration 011 body (no alerting).

CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
BEGIN
    IF NEW.is_primary = true AND NEW.deleted_at IS NULL THEN
        UPDATE users SET email = NEW.email
        WHERE id = NEW.user_id AND email IS DISTINCT FROM NEW.email;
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
