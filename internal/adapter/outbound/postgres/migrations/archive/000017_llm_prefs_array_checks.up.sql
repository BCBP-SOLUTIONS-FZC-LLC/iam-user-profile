-- Migration 017: add CHECK constraints for context_documents and templates arrays
--
-- The API layer (ValidateContextDocuments / ValidateTemplates) already enforces
-- these limits; the CHECKs close the raw-SQL path and match LLD §4.2 rev 0.7.
--
--   context_documents  ≤ 10 entries, no NULL elements
--   templates          ≤ 20 entries, no NULL elements
--
-- All existing rows satisfy the constraints (DEFAULT '{}'; no production data
-- exceeds these limits), so no backfill is needed.
-- DO $$ … EXCEPTION WHEN duplicate_object guards make the migration idempotent.

DO $$ BEGIN
    ALTER TABLE user_llm_preferences
        ADD CONSTRAINT chk_context_documents_max_10
            CHECK (cardinality(context_documents) <= 10);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DO $$ BEGIN
    ALTER TABLE user_llm_preferences
        ADD CONSTRAINT chk_context_documents_no_nulls
            CHECK (array_position(context_documents, NULL) IS NULL);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DO $$ BEGIN
    ALTER TABLE user_llm_preferences
        ADD CONSTRAINT chk_templates_max_20
            CHECK (cardinality(templates) <= 20);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

DO $$ BEGIN
    ALTER TABLE user_llm_preferences
        ADD CONSTRAINT chk_templates_no_nulls
            CHECK (array_position(templates, NULL) IS NULL);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;
