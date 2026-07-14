-- Reverse of 000031: coerce any NULL scrub rows back to '' so the column can
-- be re-marked NOT NULL. Safe because '' is the DEFAULT and the historic
-- non-null semantics.

UPDATE users SET job_title = '' WHERE job_title IS NULL;

ALTER TABLE users
    ALTER COLUMN job_title SET NOT NULL;
