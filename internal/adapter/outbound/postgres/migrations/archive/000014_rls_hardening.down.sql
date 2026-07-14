-- Migration 014 rollback: remove FORCE ROW LEVEL SECURITY
--
-- NO FORCE restores the pre-014 behaviour where the table owner bypasses RLS.
-- The REVOKE ALL FROM PUBLIC is not reversed: PUBLIC held no DML grants before
-- this migration so there is nothing to restore.

ALTER TABLE users                         NO FORCE ROW LEVEL SECURITY;
ALTER TABLE user_availability             NO FORCE ROW LEVEL SECURITY;
ALTER TABLE user_llm_preferences          NO FORCE ROW LEVEL SECURITY;
ALTER TABLE user_notification_preferences NO FORCE ROW LEVEL SECURITY;
ALTER TABLE user_emails                   NO FORCE ROW LEVEL SECURITY;
