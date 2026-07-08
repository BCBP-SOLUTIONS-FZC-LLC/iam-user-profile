ALTER TABLE user_llm_preferences
    DROP CONSTRAINT IF EXISTS chk_context_documents_max_10,
    DROP CONSTRAINT IF EXISTS chk_context_documents_no_nulls,
    DROP CONSTRAINT IF EXISTS chk_templates_max_20,
    DROP CONSTRAINT IF EXISTS chk_templates_no_nulls;
