-- LLD §4.2: idx_users_sig_erasure is prescribed as a partial index on `(id)`
-- only, not `(id, tenant_id)`. The reconciler scan enumerates all pending
-- rows regardless of tenant (it's a system-wide sweep), so the tenant_id
-- column adds no locality benefit — the partial WHERE clause already keeps
-- the index tiny. Drop and re-create narrower to match the LLD spec.

DROP INDEX IF EXISTS idx_users_sig_erasure;

CREATE INDEX IF NOT EXISTS idx_users_sig_erasure
    ON users (id)
    WHERE signature_erasure_pending = true;
