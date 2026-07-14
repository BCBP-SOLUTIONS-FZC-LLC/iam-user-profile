-- Revert migration 021.

DROP INDEX IF EXISTS idx_users_tenant_id;
DROP INDEX IF EXISTS idx_users_email;
DROP INDEX IF EXISTS idx_users_status;
DROP INDEX IF EXISTS idx_users_tenant_status;

DROP INDEX IF EXISTS idx_user_avail_tenant;
DROP INDEX IF EXISTS idx_user_avail_ooo;

DROP INDEX IF EXISTS idx_user_llm_prefs_tenant;

DROP INDEX IF EXISTS idx_user_notif_prefs_tenant;
DROP INDEX IF EXISTS idx_user_notif_event;
DROP INDEX IF EXISTS idx_user_notif_active;

DROP INDEX IF EXISTS idx_user_emails_user_tenant;
DROP INDEX IF EXISTS idx_user_emails_primary_lookup;
