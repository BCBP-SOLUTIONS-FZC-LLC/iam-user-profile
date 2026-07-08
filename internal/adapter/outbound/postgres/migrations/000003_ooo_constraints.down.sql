-- Migration 003 rollback: remove OOO constraint and sweep index
DROP INDEX IF EXISTS user_availability_ooo_sweep_idx;
ALTER TABLE user_availability DROP CONSTRAINT IF EXISTS chk_ooo_window;
