-- Forward half of LLD §8.6a's OOO window management (cross-service
-- future-OOO bug fix): AvailabilityRepository.ActivatePendingOOOAtomic scans
-- for rows whose ooo_from has been reached but whose status is not yet
-- 'ooo'. This partial index mirrors user_availability_ooo_sweep_idx (the
-- expiry direction, in 000001_schema.up.sql) for the activation direction
-- so the forward sweep does not table-scan.
--
-- CREATE INDEX CONCURRENTLY per CONTRIBUTING.md's rolling-deploy-safety
-- rule for new indexes on tenant tables — must run outside a transaction,
-- so this file has no explicit BEGIN/COMMIT.
CREATE INDEX CONCURRENTLY IF NOT EXISTS user_availability_ooo_activation_idx
    ON public.user_availability (ooo_from)
    WHERE status <> 'ooo' AND ooo_from IS NOT NULL;
