-- Reverse of 000029: drop the admin_readonly role. Revoke first so DROP ROLE
-- doesn't fail when the role holds grants. Idempotent: works if the role has
-- already been removed.

REVOKE ALL ON users, user_availability, user_llm_preferences,
              user_notification_preferences, user_emails,
              rls_violation_log, processed_events
    FROM admin_readonly;

DROP ROLE IF EXISTS admin_readonly;
