-- LLD §4.3: rls_violation_log must have RLS disabled to prevent recursion.
-- log_rls_violation() runs SECURITY DEFINER and writes into rls_violation_log
-- from an RLS policy trigger context. If a future migration enables RLS on
-- this table by default, that write would itself invoke the policy, which
-- would call log_rls_violation again, and so on. Explicitly DISABLE + NO
-- FORCE closes that loop and makes the intent visible in schema history.

ALTER TABLE rls_violation_log DISABLE ROW LEVEL SECURITY;
ALTER TABLE rls_violation_log NO FORCE ROW LEVEL SECURITY;
