-- Migration 023: align schema with LLD v10 §4 / §8 requirements
--
-- Adds two audit columns to users required by LLD §8.7 and §8.8.16:
--   • signature_erasure_pending — durability marker for GDPR erasure reconciler
--   • last_idp_sync_at          — recency guard against out-of-order IdP webhooks
--
-- Adds the LLD-prescribed index on user_availability(delegate_id) to speed up
-- the inbound delegate-pointer sweep on GDPR delete and disable.
--
-- Adds created_at to user_notification_preferences (LLD §4.2:383).
--
-- Relaxes chk_ooo_window from `>` to `>=` so a zero-length OOO window is legal
-- per LLD §4.2:498. Existing data cannot violate the looser constraint, so the
-- drop+add is safe.

-- ── users: audit columns ──────────────────────────────────────────────────────
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS signature_erasure_pending BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS last_idp_sync_at TIMESTAMPTZ;

-- Partial index — the reconciler polls only the pending set, which is usually empty.
CREATE INDEX IF NOT EXISTS idx_users_sig_erasure
    ON users (id, tenant_id)
    WHERE signature_erasure_pending = true;

-- ── user_availability: delegate index ─────────────────────────────────────────
-- Supports the sweep `UPDATE ... WHERE tenant_id = $1 AND delegate_id = $2`
-- issued on GDPR delete and status→disabled transitions.
CREATE INDEX IF NOT EXISTS idx_user_avail_delegate
    ON user_availability (tenant_id, delegate_id)
    WHERE delegate_id IS NOT NULL;

-- ── user_notification_preferences: created_at ─────────────────────────────────
ALTER TABLE user_notification_preferences
    ADD COLUMN IF NOT EXISTS created_at TIMESTAMPTZ NOT NULL DEFAULT now();

-- ── user_availability: relax chk_ooo_window (> → >=) ──────────────────────────
DO $$ BEGIN
    ALTER TABLE user_availability DROP CONSTRAINT IF EXISTS chk_ooo_window;
    ALTER TABLE user_availability
        ADD CONSTRAINT chk_ooo_window CHECK (
            status != 'ooo'
            OR (
                ooo_from  IS NOT NULL
                AND ooo_until IS NOT NULL
                AND ooo_until >= ooo_from
            )
        );
END $$;
