-- Rollback of 000024_lld_rls_and_trigger_alignment.

-- Restore migration-022 trigger (single AFTER INSERT OR UPDATE, no WHEN guard).
DROP TRIGGER IF EXISTS user_emails_sync_primary_insert ON user_emails;
DROP TRIGGER IF EXISTS user_emails_sync_primary_update ON user_emails;
DROP TRIGGER IF EXISTS user_emails_sync_primary ON user_emails;
CREATE TRIGGER user_emails_sync_primary
    AFTER INSERT OR UPDATE ON user_emails
    FOR EACH ROW EXECUTE FUNCTION sync_primary_email();

-- Restore migration-015 rls_check_tenant (single violation type, no STRICT).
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

-- Restore migration-015 log_rls_violation (without query_text column).
CREATE OR REPLACE FUNCTION log_rls_violation(
    p_table_name     TEXT,
    p_row_tenant_id  UUID,
    p_violation_type TEXT
) RETURNS void AS $$
BEGIN
    IF random() > 0.01 THEN RETURN; END IF;
    INSERT INTO rls_violation_log (table_name, row_tenant_id, app_tenant_id, violation_type)
    VALUES (p_table_name, p_row_tenant_id, app_tenant_id(), p_violation_type);
EXCEPTION WHEN OTHERS THEN
    NULL;
END;
$$ LANGUAGE plpgsql VOLATILE SECURITY DEFINER;

DROP INDEX IF EXISTS idx_rls_violation_log_dedup;

ALTER TABLE rls_violation_log
    DROP COLUMN IF EXISTS user_id,
    DROP COLUMN IF EXISTS session_role,
    DROP COLUMN IF EXISTS client_addr,
    DROP COLUMN IF EXISTS application_name,
    DROP COLUMN IF EXISTS query_text;
