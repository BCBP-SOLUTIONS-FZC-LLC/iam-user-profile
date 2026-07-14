-- Trigger functions + trigger attachments.
--
-- touch_row: BEFORE UPDATE guard that bumps updated_at + record_version
--     ONLY when the row actually changed. The WHEN (OLD.* IS DISTINCT FROM
--     NEW.*) clause on each trigger prevents spurious version bumps from
--     idempotent no-op UPDATEs (LLD §4.5).
-- sync_primary_email: mirrors user_emails.email → users.email whenever the
--     primary flag/email/deleted_at flips, and emits a sampled violation
--     log if a demote leaves the user with no primary email (LLD §4.5).

-- ── touch_row ─────────────────────────────────────────────────────────────
CREATE OR REPLACE FUNCTION public.touch_row() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    NEW.updated_at     = now();
    NEW.record_version = OLD.record_version + 1;
    RETURN NEW;
END;
$$;

-- ── sync_primary_email ────────────────────────────────────────────────────
CREATE OR REPLACE FUNCTION public.sync_primary_email() RETURNS trigger
    LANGUAGE plpgsql AS $$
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
$$;

-- ── Trigger attachments ──────────────────────────────────────────────────
-- The WHEN guards on touch_row prevent spurious bumps (LLD §4.5 discipline).
CREATE TRIGGER users_touch_row
    BEFORE UPDATE ON public.users
    FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION public.touch_row();

CREATE TRIGGER user_availability_touch_row
    BEFORE UPDATE ON public.user_availability
    FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION public.touch_row();

CREATE TRIGGER user_llm_preferences_touch_row
    BEFORE UPDATE ON public.user_llm_preferences
    FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION public.touch_row();

CREATE TRIGGER user_notification_preferences_touch_row
    BEFORE UPDATE ON public.user_notification_preferences
    FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION public.touch_row();

CREATE TRIGGER user_emails_touch_row
    BEFORE UPDATE ON public.user_emails
    FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION public.touch_row();

-- Split INSERT vs UPDATE triggers for sync_primary_email: INSERT has no OLD,
-- so the UPDATE trigger's WHEN guard would not compile as-is. Split cleanly.
CREATE TRIGGER user_emails_sync_primary_insert
    AFTER INSERT ON public.user_emails
    FOR EACH ROW EXECUTE FUNCTION public.sync_primary_email();

CREATE TRIGGER user_emails_sync_primary_update
    AFTER UPDATE OF is_primary, email, deleted_at ON public.user_emails
    FOR EACH ROW WHEN (
        NEW.is_primary IS DISTINCT FROM OLD.is_primary
        OR NEW.email      IS DISTINCT FROM OLD.email
        OR NEW.deleted_at IS DISTINCT FROM OLD.deleted_at
    )
    EXECUTE FUNCTION public.sync_primary_email();
