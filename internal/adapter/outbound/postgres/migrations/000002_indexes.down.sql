-- Reverse of 000002. Drops in reverse order for clarity; PostgreSQL doesn't
-- require this but it makes rollback logs read in a sensible order.

DROP INDEX IF EXISTS public.idx_rls_violation_log_dedup;
DROP INDEX IF EXISTS public.rls_violation_log_occurred_at_idx;
DROP INDEX IF EXISTS public.processed_events_processed_at_idx;
DROP INDEX IF EXISTS public.user_emails_primary_idx;
DROP INDEX IF EXISTS public.uq_user_emails_active;
DROP INDEX IF EXISTS public.idx_user_emails_primary_lookup;
DROP INDEX IF EXISTS public.idx_user_emails_user_tenant;
DROP INDEX IF EXISTS public.idx_user_notif_active;
DROP INDEX IF EXISTS public.idx_user_notif_event;
DROP INDEX IF EXISTS public.idx_user_notif_prefs_tenant;
DROP INDEX IF EXISTS public.idx_user_llm_prefs_tenant;
DROP INDEX IF EXISTS public.user_availability_ooo_sweep_idx;
DROP INDEX IF EXISTS public.idx_user_avail_delegate;
DROP INDEX IF EXISTS public.idx_user_avail_ooo;
DROP INDEX IF EXISTS public.idx_user_avail_tenant;
DROP INDEX IF EXISTS public.users_tenant_username_active_idx;
DROP INDEX IF EXISTS public.users_tenant_email_active_idx;
DROP INDEX IF EXISTS public.idx_users_sig_erasure;
DROP INDEX IF EXISTS public.idx_users_tenant_status;
DROP INDEX IF EXISTS public.idx_users_status;
DROP INDEX IF EXISTS public.idx_users_email;
DROP INDEX IF EXISTS public.idx_users_tenant_id;
