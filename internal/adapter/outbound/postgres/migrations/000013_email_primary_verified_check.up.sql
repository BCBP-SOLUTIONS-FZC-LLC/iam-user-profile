-- Migration 013: enforce that a primary email must be verified
--
-- Business invariant: an email address cannot become the active primary until
-- Keycloak confirms the VERIFY_EMAIL flow, which sets verified_at = now().
-- UpsertPrimaryEmail already guarantees this at the application layer; this
-- constraint closes the raw-SQL insertion path.
--
-- Constraint reads: is_primary = false OR verified_at IS NOT NULL.
-- Soft-deleted rows (deleted_at IS NOT NULL) are unaffected — their is_primary
-- flag may still be true historically, but they must also have been verified
-- before they were ever promoted, so existing data already satisfies the rule.

DO $$ BEGIN
    ALTER TABLE user_emails
        ADD CONSTRAINT chk_primary_must_be_verified
            CHECK (NOT is_primary OR verified_at IS NOT NULL);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;
