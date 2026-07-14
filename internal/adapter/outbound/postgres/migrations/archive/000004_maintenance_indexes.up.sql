-- Add indexes to support periodic cleanup of unbounded housekeeping tables.
-- processed_events and rls_violation_log grow indefinitely without a TTL job;
-- these indexes make age-based DELETE queries efficient at scale.

CREATE INDEX IF NOT EXISTS processed_events_processed_at_idx
    ON processed_events (processed_at);

CREATE INDEX IF NOT EXISTS rls_violation_log_logged_at_idx
    ON rls_violation_log (logged_at);
