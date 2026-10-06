-- Reverse of 000001_schema.up.sql: drop everything created there, in
-- dependency order.

-- admin_readonly role — revoke first so DROP does not fail on outstanding
-- grants; both wrapped in a DO $$ block so a privilege-limited dev migrator
-- falls through gracefully instead of aborting the rollback.
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'admin_readonly') THEN
        BEGIN
            REVOKE ALL ON users, user_availability, user_llm_preferences,
                          user_notification_preferences, user_emails,
                          rls_violation_log, processed_events
                FROM admin_readonly;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'REVOKE from admin_readonly skipped — insufficient privilege.';
        END;

        BEGIN
            DROP ROLE admin_readonly;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'DROP ROLE admin_readonly skipped — current user (%) lacks CREATEROLE. Roll back the role via Terraform in production.', current_user;
        END;
    END IF;
END$$;

-- Tables — CASCADE takes indexes, triggers, and RLS policies with them. Must
-- run before the function drops below: RLS policies hold a pg_depend
-- reference to rls_check_tenant, and triggers hold one to touch_row /
-- sync_primary_email, so those functions can't drop while a policy/trigger
-- referencing them still exists.
DROP TABLE IF EXISTS public.rls_violation_log             CASCADE;
DROP TABLE IF EXISTS public.processed_events              CASCADE;
DROP TABLE IF EXISTS public.user_emails                   CASCADE;
DROP TABLE IF EXISTS public.user_notification_preferences CASCADE;
DROP TABLE IF EXISTS public.user_llm_preferences          CASCADE;
DROP TABLE IF EXISTS public.user_availability             CASCADE;
DROP TABLE IF EXISTS public.users                         CASCADE;

-- RLS + trigger functions — not owned by any table, so the CASCADE above
-- didn't remove them; drop explicitly now that no policy/trigger references
-- them.
DROP FUNCTION IF EXISTS public.rls_check_tenant(uuid, text);
DROP FUNCTION IF EXISTS public.log_rls_violation(text, uuid, text);
DROP FUNCTION IF EXISTS public.sync_primary_email();
DROP FUNCTION IF EXISTS public.track_signature_erasure();
DROP FUNCTION IF EXISTS public.touch_row();

DROP FUNCTION IF EXISTS public.app_tenant_id();

DROP TYPE IF EXISTS public.notification_channel;
DROP TYPE IF EXISTS public.urgency_threshold_level;
DROP TYPE IF EXISTS public.writing_tone;
DROP TYPE IF EXISTS public.email_source;
DROP TYPE IF EXISTS public.user_availability_status;
DROP TYPE IF EXISTS public.user_source;
DROP TYPE IF EXISTS public.user_status;

-- extensions are intentionally NOT dropped — they may be shared with other
-- schemas / tables on the same DB.
