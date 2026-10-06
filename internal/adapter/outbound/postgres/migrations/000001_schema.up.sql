-- Full schema — extensions, ENUM types, the app_tenant_id() helper, every
-- tenant-scoped + housekeeping table (columns, defaults, PKs, CHECKs,
-- indexes), trigger functions + attachments, Row-Level Security, and the
-- admin_readonly compliance role. This service has never been deployed, so
-- there is no rolling-upgrade history to preserve across incremental files —
-- one migration is the whole schema.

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
    LANGUAGE plpgsql STABLE SECURITY DEFINER
    SET search_path = pg_catalog AS $$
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
    -- GAP-01: the S3 object versionId the signature image was confirmed at,
    -- so GetSignatureURL can pin the presigned GET to that exact version
    -- instead of whatever happens to be "current" in the bucket at read time
    -- (which a subsequent re-upload, or an out-of-order CRR replication
    -- event, could have changed). NULL means "unpinned" (PresignGet falls
    -- back to the current object version).
    signature_version_id      text,
    status                    public.user_status NOT NULL DEFAULT 'active',
    source                    public.user_source NOT NULL DEFAULT 'local',
    provisional               boolean NOT NULL DEFAULT false,
    signature_erasure_pending boolean NOT NULL DEFAULT false,
    -- When signature_erasure_pending last flipped true (users_track_signature_erasure
    -- trigger, below); the stale-erasure gauge measures from it. updated_at is
    -- reset by any later profile write, which hid stuck erasures.
    signature_erasure_requested_at timestamp with time zone,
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
-- platform-events' inbox ledger (inbox.Store, one per consumer name). Same
-- shape as the inbox package's own 001_create_processed_events migration:
-- every envelope ID is a UUID, and inbox.Handler rejects anything else.
CREATE TABLE public.processed_events (
    event_id     uuid NOT NULL,
    consumer     text NOT NULL,
    processed_at timestamp with time zone NOT NULL DEFAULT now(),
    CONSTRAINT processed_events_pkey PRIMARY KEY (event_id, consumer)
);

-- ── rls_violation_log (sampled audit trail) ───────────────────────────────
-- RLS is DISABLED on this table (see the RLS section below) so
-- log_rls_violation() — which fires inside an RLS-check context — cannot
-- recurse into itself.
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
    occurred_at       timestamp with time zone NOT NULL DEFAULT now(),
    -- Set when runRLSViolationExporter claims the row (MaintenanceSweeper.
    -- ClaimRLSViolations, FOR UPDATE SKIP LOCKED): each violation is counted
    -- into iam_rls_violations_total by exactly one replica. NULL = not yet
    -- counted.
    exported_at       timestamp with time zone
);

-- ── Indexes ───────────────────────────────────────────────────────────────
-- Does NOT include outbox_events indexes — those are provisioned by
-- platform-events' own outbox.ApplySchema.
--
-- Every partial index encodes a query pattern used by the service:
--   • idx_users_sig_erasure  → reconciler cross-tenant scan (LLD §11.2 K2)
--   • idx_user_avail_delegate → inbound-delegate sweep (LLD §8.7 J1)
--   • idx_user_avail_ooo     → OOO expiry sweep (LLD §8.9)
--   • idx_users_tenant_status → active-user list within a tenant
-- Partial indexes stay small because most rows fall outside the predicate.

-- users
CREATE INDEX idx_users_tenant_id        ON public.users (tenant_id);
CREATE INDEX idx_users_email            ON public.users (email);
CREATE INDEX idx_users_status           ON public.users (status);
CREATE INDEX idx_users_tenant_status    ON public.users (tenant_id, status)
    WHERE deleted_at IS NULL;
-- LLD §4.2: partial index on (id) only for the reconciler's cross-tenant scan.
CREATE INDEX idx_users_sig_erasure      ON public.users (id)
    WHERE signature_erasure_pending = true;
-- Partial-unique on (tenant_id, email) excluding soft-deleted rows so a
-- deleted user's email can be re-provisioned to another user.
CREATE UNIQUE INDEX users_tenant_email_active_idx    ON public.users (tenant_id, email)
    WHERE status <> 'deleted';
-- Partial-unique on (tenant_id, username) — excludes NULL, empty string, and
-- deleted rows. citext makes it case-insensitive.
CREATE UNIQUE INDEX users_tenant_username_active_idx ON public.users (tenant_id, username)
    WHERE username IS NOT NULL AND username OPERATOR(public.<>) ''::public.citext AND status <> 'deleted';

-- user_availability
CREATE INDEX idx_user_avail_tenant      ON public.user_availability (tenant_id);
CREATE INDEX idx_user_avail_ooo         ON public.user_availability (tenant_id, status)
    WHERE status <> 'available';
CREATE INDEX idx_user_avail_delegate    ON public.user_availability (tenant_id, delegate_id)
    WHERE delegate_id IS NOT NULL;
CREATE INDEX user_availability_ooo_sweep_idx ON public.user_availability (ooo_until)
    WHERE status = 'ooo' AND ooo_until IS NOT NULL;
-- Forward half of LLD §8.6a's OOO window management: the candidate rows for
-- AvailabilityRepository.ActivatePendingOOOAtomic (ooo_from reached, status
-- not yet 'ooo') — the activation-direction counterpart of the index above.
CREATE INDEX user_availability_ooo_activation_idx ON public.user_availability (ooo_from)
    WHERE status <> 'ooo' AND ooo_from IS NOT NULL;

-- user_llm_preferences
CREATE INDEX idx_user_llm_prefs_tenant  ON public.user_llm_preferences (tenant_id);

-- user_notification_preferences
CREATE INDEX idx_user_notif_prefs_tenant ON public.user_notification_preferences (tenant_id);
CREATE INDEX idx_user_notif_event        ON public.user_notification_preferences (event_type);
CREATE INDEX idx_user_notif_active       ON public.user_notification_preferences (user_id, event_type)
    WHERE deleted_at IS NULL;

-- user_emails
CREATE INDEX idx_user_emails_user_tenant     ON public.user_emails (user_id, tenant_id);
CREATE INDEX idx_user_emails_primary_lookup  ON public.user_emails (user_id, tenant_id, is_primary, deleted_at, verified_at DESC)
    WHERE is_primary = true AND deleted_at IS NULL;
CREATE UNIQUE INDEX uq_user_emails_active    ON public.user_emails (tenant_id, email)
    WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX user_emails_primary_idx  ON public.user_emails (user_id, tenant_id)
    WHERE is_primary = true AND deleted_at IS NULL;

-- processed_events
CREATE INDEX processed_events_processed_at_idx ON public.processed_events (processed_at);

-- rls_violation_log
-- Supports the maintenance sweeper's `DELETE ... WHERE occurred_at < $1`
-- (see postgres/maintenance.go).
CREATE INDEX rls_violation_log_occurred_at_idx ON public.rls_violation_log (occurred_at);
-- The exporter's claim scan over not-yet-counted rows.
CREATE INDEX rls_violation_log_unexported_idx ON public.rls_violation_log (id)
    WHERE exported_at IS NULL;
-- Partial dedup index (LLD §4.3) — bucket forensic reads by (user, tenant, type)
-- so an attacker who trips the same violation N times per minute alerts once.
CREATE INDEX idx_rls_violation_log_dedup ON public.rls_violation_log
    (user_id, row_tenant_id, violation_type, occurred_at DESC)
    WHERE user_id IS NOT NULL;

-- ── Trigger functions + attachments ─────────────────────────────────────
-- touch_row: BEFORE UPDATE guard that bumps updated_at + record_version
--     ONLY when the row actually changed. The WHEN (OLD.* IS DISTINCT FROM
--     NEW.*) clause on each trigger prevents spurious version bumps from
--     idempotent no-op UPDATEs (LLD §4.5).
-- sync_primary_email: mirrors user_emails.email → users.email whenever the
--     primary flag/email/deleted_at flips, and emits a sampled violation
--     log if a demote leaves the user with no primary email (LLD §4.5).

-- touch_row
CREATE OR REPLACE FUNCTION public.touch_row() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    NEW.updated_at     = now();
    NEW.record_version = OLD.record_version + 1;
    RETURN NEW;
END;
$$;

-- sync_primary_email
-- Mirrors user_emails.email → users.email whenever primary/deleted status
-- flips, per LLD §4.5 invariant: "users.email must always equal the email
-- of the active primary row in user_emails (is_primary = true AND deleted_at
-- IS NULL), or NULL if none exists."
--
-- The tenant_id filter on every UPDATE users is load-bearing (LLD §4.5 close):
-- users.PK is composite (id, tenant_id) so the same user_id can exist in ≥2
-- tenants; without the filter a trigger firing for tenant A could mutate
-- tenant B's users.email. Case 2's `RETURNING INTO` variant would also raise
-- SQLSTATE P0003 (TOO_MANY_ROWS) without it.
CREATE OR REPLACE FUNCTION public.sync_primary_email() RETURNS trigger
    LANGUAGE plpgsql AS $$
DECLARE
    v_next_email public.citext;
BEGIN
    -- Case 1: row is (or becomes) the active primary → push email to users.
    IF NEW.is_primary = true AND NEW.deleted_at IS NULL THEN
        UPDATE users SET email = NEW.email
        WHERE id = NEW.user_id
          AND tenant_id = NEW.tenant_id
          AND email IS DISTINCT FROM NEW.email;

    -- Case 2: row was primary but is now demoted or soft-deleted → find next
    -- primary and promote it. Per LLD §4.5: SELECT the next active primary
    -- ORDER BY verified_at DESC NULLS LAST (deterministic: most recently
    -- verified wins; unverified secondaries are last resort). If no other
    -- active primary exists, next_email is NULL — set users.email to NULL
    -- and log a data-quality alert. Do NOT COALESCE to the old value; a
    -- NULL email is a real alert condition (LLD §4.5) and must not be masked.
    -- idx_user_emails_primary_lookup (above) covers this SELECT.
    ELSIF OLD.is_primary = true AND (NEW.deleted_at IS NOT NULL OR NEW.is_primary = false) THEN
        -- id != NEW.id is not needed: this fires AFTER UPDATE, so NEW has
        -- is_primary=false OR deleted_at IS NOT NULL — it can't match the
        -- WHERE clause below anyway. Matches LLD §4.5 SELECT exactly.
        SELECT email INTO v_next_email
        FROM   user_emails
        WHERE  user_id    = NEW.user_id
          AND  tenant_id  = NEW.tenant_id
          AND  is_primary = true
          AND  deleted_at IS NULL
        ORDER BY verified_at DESC NULLS LAST
        LIMIT 1;

        UPDATE users SET email = v_next_email
        WHERE id = NEW.user_id
          AND tenant_id = NEW.tenant_id
          AND email IS DISTINCT FROM v_next_email;

        -- LLD §4.5: when the last active primary is gone, emit a data-quality
        -- alert (semantic overload of rls_violation_log — see LLD line 949-950).
        -- Dedupe on 5-min-per-user window so a burst of rotations on the same
        -- user doesn't flood alerts. This bypasses the sampled log_rls_violation
        -- helper (which is meant for actual RLS violations) and inlines the
        -- INSERT so we can (a) populate user_id, (b) apply the per-user dedupe
        -- the helper doesn't do.
        IF v_next_email IS NULL THEN
            INSERT INTO rls_violation_log (
                violation_type, app_tenant_id, row_tenant_id, user_id, table_name, query_text
            )
            SELECT 'missing_primary_email', NULL, NEW.tenant_id, NEW.user_id, 'user_emails',
                   format('user_id=%s lost its last primary email', NEW.user_id)
            WHERE NOT EXISTS (
                SELECT 1 FROM rls_violation_log
                WHERE  violation_type = 'missing_primary_email'
                  AND  user_id        = NEW.user_id
                  AND  row_tenant_id  = NEW.tenant_id
                  AND  occurred_at    > now() - interval '5 minutes'
            );
        END IF;
    END IF;
    RETURN NEW;
END;
$$;

-- Trigger attachments. The WHEN guards on touch_row prevent spurious bumps
-- (LLD §4.5 discipline).
CREATE TRIGGER users_touch_row
    BEFORE UPDATE ON public.users
    FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION public.touch_row();

-- track_signature_erasure: stamps signature_erasure_requested_at when the
-- pending flag flips true — on every path that sets it (SoftDelete, signature
-- removal through Update) — and clears it with the flag. A BEFORE trigger on
-- the same UPDATE, so it adds no row version of its own.
CREATE OR REPLACE FUNCTION public.track_signature_erasure() RETURNS trigger
    LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.signature_erasure_pending AND NOT OLD.signature_erasure_pending THEN
        NEW.signature_erasure_requested_at = now();
    ELSIF NOT NEW.signature_erasure_pending THEN
        NEW.signature_erasure_requested_at = NULL;
    END IF;
    RETURN NEW;
END;
$$;

CREATE TRIGGER users_track_signature_erasure
    BEFORE UPDATE OF signature_erasure_pending ON public.users
    FOR EACH ROW EXECUTE FUNCTION public.track_signature_erasure();

CREATE TRIGGER user_availability_touch_row
    BEFORE UPDATE ON public.user_availability
    FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION public.touch_row();

CREATE TRIGGER user_llm_preferences_touch_row
    BEFORE UPDATE ON public.user_llm_preferences
    FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION public.touch_row();

CREATE TRIGGER user_notification_preferences_touch_row
    BEFORE UPDATE ON public.user_notification_preferences
    FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION public.touch_row();

CREATE TRIGGER user_emails_touch_row
    BEFORE UPDATE ON public.user_emails
    FOR EACH ROW WHEN (OLD.* IS DISTINCT FROM NEW.*)
    EXECUTE FUNCTION public.touch_row();

-- Split INSERT vs UPDATE triggers for sync_primary_email: INSERT has no OLD,
-- so the UPDATE trigger's WHEN guard would not compile as-is. Split cleanly.
CREATE TRIGGER user_emails_sync_primary_insert
    AFTER INSERT ON public.user_emails
    FOR EACH ROW EXECUTE FUNCTION public.sync_primary_email();

CREATE TRIGGER user_emails_sync_primary_update
    AFTER UPDATE OF is_primary, email, deleted_at ON public.user_emails
    FOR EACH ROW WHEN (
        NEW.is_primary IS DISTINCT FROM OLD.is_primary
        OR NEW.email      IS DISTINCT FROM OLD.email
        OR NEW.deleted_at IS DISTINCT FROM OLD.deleted_at
    )
    EXECUTE FUNCTION public.sync_primary_email();

-- ── Row-Level Security (LLD §4.3) ─────────────────────────────────────────
-- Two functions:
--   log_rls_violation — SECURITY DEFINER, 1% sampled INSERT into
--       rls_violation_log. Silently swallows its own errors so a logging
--       failure can never abort the caller's transaction.
--   rls_check_tenant — STABLE STRICT SECURITY DEFINER, returns true when the
--       row's tenant_id matches app.tenant_id GUC. Logs one of two violation
--       types on failure:
--         • missing_or_invalid_guc — no GUC set / malformed UUID
--         • cross_tenant_access    — GUC present but points at a different tenant
--
-- Policies use rls_check_tenant in both USING and WITH CHECK so reads AND
-- writes are gated. ENABLE + FORCE means even the table owner cannot bypass
-- RLS without an explicit BYPASSRLS role.
--
-- rls_violation_log itself has RLS DISABLED — required so log_rls_violation
-- (invoked from an RLS-check trigger context) cannot recurse into itself.

-- log_rls_violation
CREATE OR REPLACE FUNCTION public.log_rls_violation(
    p_table_name     text,
    p_row_tenant_id  uuid,
    p_violation_type text
) RETURNS void
    LANGUAGE plpgsql SECURITY DEFINER
    -- pg_temp last: otherwise it is searched first for relations, and a
    -- session could shadow rls_violation_log with a temp table.
    SET search_path = public, pg_temp AS $$
BEGIN
    IF random() > 0.01 THEN RETURN; END IF;
    INSERT INTO rls_violation_log (
        table_name, row_tenant_id, app_tenant_id, violation_type, query_text
    ) VALUES (
        -- Quoted literals redacted: under PgBouncer's simple protocol the
        -- statement text carries interpolated parameter values (emails,
        -- names, phone numbers), and this table is cross-tenant with RLS
        -- disabled. The statement shape is what the forensics need.
        p_table_name, p_row_tenant_id, app_tenant_id(), p_violation_type,
        left(regexp_replace(current_query(), '''(?:[^'']|'''')*''', '''?''', 'g'), 1000)
    );
EXCEPTION WHEN OTHERS THEN
    NULL; -- logging failure must never abort the caller's transaction
END;
$$;

-- rls_check_tenant
CREATE OR REPLACE FUNCTION public.rls_check_tenant(
    p_tenant_id  uuid,
    p_table_name text
) RETURNS boolean
    LANGUAGE plpgsql STABLE STRICT SECURITY DEFINER
    SET search_path = public, pg_temp AS $$
DECLARE
    v_app UUID;
BEGIN
    v_app := app_tenant_id();
    IF v_app IS NULL THEN
        PERFORM log_rls_violation(p_table_name, p_tenant_id, 'missing_or_invalid_guc');
        RETURN false;
    END IF;
    IF p_tenant_id <> v_app THEN
        PERFORM log_rls_violation(p_table_name, p_tenant_id, 'cross_tenant_access');
        RETURN false;
    END IF;
    RETURN true;
END;
$$;

-- log_rls_violation is only called by rls_check_tenant, which runs as the
-- function owner (SECURITY DEFINER), so no other role needs EXECUTE; without
-- this the application role could write forged audit rows directly.
-- rls_check_tenant stays executable — the policies call it as the querying
-- role. (Revoked explicitly from user_profile_app too: scripts/init-db.sql's
-- default privileges grant it EXECUTE on every function the migrator creates.)
REVOKE EXECUTE ON FUNCTION public.log_rls_violation(text, uuid, text) FROM PUBLIC;
DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'user_profile_app') THEN
        REVOKE EXECUTE ON FUNCTION public.log_rls_violation(text, uuid, text) FROM user_profile_app;
    END IF;
END $$;

-- ENABLE + FORCE RLS on tenant-scoped tables
ALTER TABLE public.users                         ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.users                         FORCE  ROW LEVEL SECURITY;
ALTER TABLE public.user_availability             ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_availability             FORCE  ROW LEVEL SECURITY;
ALTER TABLE public.user_llm_preferences          ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_llm_preferences          FORCE  ROW LEVEL SECURITY;
ALTER TABLE public.user_notification_preferences ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_notification_preferences FORCE  ROW LEVEL SECURITY;
ALTER TABLE public.user_emails                   ENABLE ROW LEVEL SECURITY;
ALTER TABLE public.user_emails                   FORCE  ROW LEVEL SECURITY;

-- Explicitly REVOKE from PUBLIC so a mis-provisioned role cannot silently
-- read tenant tables without going through the policy.
REVOKE ALL ON public.users, public.user_availability, public.user_llm_preferences,
              public.user_notification_preferences, public.user_emails
    FROM PUBLIC;

-- Policies
CREATE POLICY users_rls ON public.users
    USING      (rls_check_tenant(tenant_id, 'users'))
    WITH CHECK (rls_check_tenant(tenant_id, 'users'));

CREATE POLICY user_availability_rls ON public.user_availability
    USING      (rls_check_tenant(tenant_id, 'user_availability'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_availability'));

CREATE POLICY user_llm_preferences_rls ON public.user_llm_preferences
    USING      (rls_check_tenant(tenant_id, 'user_llm_preferences'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_llm_preferences'));

CREATE POLICY user_notification_preferences_rls ON public.user_notification_preferences
    USING      (rls_check_tenant(tenant_id, 'user_notification_preferences'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_notification_preferences'));

CREATE POLICY user_emails_rls ON public.user_emails
    USING      (rls_check_tenant(tenant_id, 'user_emails'))
    WITH CHECK (rls_check_tenant(tenant_id, 'user_emails'));

-- rls_violation_log: RLS DISABLED to prevent recursion. log_rls_violation()
-- runs SECURITY DEFINER from within an RLS check trigger. If RLS were
-- enabled on this audit table, the INSERT would itself invoke a policy
-- check → which calls log_rls_violation → infinite recursion.
ALTER TABLE public.rls_violation_log DISABLE ROW LEVEL SECURITY;
ALTER TABLE public.rls_violation_log NO FORCE ROW LEVEL SECURITY;

-- ── admin_readonly compliance role (LLD §4.3 / §4.4) ──────────────────────
-- Cross-tenant compliance / support reader used by dashboards and audit
-- tooling. NOLOGIN + BYPASSRLS, granted SELECT only on the five tenant-scoped
-- tables plus the two housekeeping tables. All other privileges are
-- explicitly withheld.
--
-- ⚠ In production the role would be provisioned by Terraform (owns the
--   CREATE ROLE step outside migrations); this migration then attaches the
--   correct grants. In dev the migrator user typically lacks CREATEROLE, so
--   we skip role creation gracefully and emit a NOTICE. Idempotent + safe to
--   re-run in every environment.

DO $$
DECLARE
    v_can_create BOOLEAN;
BEGIN
    -- Skip everything if the role already exists (Terraform pre-created it,
    -- or a previous run of this migration created it).
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'admin_readonly') THEN
        -- Idempotent: re-assert BYPASSRLS in case it was ever revoked.
        BEGIN
            ALTER ROLE admin_readonly BYPASSRLS;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'admin_readonly exists but current user cannot ALTER ROLE — skipping BYPASSRLS refresh (fine in dev).';
        END;
    ELSE
        -- Role missing. Try to create; skip gracefully if we lack CREATEROLE.
        SELECT rolcreaterole OR rolsuper
          INTO v_can_create
          FROM pg_roles
         WHERE rolname = current_user;

        IF v_can_create THEN
            CREATE ROLE admin_readonly NOLOGIN BYPASSRLS;
        ELSE
            RAISE NOTICE 'admin_readonly role missing and current user (%) lacks CREATEROLE — skipping role creation. In production this role is provisioned by Terraform per LLD §4.3.', current_user;
            RETURN;
        END IF;
    END IF;

    -- Grants — only run if the role exists at this point.
    IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'admin_readonly') THEN
        BEGIN
            REVOKE ALL ON users, user_availability, user_llm_preferences,
                          user_notification_preferences, user_emails
                FROM admin_readonly;

            GRANT SELECT ON users, user_availability, user_llm_preferences,
                            user_notification_preferences, user_emails
                TO admin_readonly;

            -- Reads of housekeeping tables are useful for compliance too, but no writes.
            GRANT SELECT ON rls_violation_log, processed_events TO admin_readonly;

            EXECUTE $c$COMMENT ON ROLE admin_readonly IS
                'LLD §4.3 cross-tenant compliance/support reader. BYPASSRLS + SELECT only.'$c$;
        EXCEPTION WHEN insufficient_privilege THEN
            RAISE NOTICE 'Grants to admin_readonly skipped — current user (%) lacks the GRANT privilege on one or more target tables. In production the migrator role has this.', current_user;
        END;
    END IF;
END$$;
