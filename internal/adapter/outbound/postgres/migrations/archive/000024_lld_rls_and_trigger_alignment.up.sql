-- Migration 024: align RLS function, violation-log columns, and sync_primary_email
--                trigger with the LLD v10 §4.3 / §4.5 spec.
--
-- 1. rls_check_tenant — add STRICT, SET search_path = public, distinguish
--    missing_or_invalid_guc from cross_tenant_access.
-- 2. rls_violation_log — add user_id, session_role, client_addr,
--    application_name, query_text columns + dedup index.
-- 3. log_rls_violation — populate the new columns and current_query() text.
-- 4. sync_primary_email trigger — add WHEN guard on relevant columns so
--    idempotent no-op UPDATEs (e.g. row-level maintenance touches) do not
--    fire the mirror-to-users write and bump record_version unnecessarily.

-- ── rls_violation_log: forensic + dedup columns ──────────────────────────────
ALTER TABLE rls_violation_log
    ADD COLUMN IF NOT EXISTS user_id          UUID,
    ADD COLUMN IF NOT EXISTS session_role     TEXT DEFAULT session_user,
    ADD COLUMN IF NOT EXISTS client_addr      INET DEFAULT inet_client_addr(),
    ADD COLUMN IF NOT EXISTS application_name TEXT DEFAULT current_setting('application_name', true),
    ADD COLUMN IF NOT EXISTS query_text       TEXT;

-- Partial index — dedup rate calculations bucket on (user, tenant, type) so
-- an attacker that trips the same violation N times per minute alerts once.
CREATE INDEX IF NOT EXISTS idx_rls_violation_log_dedup
    ON rls_violation_log (user_id, row_tenant_id, violation_type, logged_at DESC)
    WHERE user_id IS NOT NULL;

-- ── log_rls_violation: capture query_text and forensic columns ───────────────
-- current_query() returns the full statement text; safe under SECURITY DEFINER
-- because rls_violation_log is not exposed via any policy. Sampling still 1%.
CREATE OR REPLACE FUNCTION log_rls_violation(
    p_table_name     TEXT,
    p_row_tenant_id  UUID,
    p_violation_type TEXT
) RETURNS void
LANGUAGE plpgsql
VOLATILE
SECURITY DEFINER
SET search_path = public
AS $$
BEGIN
    IF random() > 0.01 THEN RETURN; END IF;
    INSERT INTO rls_violation_log (
        table_name, row_tenant_id, app_tenant_id, violation_type, query_text
    ) VALUES (
        p_table_name, p_row_tenant_id, app_tenant_id(), p_violation_type, current_query()
    );
EXCEPTION WHEN OTHERS THEN
    NULL; -- logging failure must never abort the caller's transaction
END;
$$;

-- ── rls_check_tenant: STRICT + search_path + two violation types ─────────────
-- STRICT: returns NULL immediately when p_tenant_id IS NULL — the SQL planner
-- short-circuits on NULL comparison, so this saves a function-call round trip
-- when a caller queries with a NULL tenant filter.
--
-- Two violation types (LLD §4.3):
--   missing_or_invalid_guc  → app_tenant_id() is NULL (no GUC set, or bad UUID)
--   cross_tenant_access     → GUC is set but points at a different tenant
--
-- The latter is a real red-flag: a legitimate service with the wrong context
-- OR a compromised session trying to reach across tenants. Alerts should
-- treat cross_tenant_access as page-worthy; missing_or_invalid_guc as warn.

CREATE OR REPLACE FUNCTION rls_check_tenant(
    p_tenant_id  UUID,
    p_table_name TEXT
) RETURNS boolean
LANGUAGE plpgsql
STABLE
STRICT
SECURITY DEFINER
SET search_path = public
AS $$
DECLARE
    v_app UUID;
BEGIN
    v_app := app_tenant_id();
    IF v_app IS NULL THEN
        PERFORM log_rls_violation(p_table_name, p_tenant_id, 'missing_or_invalid_guc');
        RETURN false;
    END IF;
    IF p_tenant_id <> v_app THEN
        PERFORM log_rls_violation(p_table_name, p_tenant_id, 'cross_tenant_access');
        RETURN false;
    END IF;
    RETURN true;
END;
$$;

-- ── sync_primary_email trigger: add WHEN guard on the UPDATE variant ─────────
-- LLD §4.5:971-977 requires the trigger to fire only when the primary-email
-- signal columns actually change. Without the WHEN clause every UPDATE on
-- user_emails re-runs the function, doing a redundant users.email UPDATE that
-- the inner IS DISTINCT FROM check catches — but the redundant call still
-- shows up in EXPLAIN ANALYZE and inflates trigger CPU.
--
-- PostgreSQL exposes TG_OP only inside the trigger function body, not in the
-- WHEN clause, and the WHEN clause on an INSERT trigger evaluates OLD.* as
-- NULL — so a single `AFTER INSERT OR UPDATE` trigger cannot cleanly gate
-- both events. Split into two triggers: INSERT fires unconditionally (fresh
-- row is always a change), UPDATE is guarded by IS DISTINCT FROM on the
-- three signal columns.
DROP TRIGGER IF EXISTS user_emails_sync_primary ON user_emails;
DROP TRIGGER IF EXISTS user_emails_sync_primary_insert ON user_emails;
DROP TRIGGER IF EXISTS user_emails_sync_primary_update ON user_emails;

CREATE TRIGGER user_emails_sync_primary_insert
    AFTER INSERT ON user_emails
    FOR EACH ROW
    EXECUTE FUNCTION sync_primary_email();

CREATE TRIGGER user_emails_sync_primary_update
    AFTER UPDATE OF is_primary, email, deleted_at ON user_emails
    FOR EACH ROW
    WHEN (
        NEW.is_primary IS DISTINCT FROM OLD.is_primary
        OR NEW.email      IS DISTINCT FROM OLD.email
        OR NEW.deleted_at IS DISTINCT FROM OLD.deleted_at
    )
    EXECUTE FUNCTION sync_primary_email();
