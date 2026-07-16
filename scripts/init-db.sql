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

-- BYPASSRLS is required so that data-migration UPDATE/INSERT statements (which run
-- as user_profile_migrator with app.tenant_id unset) are not filtered by the tenant
-- RLS policy after migration 014 adds FORCE ROW LEVEL SECURITY to all tables.
-- CREATEROLE lets migration 000029 provision the admin_readonly compliance-reader
-- role in dev (production has this role provisioned externally by Terraform per
-- LLD §4.3, so the migrator role there does not need CREATEROLE).
ALTER ROLE user_profile_migrator BYPASSRLS CREATEROLE;

GRANT CONNECT ON DATABASE user_profile TO user_profile_app, user_profile_migrator;
GRANT ALL PRIVILEGES ON DATABASE user_profile TO user_profile_migrator;
GRANT USAGE, CREATE ON SCHEMA public TO user_profile_migrator;
-- App gets DML on all current and future tables in the schema.
GRANT USAGE ON SCHEMA public TO user_profile_app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO user_profile_app;
ALTER DEFAULT PRIVILEGES IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO user_profile_app;
-- App must be able to invoke security-definer functions referenced by RLS policies.
-- These functions are created by migrations, so we grant conditionally — the init
-- script runs before migrations, meaning the functions may not exist yet on first
-- container start. The migration that creates each function re-issues the grant as well.
DO $$
BEGIN
  IF EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON p.pronamespace = n.oid
             WHERE n.nspname = 'public' AND p.proname = 'app_tenant_id') THEN
    EXECUTE 'GRANT EXECUTE ON FUNCTION app_tenant_id() TO user_profile_app';
  END IF;
  IF EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON p.pronamespace = n.oid
             WHERE n.nspname = 'public' AND p.proname = 'log_rls_violation') THEN
    EXECUTE 'GRANT EXECUTE ON FUNCTION log_rls_violation(TEXT, UUID, TEXT) TO user_profile_app';
  END IF;
  IF EXISTS (SELECT 1 FROM pg_proc p JOIN pg_namespace n ON p.pronamespace = n.oid
             WHERE n.nspname = 'public' AND p.proname = 'rls_check_tenant') THEN
    EXECUTE 'GRANT EXECUTE ON FUNCTION rls_check_tenant(UUID, TEXT) TO user_profile_app';
  END IF;
END $$;
