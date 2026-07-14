-- Migration 015 rollback: restore inline app_tenant_id() RLS policies,
-- drop rls_check_tenant and log_rls_violation functions.
--
-- Policies are dropped and recreated (no OR REPLACE).
-- The rls_violation_log table and its index are intentionally retained —
-- they were created in migrations 000001/000004 and are not owned here.

-- ── Restore inline policies ───────────────────────────────────────────────────

DROP POLICY IF EXISTS users_rls ON users;
DO $$ BEGIN
    CREATE POLICY users_rls ON users
        USING     (tenant_id = app_tenant_id())
        WITH CHECK (tenant_id = app_tenant_id());
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DROP POLICY IF EXISTS user_availability_rls ON user_availability;
DO $$ BEGIN
    CREATE POLICY user_availability_rls ON user_availability
        USING     (tenant_id = app_tenant_id())
        WITH CHECK (tenant_id = app_tenant_id());
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DROP POLICY IF EXISTS user_llm_preferences_rls ON user_llm_preferences;
DO $$ BEGIN
    CREATE POLICY user_llm_preferences_rls ON user_llm_preferences
        USING     (tenant_id = app_tenant_id())
        WITH CHECK (tenant_id = app_tenant_id());
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DROP POLICY IF EXISTS user_notification_preferences_rls ON user_notification_preferences;
DO $$ BEGIN
    CREATE POLICY user_notification_preferences_rls ON user_notification_preferences
        USING     (tenant_id = app_tenant_id())
        WITH CHECK (tenant_id = app_tenant_id());
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DROP POLICY IF EXISTS user_emails_rls ON user_emails;
DO $$ BEGIN
    CREATE POLICY user_emails_rls ON user_emails
        USING     (tenant_id = app_tenant_id())
        WITH CHECK (tenant_id = app_tenant_id());
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- ── Drop functions ────────────────────────────────────────────────────────────
-- Grants were never placed in the migration (see up.sql comment); nothing to
-- REVOKE here.  The grants in scripts/init-db.sql and rls_test.go are no-ops
-- once the functions are dropped.

DROP FUNCTION IF EXISTS rls_check_tenant(UUID, TEXT);
DROP FUNCTION IF EXISTS log_rls_violation(TEXT, UUID, TEXT);
