-- Row-Level Security (LLD §4.3).
--
-- Two functions:
--   log_rls_violation — SECURITY DEFINER, 1% sampled INSERT into
--       rls_violation_log. Silently swallows its own errors so a logging
--       failure can never abort the caller's transaction.
--   rls_check_tenant — STABLE STRICT SECURITY DEFINER, returns true when the
--       row's tenant_id matches app.tenant_id GUC. Logs one of two violation
--       types on failure:
--         • missing_or_invalid_guc — no GUC set / malformed UUID
--         • cross_tenant_access    — GUC present but points at a different tenant
--
-- Policies use rls_check_tenant in both USING and WITH CHECK so reads AND
-- writes are gated. ENABLE + FORCE means even the table owner cannot bypass
-- RLS without an explicit BYPASSRLS role.
--
-- rls_violation_log itself has RLS DISABLED — required so log_rls_violation
-- (invoked from an RLS-check trigger context) cannot recurse into itself.

-- ── log_rls_violation ────────────────────────────────────────────────────
CREATE OR REPLACE FUNCTION public.log_rls_violation(
    p_table_name     text,
    p_row_tenant_id  uuid,
    p_violation_type text
) RETURNS void
    LANGUAGE plpgsql SECURITY DEFINER
    SET search_path = public AS $$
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

-- ── rls_check_tenant ─────────────────────────────────────────────────────
CREATE OR REPLACE FUNCTION public.rls_check_tenant(
    p_tenant_id  uuid,
    p_table_name text
) RETURNS boolean
    LANGUAGE plpgsql STABLE STRICT SECURITY DEFINER
    SET search_path = public AS $$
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

-- ── ENABLE + FORCE RLS on tenant-scoped tables ───────────────────────────
ALTER TABLE public.users                         ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.users                         FORCE  ROW LEVEL SECURITY;
ALTER TABLE public.user_availability             ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_availability             FORCE  ROW LEVEL SECURITY;
ALTER TABLE public.user_llm_preferences          ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_llm_preferences          FORCE  ROW LEVEL SECURITY;
ALTER TABLE public.user_notification_preferences ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_notification_preferences FORCE  ROW LEVEL SECURITY;
ALTER TABLE public.user_emails                   ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_emails                   FORCE  ROW LEVEL SECURITY;

-- Explicitly REVOKE from PUBLIC so a mis-provisioned role cannot silently
-- read tenant tables without going through the policy.
REVOKE ALL ON public.users, public.user_availability, public.user_llm_preferences,
              public.user_notification_preferences, public.user_emails
    FROM PUBLIC;

-- ── Policies ─────────────────────────────────────────────────────────────
CREATE POLICY users_rls ON public.users
    USING      (rls_check_tenant(tenant_id, 'users'))
    WITH CHECK (rls_check_tenant(tenant_id, 'users'));

CREATE POLICY user_availability_rls ON public.user_availability
    USING      (rls_check_tenant(tenant_id, 'user_availability'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_availability'));

CREATE POLICY user_llm_preferences_rls ON public.user_llm_preferences
    USING      (rls_check_tenant(tenant_id, 'user_llm_preferences'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_llm_preferences'));

CREATE POLICY user_notification_preferences_rls ON public.user_notification_preferences
    USING      (rls_check_tenant(tenant_id, 'user_notification_preferences'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_notification_preferences'));

CREATE POLICY user_emails_rls ON public.user_emails
    USING      (rls_check_tenant(tenant_id, 'user_emails'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_emails'));

-- ── rls_violation_log: RLS DISABLED to prevent recursion ─────────────────
-- log_rls_violation() runs SECURITY DEFINER from within an RLS check trigger.
-- If RLS were enabled on this audit table, the INSERT would itself invoke a
-- policy check → which calls log_rls_violation → infinite recursion.
ALTER TABLE public.rls_violation_log DISABLE ROW LEVEL SECURITY;
ALTER TABLE public.rls_violation_log NO FORCE ROW LEVEL SECURITY;
