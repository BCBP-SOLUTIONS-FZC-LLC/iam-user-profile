-- Reverse of 000004.

DROP POLICY IF EXISTS user_emails_rls                   ON public.user_emails;
DROP POLICY IF EXISTS user_notification_preferences_rls ON public.user_notification_preferences;
DROP POLICY IF EXISTS user_llm_preferences_rls          ON public.user_llm_preferences;
DROP POLICY IF EXISTS user_availability_rls             ON public.user_availability;
DROP POLICY IF EXISTS users_rls                         ON public.users;

ALTER TABLE public.user_emails                   DISABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_notification_preferences DISABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_llm_preferences          DISABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_availability             DISABLE ROW LEVEL SECURITY;
ALTER TABLE public.users                         DISABLE ROW LEVEL SECURITY;

DROP FUNCTION IF EXISTS public.rls_check_tenant(uuid, text);
DROP FUNCTION IF EXISTS public.log_rls_violation(text, uuid, text);
