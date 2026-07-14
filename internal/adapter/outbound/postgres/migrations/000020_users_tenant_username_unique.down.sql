-- Revert migration 020.

DROP INDEX IF EXISTS users_tenant_username_active_idx;
