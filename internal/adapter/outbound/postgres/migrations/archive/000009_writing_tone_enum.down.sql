-- Migration 009 rollback: revert writing_tone ENUM back to TEXT.
-- Adds a CHECK constraint to preserve validation at the DB level during rollback.
-- WARNING: 'neutral' rows that originated from the '' sentinel cannot be
-- distinguished after rollback; they will remain 'neutral' (not '').

ALTER TABLE user_llm_preferences ALTER COLUMN writing_tone DROP DEFAULT;

ALTER TABLE user_llm_preferences
    ALTER COLUMN writing_tone TYPE TEXT;

ALTER TABLE user_llm_preferences
    ALTER COLUMN writing_tone SET DEFAULT '';

DO $$ BEGIN
    ALTER TABLE user_llm_preferences
        ADD CONSTRAINT writing_tone_check
        CHECK (writing_tone = '' OR writing_tone IN ('formal', 'technical', 'concise', 'persuasive', 'neutral'));
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DROP TYPE IF EXISTS writing_tone;
