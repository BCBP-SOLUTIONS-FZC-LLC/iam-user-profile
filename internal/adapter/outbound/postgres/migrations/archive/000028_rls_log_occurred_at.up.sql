-- LLD §4.3 names the RLS audit-log timestamp column `occurred_at`; the initial
-- migration created it as `logged_at`. Rename in place and rebuild the two
-- dependents that reference it by literal name (dedup index from 000024 and
-- the maintenance-sweep index from 000004). No data change; ALTER … RENAME
-- preserves values.

ALTER TABLE rls_violation_log
    RENAME COLUMN logged_at TO occurred_at;

-- Rebuild the dedup index (000024) on the new column name.
DROP INDEX IF EXISTS idx_rls_violation_log_dedup;
CREATE INDEX IF NOT EXISTS idx_rls_violation_log_dedup
    ON rls_violation_log (user_id, row_tenant_id, violation_type, occurred_at DESC)
    WHERE user_id IS NOT NULL;

-- Rebuild the maintenance-sweep index (000004) on the new column name.
DROP INDEX IF EXISTS rls_violation_log_logged_at_idx;
CREATE INDEX IF NOT EXISTS rls_violation_log_occurred_at_idx
    ON rls_violation_log (occurred_at);

-- log_rls_violation() in 000024 does not reference logged_at directly (it
-- omits the column so DEFAULT now() fills in), so it does NOT need to be
-- recreated. The rename is transparent to the existing 3-arg signature.
