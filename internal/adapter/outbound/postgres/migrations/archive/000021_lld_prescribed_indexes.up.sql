-- Migration 021: add the remaining indexes prescribed by LLD §4.2
--
-- These are the LLD-listed indexes that were missing from earlier migrations.
-- Grouped by target table for readability. All use IF NOT EXISTS so this
-- migration is idempotent and safe to replay after a partial apply.
--
-- The existing `user_availability_ooo_sweep_idx` (migration 003, on ooo_until)
-- is left in place — it is more selective for the sweep's exact predicate than
-- the LLD-prescribed broader index. The two coexist because they serve
-- different queries (sweep vs. dashboard listing).

-- ── users ─────────────────────────────────────────────────────────────────────
CREATE INDEX IF NOT EXISTS idx_users_tenant_id
    ON users (tenant_id);

CREATE INDEX IF NOT EXISTS idx_users_email
    ON users (email);

CREATE INDEX IF NOT EXISTS idx_users_status
    ON users (status);

CREATE INDEX IF NOT EXISTS idx_users_tenant_status
    ON users (tenant_id, status)
    WHERE deleted_at IS NULL;

-- ── user_availability ─────────────────────────────────────────────────────────
CREATE INDEX IF NOT EXISTS idx_user_avail_tenant
    ON user_availability (tenant_id);

CREATE INDEX IF NOT EXISTS idx_user_avail_ooo
    ON user_availability (tenant_id, status)
    WHERE status <> 'available';

-- ── user_llm_preferences ──────────────────────────────────────────────────────
CREATE INDEX IF NOT EXISTS idx_user_llm_prefs_tenant
    ON user_llm_preferences (tenant_id);

-- ── user_notification_preferences ─────────────────────────────────────────────
CREATE INDEX IF NOT EXISTS idx_user_notif_prefs_tenant
    ON user_notification_preferences (tenant_id);

CREATE INDEX IF NOT EXISTS idx_user_notif_event
    ON user_notification_preferences (event_type);

CREATE INDEX IF NOT EXISTS idx_user_notif_active
    ON user_notification_preferences (user_id, event_type)
    WHERE deleted_at IS NULL;

-- ── user_emails ───────────────────────────────────────────────────────────────
-- idx_user_emails_user_tenant covers user_id-only lookups via left-prefix and
-- speeds up FK-style joins on the (user_id, tenant_id) child rows.
CREATE INDEX IF NOT EXISTS idx_user_emails_user_tenant
    ON user_emails (user_id, tenant_id);

-- idx_user_emails_primary_lookup covers the sync_primary_email fallback SELECT
-- (fetch the newest verified primary email for a user).
CREATE INDEX IF NOT EXISTS idx_user_emails_primary_lookup
    ON user_emails (user_id, tenant_id, is_primary, deleted_at, verified_at DESC)
    WHERE is_primary = true AND deleted_at IS NULL;
