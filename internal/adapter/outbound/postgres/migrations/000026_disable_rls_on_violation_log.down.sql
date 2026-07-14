-- Reverse of 000026: re-enable RLS on rls_violation_log. This is a no-op in
-- production (no policy is defined on this table) but keeps the down migration
-- reversible for local development resets.

ALTER TABLE rls_violation_log ENABLE ROW LEVEL SECURITY;
