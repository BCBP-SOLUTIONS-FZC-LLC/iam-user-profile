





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
-- Mirrors user_emails.email → users.email whenever primary/deleted status
-- flips, per LLD §4.5 invariant: "users.email must always equal the email
-- of the active primary row in user_emails (is_primary = true AND deleted_at
-- IS NULL), or NULL if none exists."
--
-- The tenant_id filter on every UPDATE users is load-bearing (LLD §4.5 close):
-- users.PK is composite (id, tenant_id) so the same user_id can exist in ≥2
-- tenants; without the filter a trigger firing for tenant A could mutate
-- tenant B's users.email. Case 2's `RETURNING INTO` variant would also raise
-- SQLSTATE P0003 (TOO_MANY_ROWS) without it.
CREATE OR REPLACE FUNCTION public.sync_primary_email() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    v_next_email public.citext;
BEGIN
    -- Case 1: row is (or becomes) the active primary → push email to users.
    IF NEW.is_primary = true AND NEW.deleted_at IS NULL THEN
        UPDATE users SET email = NEW.email
        WHERE id = NEW.user_id
          AND tenant_id = NEW.tenant_id
          AND email IS DISTINCT FROM NEW.email;

    -- Case 2: row was primary but is now demoted or soft-deleted → find next
    -- primary and promote it. Per LLD §4.5: SELECT the next active primary
    -- ORDER BY verified_at DESC NULLS LAST (deterministic: most recently
    -- verified wins; unverified secondaries are last resort). If no other
    -- active primary exists, next_email is NULL — set users.email to NULL
    -- and log a data-quality alert. Do NOT COALESCE to the old value; a
    -- NULL email is a real alert condition (LLD §4.5) and must not be masked.
    -- idx_user_emails_primary_lookup covers this SELECT (see 000002_indexes).
    ELSIF OLD.is_primary = true AND (NEW.deleted_at IS NOT NULL OR NEW.is_primary = false) THEN
        -- id != NEW.id is not needed: this fires AFTER UPDATE, so NEW has
        -- is_primary=false OR deleted_at IS NOT NULL — it can't match the
        -- WHERE clause below anyway. Matches LLD §4.5 SELECT exactly.
        SELECT email INTO v_next_email
        FROM   user_emails
        WHERE  user_id    = NEW.user_id
          AND  tenant_id  = NEW.tenant_id
          AND  is_primary = true
          AND  deleted_at IS NULL
        ORDER BY verified_at DESC NULLS LAST
        LIMIT 1;

        UPDATE users SET email = v_next_email
        WHERE id = NEW.user_id
          AND tenant_id = NEW.tenant_id
          AND email IS DISTINCT FROM v_next_email;

        -- LLD §4.5: when the last active primary is gone, emit a data-quality
        -- alert (semantic overload of rls_violation_log — see LLD line 949-950).
        -- Dedupe on 5-min-per-user window so a burst of rotations on the same
        -- user doesn't flood alerts. This bypasses the sampled log_rls_violation
        -- helper (which is meant for actual RLS violations) and inlines the
        -- INSERT so we can (a) populate user_id, (b) apply the per-user dedupe
        -- the helper doesn't do.
        IF v_next_email IS NULL THEN
            INSERT INTO rls_violation_log (
                violation_type, app_tenant_id, row_tenant_id, user_id, table_name, query_text
            )
            SELECT 'missing_primary_email', NULL, NEW.tenant_id, NEW.user_id, 'user_emails',
                   format('user_id=%s lost its last primary email', NEW.user_id)
            WHERE NOT EXISTS (
                SELECT 1 FROM rls_violation_log
                WHERE  violation_type = 'missing_primary_email'
                  AND  user_id        = NEW.user_id
                  AND  row_tenant_id  = NEW.tenant_id
                  AND  occurred_at    > now() - interval '5 minutes'
            );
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
