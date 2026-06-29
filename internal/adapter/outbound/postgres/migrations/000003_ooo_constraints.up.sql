-- Migration 003: OOO window integrity constraints and sweep performance index
--
-- Adds a database-level CHECK constraint that enforces OOO window validity
-- (what the application layer already validates) and a partial index that makes
-- the OOO sweep query (WHERE status='ooo' AND ooo_until < now()) efficient.

-- ── OOO window integrity constraint ──────────────────────────────────────────
-- Enforces at the schema level:
--   • When status = 'ooo', both ooo_from and ooo_until must be set.
--   • ooo_until must be strictly after ooo_from.
-- This mirrors the service-layer ValidateOOOWindow rule and prevents invalid
-- data from bypassing the application via direct SQL or future services.
-- Wrapped in DO block so DR replay (migrate up on an already-migrated DB) is
-- idempotent. ADD CONSTRAINT without NOT VALID takes an AccessExclusiveLock
-- while validating existing rows; on large tables consider NOT VALID + VALIDATE
-- in a separate low-traffic window.
DO $$ BEGIN
    ALTER TABLE user_availability
        ADD CONSTRAINT chk_ooo_window CHECK (
            status != 'ooo'
            OR (
                ooo_from  IS NOT NULL
                AND ooo_until IS NOT NULL
                AND ooo_until > ooo_from
            )
        );
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- ── OOO sweep performance index ───────────────────────────────────────────────
-- The OOO sweep goroutine runs every 60 s and executes:
--   UPDATE user_availability SET status = 'available' ...
--   WHERE status = 'ooo' AND ooo_until IS NOT NULL AND ooo_until < now()
--
-- Without this index the query is a sequential scan of the full table.
-- The partial index covers only the ~N rows actually in OOO status, so it
-- stays tiny regardless of total user count.
CREATE INDEX IF NOT EXISTS user_availability_ooo_sweep_idx
    ON user_availability (ooo_until)
    WHERE status = 'ooo' AND ooo_until IS NOT NULL;
