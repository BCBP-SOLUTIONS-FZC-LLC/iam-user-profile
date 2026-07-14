-- LLD §4.3 / §4.4: create the admin_readonly role used by compliance /
-- support tooling that must read across tenants without touching writes.
-- The role is BYPASSRLS so cross-tenant SELECTs succeed, and is granted
-- SELECT-only on the five tenant-scoped tables. All other table privileges
-- are explicitly withheld — writes and DDL remain the domain of
-- user_profile_app / user_profile_migrator.
--
-- The role's password (or IAM-mapped identity) is set via Terraform in the
-- production environment; this migration is idempotent and safe to re-run.

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'admin_readonly') THEN
        CREATE ROLE admin_readonly NOLOGIN BYPASSRLS;
    ELSE
        ALTER ROLE admin_readonly BYPASSRLS;
    END IF;
END$$;

-- Explicitly REVOKE broad privileges the role may have inherited from PUBLIC
-- (defence in depth — 000014_lock_down_public revokes public on the app tables,
-- but grants may drift over time).
REVOKE ALL ON users, user_availability, user_llm_preferences,
              user_notification_preferences, user_emails
    FROM admin_readonly;

GRANT SELECT ON users, user_availability, user_llm_preferences,
                user_notification_preferences, user_emails
    TO admin_readonly;

-- Reads of housekeeping tables are useful for compliance too, but no writes.
GRANT SELECT ON rls_violation_log, processed_events TO admin_readonly;

COMMENT ON ROLE admin_readonly IS
    'LLD §4.3 cross-tenant compliance/support reader. BYPASSRLS + SELECT only.';
