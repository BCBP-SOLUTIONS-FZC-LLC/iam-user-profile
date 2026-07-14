-- Migration 018: make writing_tone nullable (NULL = preference not set)
--
-- After migration 009 the column was NOT NULL DEFAULT 'neutral', which means
-- a freshly-provisioned user who has never set a tone always reads back
-- 'neutral' — indistinguishable from an explicit choice.  NULL is the correct
-- sentinel for "user has not yet expressed a preference".

ALTER TABLE user_llm_preferences ALTER COLUMN writing_tone DROP NOT NULL;
ALTER TABLE user_llm_preferences ALTER COLUMN writing_tone SET DEFAULT NULL;
