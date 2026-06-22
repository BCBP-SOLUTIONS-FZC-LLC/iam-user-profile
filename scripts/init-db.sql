-- Local dev bootstrap — grants only what the app and migrator need.
-- Production: roles are provisioned by Terraform / RDS IAM; this file is never applied.
-- WARNING: do NOT run this against staging or production.

-- Migrator role: owns schema changes, creates tables, manages RLS policies.
DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'user_profile_migrator') THEN
    CREATE ROLE user_profile_migrator LOGIN PASSWORD 'devpassword';
  END IF;
END $$;

-- App role: DML only — no DDL, no BYPASSRLS, no SUPERUSER.
DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'user_profile_app') THEN
    CREATE ROLE user_profile_app LOGIN PASSWORD 'devpassword';
  END IF;
END $$;

GRANT CONNECT ON DATABASE user_profile TO user_profile_app, user_profile_migrator;
GRANT ALL PRIVILEGES ON DATABASE user_profile TO user_profile_migrator;
GRANT USAGE, CREATE ON SCHEMA public TO user_profile_migrator;
-- App gets DML on all current and future tables in the schema.
GRANT USAGE ON SCHEMA public TO user_profile_app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO user_profile_app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO user_profile_app;
