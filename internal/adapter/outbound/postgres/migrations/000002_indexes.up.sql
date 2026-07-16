-- Indexes owned by app migrations (does NOT include outbox_events indexes —
-- those are provisioned by platform-events' own outbox.ApplySchema).
--
-- Every partial index encodes a query pattern used by the service:
--   • idx_users_sig_erasure  → reconciler cross-tenant scan (LLD §11.2 K2)
--   • idx_user_avail_delegate → inbound-delegate sweep (LLD §8.7 J1)
--   • idx_user_avail_ooo     → OOO expiry sweep (LLD §8.9)
--   • idx_users_tenant_status → active-user list within a tenant
-- Partial indexes stay small because most rows fall outside the predicate.

-- ── users ─────────────────────────────────────────────────────────────────
CREATE INDEX idx_users_tenant_id        ON public.users (tenant_id);
CREATE INDEX idx_users_email            ON public.users (email);
CREATE INDEX idx_users_status           ON public.users (status);
CREATE INDEX idx_users_tenant_status    ON public.users (tenant_id, status)
    WHERE deleted_at IS NULL;
-- LLD §4.2: partial index on (id) only for the reconciler's cross-tenant scan.
CREATE INDEX idx_users_sig_erasure      ON public.users (id)
    WHERE signature_erasure_pending = true;
-- Partial-unique on (tenant_id, email) excluding soft-deleted rows so a
-- deleted user's email can be re-provisioned to another user.
CREATE UNIQUE INDEX users_tenant_email_active_idx    ON public.users (tenant_id, email)
    WHERE status <> 'deleted';
-- Partial-unique on (tenant_id, username) — excludes NULL, empty string, and
-- deleted rows. citext makes it case-insensitive.
CREATE UNIQUE INDEX users_tenant_username_active_idx ON public.users (tenant_id, username)
    WHERE username IS NOT NULL AND username OPERATOR(public.<>) ''::public.citext AND status <> 'deleted';

-- ── user_availability ─────────────────────────────────────────────────────
CREATE INDEX idx_user_avail_tenant      ON public.user_availability (tenant_id);
CREATE INDEX idx_user_avail_ooo         ON public.user_availability (tenant_id, status)
    WHERE status <> 'available';
CREATE INDEX idx_user_avail_delegate    ON public.user_availability (tenant_id, delegate_id)
    WHERE delegate_id IS NOT NULL;
CREATE INDEX user_availability_ooo_sweep_idx ON public.user_availability (ooo_until)
    WHERE status = 'ooo' AND ooo_until IS NOT NULL;

-- ── user_llm_preferences ──────────────────────────────────────────────────
CREATE INDEX idx_user_llm_prefs_tenant  ON public.user_llm_preferences (tenant_id);

-- ── user_notification_preferences ─────────────────────────────────────────
CREATE INDEX idx_user_notif_prefs_tenant ON public.user_notification_preferences (tenant_id);
CREATE INDEX idx_user_notif_event        ON public.user_notification_preferences (event_type);
CREATE INDEX idx_user_notif_active       ON public.user_notification_preferences (user_id, event_type)
    WHERE deleted_at IS NULL;

-- ── user_emails ───────────────────────────────────────────────────────────
CREATE INDEX idx_user_emails_user_tenant     ON public.user_emails (user_id, tenant_id);
CREATE INDEX idx_user_emails_primary_lookup  ON public.user_emails (user_id, tenant_id, is_primary, deleted_at, verified_at DESC)
    WHERE is_primary = true AND deleted_at IS NULL;
CREATE UNIQUE INDEX uq_user_emails_active    ON public.user_emails (tenant_id, email)
    WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX user_emails_primary_idx  ON public.user_emails (user_id, tenant_id)
    WHERE is_primary = true AND deleted_at IS NULL;

-- ── processed_events ──────────────────────────────────────────────────────
CREATE INDEX processed_events_processed_at_idx ON public.processed_events (processed_at);

-- ── rls_violation_log ─────────────────────────────────────────────────────
-- Supports the maintenance sweeper's `DELETE ... WHERE occurred_at < $1` and
-- the RLSViolationCounts window query (see postgres/maintenance.go).
CREATE INDEX rls_violation_log_occurred_at_idx ON public.rls_violation_log (occurred_at);
-- Partial dedup index (LLD §4.3) — bucket forensic reads by (user, tenant, type)
-- so an attacker who trips the same violation N times per minute alerts once.
CREATE INDEX idx_rls_violation_log_dedup ON public.rls_violation_log
    (user_id, row_tenant_id, violation_type, occurred_at DESC)
    WHERE user_id IS NOT NULL;
