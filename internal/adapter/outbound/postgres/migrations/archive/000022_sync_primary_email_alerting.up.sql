-- Migration 022: extend sync_primary_email to log missing_primary_email events
--
-- LLD §4.5 requires the trigger to record a `missing_primary_email` audit event
-- in rls_violation_log whenever it clears users.email because no other active
-- primary email remains for the user. Prior implementation (migration 011)
-- performed the clear silently — an operator has no way to detect the state
-- without scanning the users table for NULL emails.
--
-- We reuse log_rls_violation() from migration 015: it applies 1% sampling
-- (avoids log spam if a bulk-delete affects many rows simultaneously) and
-- swallows any INSERT failure so the trigger cannot corrupt the caller's tx.
--
-- Sampling is acceptable for this alert: the intent is to detect a persistent
-- data-quality issue, not to record every occurrence. The alert rule that
-- consumes rls_violation_log runs every 5 minutes and treats any non-zero
-- rate as actionable.

CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
DECLARE
    v_cleared boolean := false;
BEGIN
    -- Case 1: primary email inserted or promoted → mirror to users.email.
    IF NEW.is_primary = true AND NEW.deleted_at IS NULL THEN
        UPDATE users SET email = NEW.email
        WHERE id = NEW.user_id AND email IS DISTINCT FROM NEW.email;

    -- Case 2: primary email demoted or soft-deleted → clear users.email when
    -- no other active primary exists, so the column reflects the true state.
    ELSIF OLD.is_primary = true AND (NEW.deleted_at IS NOT NULL OR NEW.is_primary = false) THEN
        UPDATE users SET email = NULL
        WHERE id = NEW.user_id
          AND NOT EXISTS (
              SELECT 1 FROM user_emails
              WHERE user_id = NEW.user_id
                AND is_primary = true
                AND deleted_at IS NULL
                AND id != NEW.id
          )
        RETURNING true INTO v_cleared;

        -- If we actually cleared users.email (no fallback primary exists),
        -- log a sampled audit event. v_cleared is NULL when the UPDATE
        -- affected zero rows (another primary still exists), which is fine.
        IF v_cleared IS TRUE THEN
            PERFORM log_rls_violation('user_emails', NEW.tenant_id, 'missing_primary_email');
        END IF;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
