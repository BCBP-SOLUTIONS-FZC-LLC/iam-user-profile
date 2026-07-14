-- Reverse of 000030: restore the widened (id, tenant_id) form from
-- migration 000023 for rollback compatibility.

DROP INDEX IF EXISTS idx_users_sig_erasure;

CREATE INDEX IF NOT EXISTS idx_users_sig_erasure
    ON users (id, tenant_id)
    WHERE signature_erasure_pending = true;
