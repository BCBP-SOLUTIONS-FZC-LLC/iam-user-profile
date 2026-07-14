-- Revert to original sync_primary_email (always fires UPDATE)
CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
BEGIN
    IF NEW.is_primary = true AND NEW.status = 'active' THEN
        UPDATE users SET email = NEW.email WHERE id = NEW.user_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
