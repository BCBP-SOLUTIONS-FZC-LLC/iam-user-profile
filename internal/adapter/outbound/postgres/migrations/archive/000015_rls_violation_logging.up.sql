-- Migration 015: introduce rls_check_tenant + log_rls_violation for audited RLS
--
-- Prior to this migration the five tenant-isolated tables used inline policies:
--   USING (tenant_id = app_tenant_id())
-- That expression is fail-closed (NULL from app_tenant_id() always evaluates to
-- false) but entirely silent — missing-GUC queries produce ErrNotFound with no
-- audit trail.
--
-- This migration:
--   1. Adds log_rls_violation() — VOLATILE SECURITY DEFINER; 1% sampled INSERT
--      into rls_violation_log; EXCEPTION WHEN OTHERS ensures it can never abort
--      the caller's query.
--   2. Adds rls_check_tenant() — VOLATILE SECURITY DEFINER; delegates to
--      app_tenant_id(), emits a violation record when the GUC is absent.
--   3. Replaces all five inline policies to call rls_check_tenant().
--   4. Grants EXECUTE on both functions to user_profile_app.
--
-- The rls_violation_log table and its logged_at index were created in migrations
-- 000001 and 000004 respectively; this migration only writes to them.

-- ── log_rls_violation ─────────────────────────────────────────────────────────
-- VOLATILE: uses random() and may INSERT — cannot be STABLE.
-- SECURITY DEFINER: writes to rls_violation_log as owner regardless of caller
--   privileges; ensures audit records survive if direct table grants are later
--   tightened.
-- EXCEPTION WHEN OTHERS: a logging failure must never propagate to the caller.

CREATE OR REPLACE FUNCTION log_rls_violation(
    p_table_name     TEXT,
    p_row_tenant_id  UUID,
    p_violation_type TEXT
) RETURNS void AS $$
BEGIN
    -- 1% sampling: the missing-GUC path hits every row in a failing query;
    -- sampling prevents write amplification on large tables while still
    -- providing a statistical signal for alerting.
    IF random() > 0.01 THEN RETURN; END IF;
    INSERT INTO rls_violation_log (table_name, row_tenant_id, app_tenant_id, violation_type)
    VALUES (p_table_name, p_row_tenant_id, app_tenant_id(), p_violation_type);
EXCEPTION WHEN OTHERS THEN
    NULL; -- absorb — a logging error must not abort the caller's transaction
END;
$$ LANGUAGE plpgsql VOLATILE SECURITY DEFINER;

-- ── rls_check_tenant ──────────────────────────────────────────────────────────
-- Returns true iff the row's tenant_id matches the current session's GUC.
-- Returns false (fail-closed) when the GUC is absent or malformed.
-- Logs a sampled audit record when returning false due to a missing GUC.
-- VOLATILE: delegates to log_rls_violation which uses random() and may INSERT.
-- SECURITY DEFINER: inherits owner context so log_rls_violation can write audit.

CREATE OR REPLACE FUNCTION rls_check_tenant(
    p_tenant_id  UUID,
    p_table_name TEXT
) RETURNS boolean AS $$
DECLARE
    v_app UUID;
BEGIN
    v_app := app_tenant_id();
    IF v_app IS NULL THEN
        PERFORM log_rls_violation(p_table_name, p_tenant_id, 'missing_guc');
        RETURN false;
    END IF;
    RETURN p_tenant_id = v_app;
END;
$$ LANGUAGE plpgsql VOLATILE SECURITY DEFINER;

-- ── EXECUTE grants ────────────────────────────────────────────────────────────
-- user_profile_app must have EXECUTE on every function called from its RLS
-- policies, even when those functions are SECURITY DEFINER.
-- In local dev these grants live in scripts/init-db.sql (applied after role
-- creation).  In test environments they are applied by rls_test.go setupTestDB.
-- In production they are provisioned by Terraform alongside the role.
-- The migration intentionally omits GRANT statements because the role may not
-- exist at migration time (testcontainers creates it after RunMigrations).

-- ── Replace policies on all five tables ──────────────────────────────────────
-- Each policy is dropped then recreated — CREATE POLICY has no OR REPLACE form
-- before PostgreSQL 17.  DROP IF EXISTS handles idempotent re-runs.

DROP POLICY IF EXISTS users_rls ON users;
CREATE POLICY users_rls ON users
    USING     (rls_check_tenant(tenant_id, 'users'))
    WITH CHECK (rls_check_tenant(tenant_id, 'users'));

DROP POLICY IF EXISTS user_availability_rls ON user_availability;
CREATE POLICY user_availability_rls ON user_availability
    USING     (rls_check_tenant(tenant_id, 'user_availability'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_availability'));

DROP POLICY IF EXISTS user_llm_preferences_rls ON user_llm_preferences;
CREATE POLICY user_llm_preferences_rls ON user_llm_preferences
    USING     (rls_check_tenant(tenant_id, 'user_llm_preferences'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_llm_preferences'));

DROP POLICY IF EXISTS user_notification_preferences_rls ON user_notification_preferences;
CREATE POLICY user_notification_preferences_rls ON user_notification_preferences
    USING     (rls_check_tenant(tenant_id, 'user_notification_preferences'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_notification_preferences'));

DROP POLICY IF EXISTS user_emails_rls ON user_emails;
CREATE POLICY user_emails_rls ON user_emails
    USING     (rls_check_tenant(tenant_id, 'user_emails'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_emails'));
