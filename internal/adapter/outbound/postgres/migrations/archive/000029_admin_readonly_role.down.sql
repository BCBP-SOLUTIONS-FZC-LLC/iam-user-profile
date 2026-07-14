-- Reverse of 000029: drop the admin_readonly role, but only if the current
-- user has DROP ROLE privileges. Revoke first so DROP does not fail on
-- outstanding grants. All wrapped in DO $$ blocks so a privilege-limited
-- dev migrator falls through gracefully instead of aborting the rollback.

DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'admin_readonly') THEN
        BEGIN
            REVOKE ALL ON users, user_availability, user_llm_preferences,
                          user_notification_preferences, user_emails,
                          rls_violation_log, processed_events
                FROM admin_readonly;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'REVOKE from admin_readonly skipped — insufficient privilege.';
        END;

        BEGIN
            DROP ROLE admin_readonly;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'DROP ROLE admin_readonly skipped — current user (%) lacks CREATEROLE. Roll back the role via Terraform in production.', current_user;
        END;
    END IF;
END$$;
