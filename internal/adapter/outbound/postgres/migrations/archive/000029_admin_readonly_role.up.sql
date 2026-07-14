-- LLD §4.3 / §4.4: admin_readonly is a cross-tenant compliance / support
-- reader used by dashboards and audit tooling. It is NOLOGIN + BYPASSRLS,
-- granted SELECT only on the five tenant-scoped tables plus the two
-- housekeeping tables. All other privileges are explicitly withheld.
--
-- ⚠ In production the role is provisioned by Terraform (owns the CREATE ROLE
--   step outside migrations); this migration then attaches the correct
--   grants. In dev the migrator user typically lacks CREATEROLE, so we
--   skip role creation gracefully and emit a NOTICE. Idempotent + safe to
--   re-run in every environment.

DO $$
DECLARE
    v_can_create BOOLEAN;
BEGIN
    -- Skip everything if the role already exists (Terraform pre-created it,
    -- or a previous run of this migration created it).
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'admin_readonly') THEN
        -- Idempotent: re-assert BYPASSRLS in case it was ever revoked.
        BEGIN
            ALTER ROLE admin_readonly BYPASSRLS;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'admin_readonly exists but current user cannot ALTER ROLE — skipping BYPASSRLS refresh (fine in dev).';
        END;
    ELSE
        -- Role missing. Try to create; skip gracefully if we lack CREATEROLE.
        SELECT rolcreaterole OR rolsuper
          INTO v_can_create
          FROM pg_roles
         WHERE rolname = current_user;

        IF v_can_create THEN
            CREATE ROLE admin_readonly NOLOGIN BYPASSRLS;
        ELSE
            RAISE NOTICE 'admin_readonly role missing and current user (%) lacks CREATEROLE — skipping role creation. In production this role is provisioned by Terraform per LLD §4.3.', current_user;
            RETURN;
        END IF;
    END IF;

    -- Grants — only run if the role exists at this point.
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'admin_readonly') THEN
        BEGIN
            REVOKE ALL ON users, user_availability, user_llm_preferences,
                          user_notification_preferences, user_emails
                FROM admin_readonly;

            GRANT SELECT ON users, user_availability, user_llm_preferences,
                            user_notification_preferences, user_emails
                TO admin_readonly;

            -- Reads of housekeeping tables are useful for compliance too, but no writes.
            GRANT SELECT ON rls_violation_log, processed_events TO admin_readonly;

            EXECUTE $c$COMMENT ON ROLE admin_readonly IS
                'LLD §4.3 cross-tenant compliance/support reader. BYPASSRLS + SELECT only.'$c$;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'Grants to admin_readonly skipped — current user (%) lacks the GRANT privilege on one or more target tables. In production the migrator role has this.', current_user;
        END;
    END IF;
END$$;
