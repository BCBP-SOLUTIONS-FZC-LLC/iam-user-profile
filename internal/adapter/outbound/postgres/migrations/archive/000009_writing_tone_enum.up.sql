-- Migration 009: writing_tone ENUM type
--
-- Converts user_llm_preferences.writing_tone from unconstrained TEXT to a
-- proper PostgreSQL ENUM, matching the five values enforced by ValidateLLMTone
-- in internal/core/service/validator.go.
--
-- Data migration: existing rows with writing_tone = '' (the old "not set"
-- default) are mapped to 'neutral' before the cast.

DO $$ BEGIN
    CREATE TYPE writing_tone AS ENUM ('formal', 'technical', 'concise', 'persuasive', 'neutral');
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- Coerce the legacy empty-string sentinel → 'neutral' before casting.
UPDATE user_llm_preferences SET writing_tone = 'neutral' WHERE writing_tone = '';

-- Drop DEFAULT before type change (Postgres cannot auto-cast defaults).
ALTER TABLE user_llm_preferences ALTER COLUMN writing_tone DROP DEFAULT;

ALTER TABLE user_llm_preferences
    ALTER COLUMN writing_tone TYPE writing_tone USING writing_tone::writing_tone;

ALTER TABLE user_llm_preferences
    ALTER COLUMN writing_tone SET DEFAULT 'neutral'::writing_tone;
