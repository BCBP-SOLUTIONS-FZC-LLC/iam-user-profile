-- LLD §8.7 GDPR scrub: SoftDelete sets job_title = NULL to distinguish a
-- deleted user from a user who legitimately has no job title on file. The
-- initial migration declared job_title NOT NULL DEFAULT ''; relax to NULL to
-- match the scrub semantics.
--
-- Existing rows keep '' (unchanged); the DEFAULT is preserved so provisioning
-- flows that don't supply job_title still get the empty-string default. Only
-- SoftDelete writes NULL.

ALTER TABLE users
    ALTER COLUMN job_title DROP NOT NULL;
