-- Migration 001: initial schema

-- Extensions
CREATE EXTENSION IF NOT EXISTS "pgcrypto";

-- ── Safe RLS helper ───────────────────────────────────────────────────────────
-- Returns NULL (never throws) so all RLS policies are fail-closed:
--   missing GUC   → NULL   → tenant_id = NULL is always FALSE → 0 rows, no error
--   malformed GUC → NULL   → same
--   valid UUID    → the UUID for comparison
CREATE OR REPLACE FUNCTION app_tenant_id() RETURNS uuid AS $$
DECLARE v text;
BEGIN
  v := current_setting('app.tenant_id', true);
  IF v IS NULL OR v = '' THEN RETURN NULL; END IF;
  RETURN v::uuid;
EXCEPTION WHEN OTHERS THEN RETURN NULL;
END;
$$ LANGUAGE plpgsql STABLE SECURITY DEFINER;

-- ── Triggers ─────────────────────────────────────────────────────────────────

CREATE OR REPLACE FUNCTION touch_row() RETURNS trigger AS $$
BEGIN
    NEW.updated_at     = now();
    NEW.record_version = OLD.record_version + 1;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION sync_primary_email() RETURNS trigger AS $$
BEGIN
    IF NEW.is_primary = true AND NEW.status = 'active' THEN
        UPDATE users SET email = NEW.email WHERE id = NEW.user_id;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- ── users ─────────────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS users (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    tenant_id               UUID NOT NULL,
    email                   TEXT NOT NULL,
    username                TEXT,
    display_name            TEXT NOT NULL DEFAULT '',
    display_name_overridden BOOLEAN NOT NULL DEFAULT false,
    job_title               TEXT NOT NULL DEFAULT '',
    job_title_overridden    BOOLEAN NOT NULL DEFAULT false,
    credentials             JSONB NOT NULL DEFAULT '{}',
    timezone                TEXT NOT NULL DEFAULT 'UTC',
    locale                  TEXT NOT NULL DEFAULT 'en-US',
    phone                   TEXT,
    signature_key           TEXT,
    signature_image_hash    TEXT,
    status                  TEXT NOT NULL DEFAULT 'active'
                                CHECK (status IN ('active','inactive','deleted')),
    provisional             BOOLEAN NOT NULL DEFAULT false,
    record_version          BIGINT NOT NULL DEFAULT 1,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at              TIMESTAMPTZ
);

-- Unique constraint on (id, tenant_id) enables composite FK from child tables.
DO $$ BEGIN
  ALTER TABLE users ADD CONSTRAINT users_id_tenant_uq UNIQUE (id, tenant_id);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

CREATE UNIQUE INDEX IF NOT EXISTS users_tenant_email_active_idx
    ON users (tenant_id, email) WHERE status != 'deleted';

-- DROP + CREATE is the idiomatic idempotency pattern for triggers (no IF NOT EXISTS).
DROP TRIGGER IF EXISTS users_touch_row ON users;
CREATE TRIGGER users_touch_row
    BEFORE UPDATE ON users
    FOR EACH ROW EXECUTE FUNCTION touch_row();

ALTER TABLE users ENABLE ROW LEVEL SECURITY;
DO $$ BEGIN
    CREATE POLICY users_rls ON users
        USING (tenant_id = app_tenant_id())
        WITH CHECK (tenant_id = app_tenant_id());
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- ── user_availability ─────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS user_availability (
    user_id        UUID NOT NULL,
    tenant_id      UUID NOT NULL,
    status         TEXT NOT NULL DEFAULT 'available'
                       CHECK (status IN ('available','busy','ooo')),
    ooo_from       TIMESTAMPTZ,
    ooo_until      TIMESTAMPTZ,
    delegate_id    UUID,
    note           TEXT NOT NULL DEFAULT '',
    record_version BIGINT NOT NULL DEFAULT 1,
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, tenant_id),
    FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE
);

DROP TRIGGER IF EXISTS user_availability_touch_row ON user_availability;
CREATE TRIGGER user_availability_touch_row
    BEFORE UPDATE ON user_availability
    FOR EACH ROW EXECUTE FUNCTION touch_row();

ALTER TABLE user_availability ENABLE ROW LEVEL SECURITY;
DO $$ BEGIN
    CREATE POLICY user_availability_rls ON user_availability
        USING (tenant_id = app_tenant_id())
        WITH CHECK (tenant_id = app_tenant_id());
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- ── user_llm_preferences ──────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS user_llm_preferences (
    user_id           UUID NOT NULL,
    tenant_id         UUID NOT NULL,
    preferred_model   TEXT NOT NULL DEFAULT '',
    writing_tone      TEXT NOT NULL DEFAULT '',
    templates         TEXT[] NOT NULL DEFAULT '{}',
    context_documents TEXT[] NOT NULL DEFAULT '{}',
    record_version    BIGINT NOT NULL DEFAULT 1,
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, tenant_id),
    FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE
);

DROP TRIGGER IF EXISTS user_llm_preferences_touch_row ON user_llm_preferences;
CREATE TRIGGER user_llm_preferences_touch_row
    BEFORE UPDATE ON user_llm_preferences
    FOR EACH ROW EXECUTE FUNCTION touch_row();

ALTER TABLE user_llm_preferences ENABLE ROW LEVEL SECURITY;
DO $$ BEGIN
    CREATE POLICY user_llm_preferences_rls ON user_llm_preferences
        USING (tenant_id = app_tenant_id())
        WITH CHECK (tenant_id = app_tenant_id());
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- ── user_notification_preferences ────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS user_notification_preferences (
    user_id           UUID NOT NULL,
    tenant_id         UUID NOT NULL,
    event_type        TEXT NOT NULL,
    channel           TEXT NOT NULL,
    urgency_threshold TEXT NOT NULL DEFAULT 'any',
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, tenant_id, event_type),
    FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE
);

ALTER TABLE user_notification_preferences ENABLE ROW LEVEL SECURITY;
DO $$ BEGIN
    CREATE POLICY user_notification_preferences_rls ON user_notification_preferences
        USING (tenant_id = app_tenant_id())
        WITH CHECK (tenant_id = app_tenant_id());
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- ── user_emails ───────────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS user_emails (
    id         UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id    UUID NOT NULL,
    tenant_id  UUID NOT NULL,
    email      TEXT NOT NULL,
    is_primary BOOLEAN NOT NULL DEFAULT false,
    status     TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','inactive')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    FOREIGN KEY (user_id, tenant_id) REFERENCES users (id, tenant_id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX IF NOT EXISTS user_emails_primary_idx
    ON user_emails (user_id, tenant_id) WHERE is_primary = true AND status = 'active';

DROP TRIGGER IF EXISTS user_emails_sync_primary ON user_emails;
CREATE TRIGGER user_emails_sync_primary
    AFTER INSERT OR UPDATE ON user_emails
    FOR EACH ROW EXECUTE FUNCTION sync_primary_email();

ALTER TABLE user_emails ENABLE ROW LEVEL SECURITY;
DO $$ BEGIN
    CREATE POLICY user_emails_rls ON user_emails
        USING (tenant_id = app_tenant_id())
        WITH CHECK (tenant_id = app_tenant_id());
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- NOTE: outbox_events and outbox_dead_letters are owned by platform-events.
-- Their schema is applied via outbox.ApplySchema — do NOT define them here.

-- ── processed_events ──────────────────────────────────────────────────────────

CREATE TABLE IF NOT EXISTS processed_events (
    event_id     TEXT NOT NULL,
    consumer     TEXT NOT NULL,
    processed_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (event_id, consumer)
);

-- ── rls_violation_log (1% sampling trigger) ───────────────────────────────────

CREATE TABLE IF NOT EXISTS rls_violation_log (
    id              BIGSERIAL PRIMARY KEY,
    table_name      TEXT NOT NULL,
    row_tenant_id   UUID,
    app_tenant_id   UUID,
    violation_type  TEXT NOT NULL,
    logged_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
