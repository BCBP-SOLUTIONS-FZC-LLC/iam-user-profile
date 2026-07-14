-- Migration 014: harden RLS — FORCE ROW LEVEL SECURITY + REVOKE ALL FROM PUBLIC
--
-- ENABLE ROW LEVEL SECURITY (added in 000001) only restricts non-owner roles.
-- Without FORCE, the table owner (user_profile_migrator) bypasses RLS silently.
-- FORCE ROW LEVEL SECURITY applies the policy to the owner as well, leaving only
-- roles with the BYPASSRLS attribute (e.g. user_profile_migrator after init-db.sql
-- is updated) or SUPERUSER exempt.
--
-- REVOKE ALL FROM PUBLIC makes the default-deny posture explicit. PostgreSQL does
-- not grant table DML to PUBLIC by default, so this is a no-op on a correctly
-- provisioned cluster, but it prevents future accidental re-grants and documents
-- intent clearly.
--
-- Prerequisite: user_profile_migrator must carry the BYPASSRLS attribute so that
-- data-migration UPDATE/INSERT statements in future migrations are not filtered by
-- the tenant policy when app.tenant_id is unset. See scripts/init-db.sql.

ALTER TABLE users                         FORCE ROW LEVEL SECURITY;
ALTER TABLE user_availability             FORCE ROW LEVEL SECURITY;
ALTER TABLE user_llm_preferences          FORCE ROW LEVEL SECURITY;
ALTER TABLE user_notification_preferences FORCE ROW LEVEL SECURITY;
ALTER TABLE user_emails                   FORCE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE users                         FROM PUBLIC;
REVOKE ALL ON TABLE user_availability             FROM PUBLIC;
REVOKE ALL ON TABLE user_llm_preferences          FROM PUBLIC;
REVOKE ALL ON TABLE user_notification_preferences FROM PUBLIC;
REVOKE ALL ON TABLE user_emails                   FROM PUBLIC;
