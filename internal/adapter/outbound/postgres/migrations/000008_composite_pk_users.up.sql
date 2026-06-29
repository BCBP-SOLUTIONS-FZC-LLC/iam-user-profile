-- Migration 008: composite primary key on users (id, tenant_id)
--
-- Allows the same Keycloak sub (user_id UUID) to be provisioned under different
-- tenants. Previously `id` alone was the PK, blocking cross-tenant same-UUID rows.
-- After this migration (id, tenant_id) is the true identity of a user record.
--
-- Child tables (user_availability, user_llm_preferences, user_notification_preferences,
-- user_emails) already reference (user_id, tenant_id) as a composite FK — their FK
-- constraints are dropped via CASCADE when the old unique constraint is removed, then
-- re-added pointing at the new composite PK.

-- ── 1. Drop old sole PK on users.id ──────────────────────────────────────────

ALTER TABLE users DROP CONSTRAINT users_pkey;

-- ── 2. Drop composite unique + cascade to dependent child FKs ────────────────
-- users_id_tenant_uq was the FK target for all child tables.
-- CASCADE drops those FK constraints so we can swap in the new PK.

ALTER TABLE users DROP CONSTRAINT users_id_tenant_uq CASCADE;

-- ── 3. Add composite PK — (id, tenant_id) is now the true user identity ──────

ALTER TABLE users ADD PRIMARY KEY (id, tenant_id);

-- ── 4. Re-add child FK constraints pointing at the new composite PK ───────────

ALTER TABLE user_availability
    ADD FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE;

ALTER TABLE user_llm_preferences
    ADD FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE;

ALTER TABLE user_notification_preferences
    ADD FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE;

ALTER TABLE user_emails
    ADD FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE;

-- ── 5. Fix sync_primary_email trigger ────────────────────────────────────────
-- user_id is no longer globally unique — must filter by tenant_id too.

CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
BEGIN
    IF NEW.is_primary = true AND NEW.deleted_at IS NULL THEN
        UPDATE users
        SET email = NEW.email
        WHERE id = NEW.user_id
          AND tenant_id = NEW.tenant_id
          AND email IS DISTINCT FROM NEW.email;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ── 6. Widen user_emails_primary_idx ─────────────────────────────────────────
-- Migration 007 narrowed this to (user_id) assuming global uniqueness.
-- That assumption no longer holds.

DROP INDEX IF EXISTS user_emails_primary_idx;

CREATE UNIQUE INDEX user_emails_primary_idx
    ON user_emails (user_id, tenant_id)
    WHERE is_primary = true AND deleted_at IS NULL;
