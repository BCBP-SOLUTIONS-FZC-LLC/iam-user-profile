-- Local dev only: grant superuser-level access so the app can create tables + RLS policies.
-- In production, migrations run as user_profile_migrator (separate role).
ALTER ROLE user_profile_app CREATEDB SUPERUSER;
