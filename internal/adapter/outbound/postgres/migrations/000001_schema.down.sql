-- Reverse of 000001: drop everything created by the schema migration.
-- Cascades so dependent objects (triggers, policies) fall away with the tables.

DROP TABLE IF EXISTS public.rls_violation_log             CASCADE;
DROP TABLE IF EXISTS public.processed_events              CASCADE;
DROP TABLE IF EXISTS public.user_emails                   CASCADE;
DROP TABLE IF EXISTS public.user_notification_preferences CASCADE;
DROP TABLE IF EXISTS public.user_llm_preferences          CASCADE;
DROP TABLE IF EXISTS public.user_availability             CASCADE;
DROP TABLE IF EXISTS public.users                         CASCADE;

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
