-- Revert migration 008: restore sole PK on users.id

-- ── 1. Drop composite PK + cascade to dependent child FKs ────────────────────

ALTER TABLE users DROP CONSTRAINT users_pkey CASCADE;

-- ── 2. Restore sole PK on users.id ───────────────────────────────────────────

ALTER TABLE users ADD PRIMARY KEY (id);

-- ── 3. Restore composite unique as FK target for child tables ─────────────────

ALTER TABLE users ADD CONSTRAINT users_id_tenant_uq UNIQUE (id, tenant_id);

-- ── 4. Re-add child FK constraints pointing at the restored unique constraint ──

ALTER TABLE user_availability
    ADD FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE;

ALTER TABLE user_llm_preferences
    ADD FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE;

ALTER TABLE user_notification_preferences
    ADD FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE;

ALTER TABLE user_emails
    ADD FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE;

-- ── 5. Restore sync_primary_email without tenant_id filter ───────────────────

CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
BEGIN
    IF NEW.is_primary = true AND NEW.deleted_at IS NULL THEN
        UPDATE users
        SET email = NEW.email
        WHERE id = NEW.user_id
          AND email IS DISTINCT FROM NEW.email;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ── 6. Restore narrow user_emails_primary_idx (migration 007 version) ────────

DROP INDEX IF EXISTS user_emails_primary_idx;

CREATE UNIQUE INDEX user_emails_primary_idx
    ON user_emails (user_id)
    WHERE is_primary = true AND deleted_at IS NULL;
