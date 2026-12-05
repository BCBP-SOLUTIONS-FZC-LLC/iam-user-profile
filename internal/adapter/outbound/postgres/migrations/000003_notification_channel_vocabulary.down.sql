-- Restores the documenting enum only. Stored sms/in_app values removed by the
-- up migration are not recoverable (the vocabulary change is one-way).
DROP TYPE IF EXISTS public.notification_channel;
CREATE TYPE public.notification_channel AS ENUM ('email', 'sms', 'in_app', 'push');
