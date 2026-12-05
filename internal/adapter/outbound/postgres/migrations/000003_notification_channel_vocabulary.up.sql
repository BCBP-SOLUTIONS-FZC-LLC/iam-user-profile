-- C-UP-1: notification channel vocabulary becomes email, push, slack, teams.
--   * in_app is always on and is not stored.
--   * sms is out of MVP and is re-added when a provider is chosen.
-- The service layer validates channels[] against the new set; this migration
-- removes the retired values from stored rows. The array only shrinks, so
-- chk_channels_max_4 (cardinality <= 4) stays valid; an array that held only
-- retired values becomes '{}' (muted), the existing "explicitly muted" meaning.
--
-- Data-migration statements run as user_profile_migrator (BYPASSRLS), so the
-- tenant GUC is not needed (same rule as migration 000001's backfills).
UPDATE public.user_notification_preferences
   SET channels = array_remove(array_remove(channels, 'sms'), 'in_app')
 WHERE channels && ARRAY['sms', 'in_app']::text[];

-- public.notification_channel is not used by any column (channels is text[]);
-- it documents the vocabulary, so replace it with the new value set.
DROP TYPE IF EXISTS public.notification_channel;
CREATE TYPE public.notification_channel AS ENUM ('email', 'push', 'slack', 'teams');
