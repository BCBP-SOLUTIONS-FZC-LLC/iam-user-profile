-- Migration 013 rollback: remove primary-verified constraint

ALTER TABLE user_emails DROP CONSTRAINT IF EXISTS chk_primary_must_be_verified;
