-- Reverse of 000028: rename occurred_at back to logged_at and rebuild the
-- dependent indexes on the original column name.

ALTER TABLE rls_violation_log
    RENAME COLUMN occurred_at TO logged_at;

DROP INDEX IF EXISTS idx_rls_violation_log_dedup;
CREATE INDEX IF NOT EXISTS idx_rls_violation_log_dedup
    ON rls_violation_log (user_id, row_tenant_id, violation_type, logged_at DESC)
    WHERE user_id IS NOT NULL;

DROP INDEX IF EXISTS rls_violation_log_occurred_at_idx;
CREATE INDEX IF NOT EXISTS rls_violation_log_logged_at_idx
    ON rls_violation_log (logged_at);
