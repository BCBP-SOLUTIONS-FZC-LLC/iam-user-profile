-- Reverse of 000003.

DROP TRIGGER IF EXISTS user_emails_sync_primary_update             ON public.user_emails;
DROP TRIGGER IF EXISTS user_emails_sync_primary_insert             ON public.user_emails;
DROP TRIGGER IF EXISTS user_emails_touch_row                       ON public.user_emails;
DROP TRIGGER IF EXISTS user_notification_preferences_touch_row     ON public.user_notification_preferences;
DROP TRIGGER IF EXISTS user_llm_preferences_touch_row              ON public.user_llm_preferences;
DROP TRIGGER IF EXISTS user_availability_touch_row                 ON public.user_availability;
DROP TRIGGER IF EXISTS users_touch_row                             ON public.users;

DROP FUNCTION IF EXISTS public.sync_primary_email();
DROP FUNCTION IF EXISTS public.touch_row();
