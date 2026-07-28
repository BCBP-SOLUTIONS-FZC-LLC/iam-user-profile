-- Consolidated schema — replaces legacy migrations 000001..000031 (archived
-- under `archive/`). Same final schema, one clean file per concern.
--
-- This file owns: extensions, ENUM types, the app_tenant_id() helper (needed
-- by any RLS policy that references current_setting), and every tenant-scoped
-- + housekeeping table with its columns, defaults, primary keys, and CHECKs.
-- Indexes live in 000002; triggers in 000003; RLS in 000004; roles in 000005.

-- ── Extensions ────────────────────────────────────────────────────────────
CREATE EXTENSION IF NOT EXISTS citext WITH SCHEMA public;
CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA public;

-- ── Enum types ────────────────────────────────────────────────────────────
CREATE TYPE public.user_status                 AS ENUM ('active', 'disabled', 'deleted');
CREATE TYPE public.user_source                 AS ENUM ('local', 'federated');
CREATE TYPE public.user_availability_status    AS ENUM ('available', 'busy', 'ooo');
CREATE TYPE public.email_source                AS ENUM ('local', 'sso', 'import', 'admin');
CREATE TYPE public.writing_tone                AS ENUM ('formal', 'technical', 'concise', 'persuasive', 'neutral');
CREATE TYPE public.urgency_threshold_level     AS ENUM ('any', 'normal', 'high', 'critical');
CREATE TYPE public.notification_channel        AS ENUM ('email', 'sms', 'in_app', 'push');

-- ── app_tenant_id() ───────────────────────────────────────────────────────
-- Reads the tenant GUC set by the pgcommon GUC bridge. STABLE (evaluates
-- once per statement), SECURITY DEFINER (invoker cannot poison the search
-- path), fail-closed (returns NULL on any error so RLS blocks rather than
-- silently opens).
CREATE OR REPLACE FUNCTION public.app_tenant_id() RETURNS uuid
    LANGUAGE plpgsql STABLE SECURITY DEFINER AS $$
DECLARE v text;
BEGIN
    v := current_setting('app.tenant_id', true);
    IF v IS NULL OR v = '' THEN RETURN NULL; END IF;
    RETURN v::uuid;
EXCEPTION WHEN OTHERS THEN RETURN NULL;
END;
$$;

-- ── users ─────────────────────────────────────────────────────────────────
CREATE TABLE public.users (
    id                        uuid NOT NULL DEFAULT gen_random_uuid(),
    tenant_id                 uuid NOT NULL,
    email                     public.citext,                         -- nullable; canonical source is user_emails
    username                  public.citext,                         -- case-insensitive uniqueness within tenant
    display_name              text NOT NULL DEFAULT '',
    display_name_overridden   boolean NOT NULL DEFAULT false,
    job_title                 text DEFAULT '',                        -- NULLABLE: GDPR scrub sets NULL (LLD §8.7)
    job_title_overridden      boolean NOT NULL DEFAULT false,
    credentials               jsonb NOT NULL DEFAULT '{}'::jsonb,
    timezone                  text NOT NULL DEFAULT 'UTC',
    locale                    text NOT NULL DEFAULT 'en-US',
    phone                     text,
    signature_key             text,
    signature_image_hash      text,
    status                    public.user_status NOT NULL DEFAULT 'active',
    source                    public.user_source NOT NULL DEFAULT 'local',
    provisional               boolean NOT NULL DEFAULT false,
    signature_erasure_pending boolean NOT NULL DEFAULT false,
    last_idp_sync_at          timestamp with time zone,
    record_version            bigint NOT NULL DEFAULT 1,
    created_at                timestamp with time zone NOT NULL DEFAULT now(),
    updated_at                timestamp with time zone NOT NULL DEFAULT now(),
    deleted_at                timestamp with time zone,
    CONSTRAINT users_pkey                 PRIMARY KEY (id, tenant_id),
    CONSTRAINT users_record_version_check CHECK (record_version > 0)
);

-- ── user_availability ─────────────────────────────────────────────────────
CREATE TABLE public.user_availability (
    user_id        uuid NOT NULL,
    tenant_id      uuid NOT NULL,
    status         public.user_availability_status NOT NULL DEFAULT 'available',
    ooo_from       timestamp with time zone,
    ooo_until      timestamp with time zone,
    delegate_id    uuid,
    note           text NOT NULL DEFAULT '',
    record_version bigint NOT NULL DEFAULT 1,
    updated_at     timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT user_availability_pkey                 PRIMARY KEY (user_id, tenant_id),
    CONSTRAINT user_availability_record_version_check CHECK (record_version > 0),
    -- chk_ooo_window: LLD §4.2 relaxed from > to >= so zero-length windows are permitted.
    CONSTRAINT chk_ooo_window CHECK (
        status <> 'ooo'
        OR (ooo_from IS NOT NULL AND ooo_until IS NOT NULL AND ooo_until >= ooo_from)
    ),
    -- Composite FK to users (LLD §4.2): DB-level referential integrity forbids
    -- child rows referencing a users row in a different tenant. ON DELETE CASCADE
    -- means child rows follow the parent when SoftDelete's explicit deletes lag
    -- behind a hard delete (belt-and-suspenders with the service-layer DELETE).
    CONSTRAINT fk_user_availability_user
        FOREIGN KEY (user_id, tenant_id)
        REFERENCES public.users (id, tenant_id) ON DELETE CASCADE
);

-- ── user_llm_preferences ──────────────────────────────────────────────────
CREATE TABLE public.user_llm_preferences (
    user_id           uuid NOT NULL,
    tenant_id         uuid NOT NULL,
    preferred_model   text NOT NULL DEFAULT '',
    writing_tone      public.writing_tone,                                -- nullable: NULL = preference not set
    templates         text[] NOT NULL DEFAULT '{}',
    context_documents text[] NOT NULL DEFAULT '{}',
    record_version    bigint NOT NULL DEFAULT 1,
    updated_at        timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT user_llm_preferences_pkey                 PRIMARY KEY (user_id, tenant_id),
    CONSTRAINT user_llm_preferences_record_version_check CHECK (record_version > 0),
    CONSTRAINT chk_templates_max_20                      CHECK (cardinality(templates) <= 20),
    CONSTRAINT chk_templates_no_nulls                    CHECK (array_position(templates, NULL::text) IS NULL),
    CONSTRAINT chk_context_documents_max_10              CHECK (cardinality(context_documents) <= 10),
    CONSTRAINT chk_context_documents_no_nulls            CHECK (array_position(context_documents, NULL::text) IS NULL),
    CONSTRAINT fk_user_llm_preferences_user
        FOREIGN KEY (user_id, tenant_id)
        REFERENCES public.users (id, tenant_id) ON DELETE CASCADE
);

-- ── user_notification_preferences ─────────────────────────────────────────
CREATE TABLE public.user_notification_preferences (
    user_id           uuid NOT NULL,
    tenant_id         uuid NOT NULL,
    event_type        text NOT NULL,
    urgency_threshold public.urgency_threshold_level NOT NULL DEFAULT 'any',
    channels          text[] NOT NULL DEFAULT '{}',
    record_version    bigint NOT NULL DEFAULT 1,
    deleted_at        timestamp with time zone,
    created_at        timestamp with time zone NOT NULL DEFAULT now(),
    updated_at        timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT user_notification_preferences_pkey                 PRIMARY KEY (user_id, tenant_id, event_type),
    CONSTRAINT user_notification_preferences_record_version_check CHECK (record_version > 0),
    CONSTRAINT chk_channels_max_4                                 CHECK (cardinality(channels) <= 4),
    CONSTRAINT chk_channels_no_nulls                              CHECK (array_position(channels, NULL::text) IS NULL),
    CONSTRAINT fk_user_notification_preferences_user
        FOREIGN KEY (user_id, tenant_id)
        REFERENCES public.users (id, tenant_id) ON DELETE CASCADE
);

-- ── user_emails ───────────────────────────────────────────────────────────
CREATE TABLE public.user_emails (
    id             uuid NOT NULL DEFAULT gen_random_uuid(),
    user_id        uuid NOT NULL,
    tenant_id      uuid NOT NULL,
    email          public.citext NOT NULL,
    is_primary     boolean NOT NULL DEFAULT false,
    source         public.email_source NOT NULL DEFAULT 'local',
    verified_at    timestamp with time zone,
    deleted_at     timestamp with time zone,
    record_version bigint NOT NULL DEFAULT 1,
    created_at     timestamp with time zone NOT NULL DEFAULT now(),
    updated_at     timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT user_emails_pkey                 PRIMARY KEY (id),
    CONSTRAINT user_emails_record_version_check CHECK (record_version > 0),
    CONSTRAINT chk_primary_must_be_verified     CHECK ((NOT is_primary) OR (verified_at IS NOT NULL)),
    CONSTRAINT fk_user_emails_user
        FOREIGN KEY (user_id, tenant_id)
        REFERENCES public.users (id, tenant_id) ON DELETE CASCADE
);

-- ── processed_events (SQS consumer idempotency) ───────────────────────────
CREATE TABLE public.processed_events (
    event_id     text NOT NULL,
    consumer     text NOT NULL,
    processed_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT processed_events_pkey PRIMARY KEY (event_id, consumer)
);

-- ── rls_violation_log (sampled audit trail) ───────────────────────────────
-- RLS is DISABLED on this table (see migration 000004) so log_rls_violation()
-- — which fires inside an RLS-check context — cannot recurse into itself.
CREATE TABLE public.rls_violation_log (
    id                bigserial PRIMARY KEY,
    table_name        text NOT NULL,
    row_tenant_id     uuid,
    app_tenant_id     uuid,
    violation_type    text NOT NULL,
    user_id           uuid,
    session_role      text DEFAULT SESSION_USER,
    client_addr       inet DEFAULT inet_client_addr(),
    application_name  text DEFAULT current_setting('application_name', true),
    query_text        text,
    occurred_at       timestamp with time zone NOT NULL DEFAULT now()
);
