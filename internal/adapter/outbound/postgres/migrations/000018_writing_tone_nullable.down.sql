-- Migration 018 rollback: restore NOT NULL DEFAULT 'neutral'
-- Coerce any NULLs (unset preferences) back to 'neutral' before adding the constraint.
UPDATE user_llm_preferences SET writing_tone = 'neutral'::writing_tone WHERE writing_tone IS NULL;
ALTER TABLE user_llm_preferences ALTER COLUMN writing_tone SET NOT NULL;
ALTER TABLE user_llm_preferences ALTER COLUMN writing_tone SET DEFAULT 'neutral'::writing_tone;
