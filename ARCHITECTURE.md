


# Architecture

This document describes the internal structure, dependency rules, and runtime data flows of `iam-user-profile`.

`iam-user-profile` is a **private Go service** (`github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile`, Go 1.26.11+) designed to run as a containerised microservice (3–10 replicas, HPA on CPU/memory utilization with RPS as an optional third metric) — not yet deployed to any live environment (see [`VERSIONING.md`](VERSIONING.md)). It owns the application-side user record — everything Keycloak does not own.

---

## Layer model

The service is organised in concentric Clean Architecture layers. Inner layers have **zero knowledge** of outer layers; dependencies always point inward.

> Source: [`docs/architecture/mermaid/layer-model.mmd`](docs/architecture/mermaid/layer-model.mmd)

```mermaid
graph TD
    subgraph cmd["Composition Roots  —  cmd/"]
        main["server/main.go + server/wiring.go\nwire all dependencies (wiring.go: buildGlueCodec · buildSNSPublisher)\napp pool + sysPool (BYPASSRLS from SYSTEM_DATABASE_URL)\nrouter registration + RequireJSONContentType middleware\ninbox.Store per consumer · DLQ publisher + RequireDLQ preflight\nbackground workers (all defer goroutineRecover for crash safety):\nrunOOOSweep (per-tick closure recovery) · runMaintenanceSweep\n(rls_violation_log, outbox PrunePublished, inbox Store.Prune)\nrunRLSViolationExporter · runProvisionalStaleExporter\nrunSignatureErasurePendingExporter\noutboxRunnerHealthy atomic.Bool → /readyz fails on unexpected runner exit\ncacheObs{} implements port.CacheObserver → metrics.RecordCacheHit/Miss\ncheckPoolRoles — app role NOSUPERUSER NOBYPASSRLS · sysPool BYPASSRLS + UPDATE\nS3_PRESIGN_EXPIRY_SECONDS 30–900 (default 300)\ngraceful shutdown order: HTTP → outbox.Stop → cancelBg → SQS → cache → pools"]
        swagger_info["server/swagger_info.go\nSwaggo API metadata annotations"]
        reconciler["reconciler/main.go\nsignature-erasure reconciler binary\n(CronJob every 5 min — sibling of cmd/server/)\nown ServiceAccount / IRSA role / NetworkPolicy\nsysPool (startup check: BYPASSRLS + UPDATE) + optional S3 replica client\nwalks users where signature_erasure_pending = true (random order),\ncalls DeleteAllVersions on PRIMARY + REPLICA, clears the flag\nclassifies failures by error_reason label\nservice identity iam-user-profile; exits without SYSTEM_DATABASE_URL outside dev\npushMetrics → PROMETHEUS_PUSHGATEWAY_URL (cronjob=signature-erasure)"]
    end

    subgraph adapters_in["Inbound Adapters  —  internal/adapter/inbound/"]
        http_h["http/\nUserHandler · AvailabilityHandler\nPreferencesHandler · SignatureHandler\nLLMContextHandler · InternalHandler\nAsyncAPIHandler · SwaggerThemeHandler · SwaggerInitializerHandler\nvalidation.go — abortValidationErrors · checkRateLimit · checkPresignRateLimit
errors.go — mustRC · handleError · abortWithDomainError
swagger_problem.go — ProblemDetails (swaggo doc type)
dto.go — request/response DTOs"]
        consumer["consumer/\nUserEventConsumer{Handle} (TenantOffboarded -> ScrubTenant)\nDelegationEventConsumer{Handle} (DelegationEnded -> ClearDelegatePointer)\ndedup.go — withDedup (platform-events inbox.Handler + countingLedger) · ackUnknown\nnewSQSConsumer (events.GlueDecodeCodec · events.WithDLQForwarding)\nRequireDLQ — startup DLQ preflight per configured queue"]
    end

    subgraph adapters_out["Outbound Adapters  —  internal/adapter/outbound/"]
        postgres["postgres/\nUserRepository (Insert · LockLive · Upsert · CAS Update)\nAvailabilityRepository · PreferencesRepository\nTxRunner · MaintenanceSweeper (rls_violation_log prune · ClaimRLSViolations\n· CountProvisionalStale) · PoolRolePosture\nWithSysPool() on each cross-tenant repo\nDSNFromEnv / MigrationDSNFromEnv / SystemDSNFromEnv over pgcommon\nSystemPoolConfig (PoolName=system, PgBouncer mode) — LLD §4.4\nwrapConnErr (pgcommon Is* classifiers → ErrDependencyUnavailable)\nmigrations/ 000001_schema (single, consolidated)\nNote: OutboxPublisher moved to test/fixtures/ (test-only, bypasses ValidatingCodec)"]
        valkey["valkey/\nCacheAdapter (go-redis/v9)\nUser · LLMCtx · LLMPrefs · NotifPrefs · Sig keys\nFill (SET NX) · Refresh (replace unless tombstoned)\nInvalidate (60 s tombstone) · MGet · RateLimitIncr\nWithObserver(port.CacheObserver) → hit/miss metrics\nkeyOp() extracts prefix label for observer"]
        eventbus["eventbus/\nPublisher (port.EventPublisher, takes events.Codec) · ValidatingCodec (aka SchemaValidator)\nGlueCodec (events.Codec, wired via events.WithCodec at SNS-publish\ntime — the real Glue pair, distinct from Publisher's enqueue-time codec).\nNo-op case uses platform-events' own events.NoopCodec directly (no local duplicate)"]
        s3["s3/\nObjectStore — PresignPut · PresignGet · ComputeHash · Delete\nDeleteAllVersions (paginated, primary + replica)\nWithReplica(client, bucket) — LLD §8.7 K2 CRR erasure\nAll 4 ops emit OTel spans (iam-user-profile/s3 scope)"]
        metrics["metrics/  (go-arch-lint component: observability)\nbusiness.go — Enterprise Platform Observability Standard (3 tiers):\nTier 1/2 from the registry (gincommon.NewSharedCounterVec):\nplatform_duplicate_messages_total · iam_rls_violations_total{violation_type} (AddRLSViolations)\n(platform_messages_received/processed/failed_total are recorded by platform-events)\nTier 3 iam_user_profile_* (gincommon.NewCounterVec / NewGauge):\nusers_provisioned · users_deleted · availability_changes\nsignatures_uploaded · signatures_deleted · stale_idp_sync_skipped\nprovisional_users_stale (gauge) · signature_erasure_pending (gauge)\nsignature_erasure_pending_stale (gauge) · signature_erasure_failed{error_reason}\nprocessed_events_duplicates{consumer} · unknown_event_acknowledged{consumer,event_type}\ncache_hits_total{operation} · cache_misses_total{operation} (Valkey read outcomes)\n19 PrometheusRule alerts (incl. IAMUserProfileQueueDepthHigh)\nAll carry {domain=iam,service,environment}\nstandard_test.go — registration order · obsregistry.Validate · metricslint scrape"]
    end

    subgraph eventschema_grp["Leaf packages  —  internal/ · api/"]
        eventschema["eventschema/\nJSON Schemas derived from api/asyncapi.yaml\n(make extract-schemas) — 5 published embedded\n+ tenant_offboarded.json (governance only)"]
        api_spec["api/  (go-arch-lint component: api_spec)\nembed.go — AsyncAPISpec []byte (go:embed asyncapi.yaml)\nserved by GET /asyncapi · /asyncapi.yaml"]
        glueformat["glueformat/\nGlue wire-format header PrependHeader · StripHeader\n(publish side; consumers use events.GlueDecodeCodec)"]
    end

    subgraph core["Core  —  internal/core/"]
        service["service/\nUserService · AvailabilityService\nPreferencesService · LLMContextService\nProvisioningService\nvalidator.go — ValidateDisplayName · ValidatePhone\nValidateTimezone · ValidateLocale · ValidateCredentials\nValidateOOOWindow · ValidateLLMTone\nValidateContextDocuments · ValidateTemplates\n(+ ~10 more — see validator.go)"]
        port["port/\nUserRepository · AvailabilityRepository\nPreferencesRepository · Cache\nObjectStore · EventPublisher · TxRunner\n(consumer dedup: platform-events inbox.Ledger — no local port)"]
        domain["domain/\nUser · Availability · LLMPreferences\nNotificationPreference · LLMContext\nDomainEvent · DomainError\nUserStatus · AvailabilityStatus\nUserProvisioned · UserUpdated · UserStatusChanged\nUserAvailabilityChanged · UserDeleted"]
    end

    subgraph pkg["Shared Packages  —  pkg/"]
        requestctx["requestctx/\nRequestContext{UserID, TenantID, Roles, ClientIP, UserAgent}\nWithContext · FromContext · HasRole · IsAdmin"]
    end

    subgraph tests["Tests  —  test/"]
        unit["unit/\nvalidator · user_service\navailability_service · preferences_service\nprovisioning_service · llm_context_service\ndomain · port · helpers · requestctx"]
        postgres_t["postgres/\nRLS policy enforcement (testcontainers)"]
        integration["integration/\ncross-layer tests"]
        fixtures["fixtures/\nFakeAvailabilityRepo · MockCache · FailingMockCache\nFakeTxRunner · MockContextEventPublisher\nNewUser · NewRequestContext\nInitMetrics · TestObservabilityConfig (one gincommon identity)"]
    end

    main        --> http_h
    main        --> consumer
    main        --> postgres
    main        --> valkey
    main        --> eventbus
    main        --> s3
    main        --> metrics
    reconciler  --> postgres
    reconciler  --> s3
    reconciler  --> metrics
    reconciler  --> service
    http_h      --> service
    http_h      --> port
    http_h      --> requestctx
    http_h      --> metrics
    http_h      --> api_spec
    consumer    --> service
    consumer    --> metrics
    consumer    --> port
    service     --> port
    service     --> domain
    service     --> requestctx
    postgres    --> port
    postgres    --> domain
    valkey      --> port
    eventbus    --> port
    eventbus    --> eventschema
    eventbus    --> glueformat
    eventbus    --> domain
    s3          --> port
    s3          --> domain
    port        --> domain
    unit        -.->|"imports"| service
    unit        -.->|"imports"| domain
    postgres_t  -.->|"imports"| postgres
    integration -.->|"imports"| http_h
    unit        -.-> fixtures
    integration -.-> fixtures
```

**Rule:** `domain` ← `port` ← `service` ← `adapter` ← `cmd`. `core/service` may also import `pkg/requestctx` (allowed by `.go-arch-lint.yml`). Nothing in `core/` imports `adapter/`. Tests import service and domain packages but are not part of the production dependency chain. Enforced in CI by `go-arch-lint` (`make arch-lint`), whose components are: `domain`, `port`, `service`, `requestctx`, `txcontext` (new — `pkg/txcontext`, carries `pgcommon.Tx` in context), the dependency-free leaves `eventschema`, `glueformat`, `api_spec` (`api/`) and `observability` (`adapter/outbound/metrics` — instrumentation, importable by both adapter groups), `adapters_inbound` (`http`, `consumer` → service/port/domain/requestctx/txcontext/observability/api_spec), `adapters_outbound` (`postgres`, `valkey`, `eventbus`, `s3` → port/domain/eventschema/observability/glueformat/txcontext — never service, never inbound), `docs_swagger`, and `cmd` (both binaries, may import everything). The two adapter groups never import each other: `eventbus` reads the active `pgcommon.Tx` through `pkg/txcontext.TxFromContext` (not `port` — which must stay pgx-free — and not the `postgres` package directly).

---

## Package dependency graph

Arrows represent Go `import` relationships (module-internal only).

> Source: [`docs/architecture/mermaid/package-dependencies.mmd`](docs/architecture/mermaid/package-dependencies.mmd)

```mermaid
graph LR
    main(["cmd/server/main.go"])
    reconciler(["cmd/reconciler/main.go\nsignature-erasure CronJob"])

    http_h(["adapter/inbound/http"])
    consumer(["adapter/inbound/consumer"])

    postgres(["adapter/outbound/postgres"])
    valkey(["adapter/outbound/valkey"])
    eventbus(["adapter/outbound/eventbus"])
    s3(["adapter/outbound/s3"])
    metrics(["adapter/outbound/metrics"])

    user_svc(["core/service — UserService"])
    avail_svc(["core/service — AvailabilityService"])
    prefs_svc(["core/service — PreferencesService"])
    llm_svc(["core/service — LLMContextService"])
    prov_svc(["core/service — ProvisioningService"])
    sig_svc(["core/service — SignatureErasureService"])
    validator(["core/service — validator.go"])

    port(["core/port"])
    domain(["core/domain"])
    eventschema(["internal/eventschema"])
    glueformat(["internal/glueformat\nGlue header prepend/strip"])
    requestctx(["pkg/requestctx"])
    api(["api\nAsyncAPISpec []byte — go:embed asyncapi.yaml"])
    swag(["docs/swagger\nswaggo spec — blank import"])

    main        --> http_h
    main        --> consumer
    main        --> postgres
    main        --> valkey
    main        --> eventbus
    main        --> s3
    main        --> metrics
    main        --> user_svc
    main        --> avail_svc
    main        --> prefs_svc
    main        --> llm_svc
    main        --> prov_svc
    main        --> domain
    main        --> port
    main        --> eventschema
    main        --> swag

    http_h      --> user_svc
    http_h      --> avail_svc
    http_h      --> prefs_svc
    http_h      --> llm_svc
    http_h      --> prov_svc
    http_h      --> validator
    http_h      --> port
    http_h      --> domain
    http_h      --> requestctx
    http_h      --> api

    consumer    --> prov_svc
    consumer    --> avail_svc
    consumer    --> port
    consumer    --> domain
    consumer    --> metrics

    reconciler  --> postgres
    reconciler  --> s3
    reconciler  --> metrics
    reconciler  --> sig_svc
    reconciler  --> port
    sig_svc     --> port
    sig_svc     --> domain

    user_svc    --> port
    user_svc    --> domain
    user_svc    --> requestctx
    avail_svc   --> port
    avail_svc   --> domain
    prefs_svc   --> port
    prefs_svc   --> domain
    llm_svc     --> port
    llm_svc     --> domain
    prov_svc    --> port
    prov_svc    --> domain
    validator   --> domain

    postgres    --> port
    postgres    --> domain
    valkey      --> port
    eventbus    --> port
    eventbus    --> eventschema
    eventbus    --> glueformat
    eventbus    --> domain
    s3          --> port
    s3          --> domain
    http_h      --> metrics

    port        --> domain
```

`core/domain` is the dependency sink — it imports nothing from this module. `core/port` imports only `core/domain`. `api` (the embedded AsyncAPI spec, `api/embed.go`) is a leaf like `domain`/`requestctx` — only `adapter/inbound/http` imports it, to serve `GET /asyncapi`/`GET /asyncapi.yaml` without a disk read (see Developer tools below).

The edges are the module-internal imports `go list` reports for each production package (`cmd/server` also blank-imports `docs/swagger` to register the generated OpenAPI spec). The block above is a verbatim copy of `docs/architecture/mermaid/package-dependencies.mmd`.

---

## Request flow

Every HTTP request passes through the full middleware stack before reaching a handler. Each deferred action runs in reverse as the call stack unwinds.

> Source: [`docs/architecture/mermaid/request-flow.mmd`](docs/architecture/mermaid/request-flow.mmd)

```mermaid
sequenceDiagram
    participant Client
    participant GW as Envoy Gateway / API Gateway
    participant OBS as ObservabilityMiddlewares
    participant AUTH as RequireAuth + GUCBridge
    participant H as Gin Handler
    participant VAL as service/validator.go
    participant Cache as Valkey Cache
    participant SVC as core/service
    participant DB as PostgreSQL (RLS)

    Client ->>+ GW: HTTP request
    GW ->>+ OBS: inject x-user-id, x-tenant-id, x-tenant-roles
    Note over OBS: PanicRecovery · RequestID · Tracing<br/>CorrelationHeaders · Metrics · Logging

    OBS ->>+ AUTH: c.Next()
    Note over AUTH: RequireAuth — 401 if headers absent/invalid<br/>ContextMiddleware — build RequestContext{UserID, TenantID, Roles, ClientIP, UserAgent}<br/>GUCBridgeMiddleware — set pgcommon.GUCSet for RLS injection

    AUTH ->>+ H: c.Next()
    Note over H: parse :id path param (uuid.Parse)<br/>authZ check — 403 if not self or admin

    H ->>+ VAL: Validate*(field, value)
    Note over VAL: collect ALL errors before responding<br/>pure functions — no I/O

    alt validation errors present
        VAL -->> H: []FieldError
        H -->> Client: 422 application/problem+json {type, title, status:422, errorCode:VALIDATION_FAILED, validationErrors:[{field,message}]}
        Note over H: WARN log — field + code only, no PII
    else validation passes
        VAL -->> H: nil
    end
    deactivate VAL

    H ->>+ Cache: Get(up:user:{tenant}:{user})

    alt cache hit
        Cache -->> H: JSON profile bytes
        Note over H: decode → return 200 immediately
    else cache miss
        Cache -->> H: nil

        H ->>+ SVC: GetUser / UpdateUser / etc.
        SVC ->>+ DB: SELECT / UPDATE
        Note over DB: RLS enforces tenant isolation via app.* GUCs<br/>missing GUC → empty result (fail closed)<br/>pgcommon SET LOCAL statement_timeout 5s · lock_timeout 2s<br/>(expiry / outage → 503 dependency_unavailable)
        DB -->>- SVC: rows

        opt write operation
            Note over SVC,DB: RunInTx{ UPDATE business_row + INSERT outbox_events }<br/>cache tombstone after commit
        end

        SVC -->>- H: entity or DomainError
    end
    deactivate Cache

    H -->>- AUTH: response (200/201/204/4xx/5xx — internal write endpoints return 200 per LLD §8.8)
    AUTH -->>- OBS: return
    OBS -->>- GW: return
    Note over OBS: http_request log written · metrics observed · OTel span ended
    GW -->>- Client: HTTP response + X-Trace-ID + X-Request-ID
```

**Middleware execution model (deferred reverse order):**
```
PanicRecovery.defer ─────────────────────────── (6) catches panic from all below
  RequestID                                       (1) set/echo request ID
    Tracing.defer ──────────────────────────────  (5) finalise span attributes + status
      Metrics.defer ──────────────────────────── (4) observe duration, sizes, status class
        Logging.defer ──────────────────────────  (3) write http_request log after response
          RequireAuth                              (2a) 401 if headers absent/invalid
            GUCBridgeMiddleware                    (2b) inject RLS GUC into pgx context
              Handler ← executes here
```

---

## Write flow and transactional outbox

Every mutating operation writes the business row and the domain event in the **same transaction** — no dual-write risk.

> Source: [`docs/architecture/mermaid/write-flow.mmd`](docs/architecture/mermaid/write-flow.mmd)

```mermaid
sequenceDiagram
    participant H as Handler
    participant SVC as service (e.g. UserService)
    participant TX as pgcommon.RunInTx
    participant DB as PostgreSQL
    participant Validator as eventbus.ValidatingCodec (aka SchemaValidator)
    participant OB as outbox_events table
    participant Cache as Valkey
    participant Runner as OutboxRunner
    participant SNS as AWS SNS

    H ->>+ SVC: UpdateUser(ctx, tenantID, userID, input)
    Note over SVC: load entity from DB<br/>apply field changes<br/>validate domain rules (e.g. IANA timezone)

    SVC ->>+ TX: RunInTx(ctx, func)

    TX ->>+ DB: BEGIN
    DB -->> TX: tx started

    TX ->>+ DB: UPDATE users SET ... WHERE id=$1 AND deleted_at IS NULL<br/>AND record_version=$2 (expected_version, else the snapshot's version)
    alt record_version mismatch (0 rows affected)
        DB -->> TX: 0 rows
        TX -->> SVC: ErrVersionConflict (re-checked in the same tx: missing / soft-deleted → 404 user_not_found)
        SVC -->> H: pinned expected_version → 409 version_conflict<br/>unpinned → retryOnVersionConflict re-reads + re-applies (3 attempts)
    else update succeeds
        DB -->>- TX: 1 row updated

        TX ->>+ Validator: codec.Encode(ctx, event.Type, jsonPayload) — validation only, bytes discarded
        Note over Validator: validates payload against registered JSON Schema (fail-closed).<br/>On invalid/unknown type → error → whole TX rolls back.<br/>No wire-format encoding here — Glue encoding (if GLUE_REGISTRY_NAME set)<br/>happens later, at SNS-publish time, via events.WithCodec.
        Validator -->>- TX: nil

        TX ->>+ OB: outbox.EnqueueOrdered(key user/{tenant}/{user}) — INSERT outbox_events(id, event_type, payload JSONB, tenant_id, trace_id, created_at, scheduled_at)
        Note over OB: envelope written as json.RawMessage (PgBouncer-safe JSONB — see publisher.go)
        OB -->>- TX: inserted

        TX ->>+ DB: COMMIT
        DB -->>- TX: committed
    end

    TX -->>- SVC: nil (success)

    SVC ->>+ Cache: Invalidate(up:user:{tenant}:{user}) — SET 60 s tombstone
    Note over Cache: best-effort — blocks an in-flight read's stale back-fill (Fill = SET NX),<br/>on failure the short TTL self-heals
    Cache -->>- SVC: ok

    SVC -->>- H: updated entity

    Note over Runner: polls outbox_events every 500ms
    Runner ->>+ OB: SELECT ... WHERE published_at IS NULL LIMIT 50
    OB -->>- Runner: unpublished events

    Runner ->>+ SNS: Publish(topicARN, event JSON)
    SNS -->>- Runner: MessageID

    Runner ->>+ OB: UPDATE outbox_events SET published_at=now() WHERE id=...
    OB -->>- Runner: marked published
```

---

## Provisioning flow

New users are provisioned when Keycloak fires a `user.created` webhook. The flow is idempotent — safe to replay.

> Source: [`docs/architecture/mermaid/provisioning-flow.mmd`](docs/architecture/mermaid/provisioning-flow.mmd)

```mermaid
sequenceDiagram
    participant KC as Keycloak
    participant EC as Inbound Consumer
    participant API as POST /internal/users
    participant VAL as service/validator.go
    participant PROV as ProvisioningService
    participant DB as PostgreSQL
    participant OB as outbox_events
    participant Cache as Valkey

    KC ->>+ EC: Keycloak user.created webhook (HMAC signed)
    Note over EC: verify HMAC signature<br/>dedup: check the Event Consumer's own processed_events(id, consumer)<br/>extract: user_id, tenant_id, email, username, attributes

    EC ->>+ API: POST /api/v1/internal/users<br/>{user_id, tenant_id, email, username, display_name, event_time?, ...}<br/>optional Idempotency-Key (cached response replayed)
    Note over API: x-tenant-roles: iam-system<br/>GUCBridgeMiddleware sets RLS GUC

    API ->>+ VAL: ValidateEmail, ValidateDisplayName, ValidateUsername
    Note over VAL: email — RFC 5321+5322, lowercase, max 254 total, local≤64, no consecutive/leading/trailing dots, TLD≥2<br/>username — 3-64 chars, [a-z0-9_-] after ToLower<br/>display_name — 1-200 chars, no control chars

    alt validation fails
        VAL -->> API: []FieldError
        API -->> EC: 422 application/problem+json {type, title, status:422, errorCode:VALIDATION_FAILED, validationErrors:[{field,message}]}
        EC -->> KC: NACK / retry
    else validation passes
        VAL -->>- API: nil

        API ->>+ PROV: Provision(ctx, input)
        Note over PROV: snapshot FindByID — soft-deleted → 404 (never resurrected)<br/>live, non-provisional row → idempotent replay, no write, no event

        PROV ->>+ DB: RunInTx{ … }
        alt no row in the snapshot
            PROV ->> DB: UserRepository.Insert — INSERT … ON CONFLICT DO NOTHING
            alt inserted (this writer won)
                PROV ->> DB: UpsertPrimaryEmail · seed user_availability (available) · seed user_llm_preferences<br/>TouchLastIdpSync(event_time) when supplied
                PROV ->> OB: INSERT outbox_events(UserProvisioned) — ONLY the inserter announces the user
            else lost the insert race (a concurrent create or lazy stub committed)
                Note over PROV: fall through to enrichment below
            end
        end
        opt row exists (normally the lazy self-provision stub)
            PROV ->> DB: LockLive(user, FOR NO KEY UPDATE) — 404 if soft-deleted meanwhile
            PROV ->> DB: re-read the row inside the tx — already non-provisional → idempotent no-op
            PROV ->> DB: UserRepository.Upsert — enriches identity, clears provisional<br/>never writes status (a stub disabled by an earlier IdP PATCH stays disabled)<br/>respects display_name_overridden / job_title_overridden
            PROV ->> DB: UpsertPrimaryEmail · TouchLastIdpSync(event_time) — defaults NOT reseeded
            PROV ->> OB: INSERT outbox_events(UserUpdated{changed_fields}) — only if identity changed
        end
        DB -->>- PROV: committed atomically

        PROV ->>+ Cache: Invalidate(up:user:{tenant}:{user}) — 60 s tombstone
        Cache -->>- PROV: ok (best-effort)

        PROV -->>- API: *domain.User (re-read)

        API -->>- EC: 200 UserResponse{provisional: false} (LLD §8.8.15)

        EC ->>+ DB: INSERT processed_events(id, consumer, processed_at) — the Event Consumer's own ledger, not this service's
        DB -->>- EC: idempotency record stored

        EC -->>- KC: ACK
    end

    Note over EC,API: Subsequent Keycloak update events<br/>call PATCH /internal/users/:id instead<br/>— refreshes SAML attributes, email, username, status<br/><br/>IdP recency guard: if event_time <= users.last_idp_sync_at<br/>the patch is a no-op (no columns change, NO event emitted,<br/>iam_user_profile_stale_idp_sync_skipped_total is incremented).<br/>On successful apply, last_idp_sync_at is bumped in the same tx,<br/>a status change also emits UserStatusChanged next to UserUpdated<br/>(and status→disabled runs the inbound-delegate sweep).
```

**Lazy self-provision:** If a user calls `GET /users/:id` (self) before the inbound consumer has run, `UserService.EnsureSelfProvisioned` creates a minimal provisional row (placeholder email `provisional+<id>@invalid`) from the trusted identity headers, seeds availability and LLM-preference defaults and emits `UserProvisioned` — through `UserRepository.Insert` (`ON CONFLICT DO NOTHING`), never an upsert, so a full provision that committed first is never overwritten.

**Only the inserter announces the user.** `Provision` on a brand-new user also uses `Insert`: of two concurrent creates (a replayed webhook without an `Idempotency-Key`, or a first-login stub racing the webhook) exactly one inserts, seeds defaults and emits `UserProvisioned`; the loser falls through to enrichment. Enriching an existing provisional row runs under `UserRepository.LockLive` (`FOR NO KEY UPDATE` — a soft-delete that committed since the snapshot returns 404 instead of letting `UpsertPrimaryEmail` write the real email back into the scrubbed row) and re-reads the row inside the transaction, so the diff and the event describe the row as it is now. `UserRepository.Upsert` enriches identity and clears `provisional`, but **never writes `status`** — status moves only through `Update`/`SoftDelete`, which emit `UserStatusChanged`, so a stub disabled by an IdP PATCH that overtook its create webhook stays disabled. Enrichment emits `UserUpdated{changed_fields}` (only if an identity field changed), not a second `UserProvisioned`, and does not reseed availability or preferences.

**IdP recency guard (`PATCH /internal/users/:id`):** Keycloak update webhooks carry an `event_time`. The handler compares it against `users.last_idp_sync_at` inside the same transaction — when `event_time <= users.last_idp_sync_at` the patch is a no-op: no columns change, no `UserUpdated` event is emitted, and `iam_user_profile_stale_idp_sync_skipped_total` is incremented. On successful application, `last_idp_sync_at` is bumped in the same tx via `UserRepository.TouchLastIdpSync`; a patch that changes `status` emits `UserStatusChanged` alongside `UserUpdated`, and `status → disabled` runs the inbound-delegate sweep in the same transaction. This makes out-of-order IdP webhook delivery order-independent — see also § Concurrency and optimistic locking.

---

## OOO with delegation

Setting OOO with a delegate is a **two-service, ordered write** coordinated by the Delegation service. User Profile is written first — this ordering guarantees no `DelegationStarted` event without a matching availability record. Inside User Profile, `SetAvailability` runs under `LockLive` on the user (`FOR NO KEY UPDATE`, serialising with a GDPR soft-delete) and locks the delegate `FOR SHARE`, requiring it to be live and `active` — so a concurrent disable/delete of the delegate waits for this commit and its inbound-delegate sweep then sees, and clears, the new pointer.

> Source: [`docs/architecture/mermaid/ooo-delegate-flow.mmd`](docs/architecture/mermaid/ooo-delegate-flow.mmd)

```mermaid
sequenceDiagram
    participant User
    participant DEL as Delegation Service
    participant UPAvail as PUT /internal/users/:id/availability
    participant AvailSVC as AvailabilityService
    participant DB as PostgreSQL
    participant OB as outbox_events
    participant Cache as Valkey

    User ->>+ DEL: POST /delegations<br/>{delegate_user_id, ooo_from, ooo_until}
    Note over DEL: pre-flight: load delegate user<br/>verify active + same tenant

    alt delegate invalid (not found / inactive / wrong tenant)
        DEL -->> User: 422 invalid_delegate
    else delegate valid

        DEL ->>+ UPAvail: PUT /api/v1/internal/users/:id/availability<br/>{status:ooo, ooo_from, ooo_until, delegate_user_id, ...}<br/>x-tenant-roles: iam-system
        Note over UPAvail: validate OOO window (until>from, max 180 days)

        UPAvail ->>+ AvailSVC: SetAvailability(ctx, tenantID, userID, input)
        Note over AvailSVC: target must exist and not be soft-deleted (404)<br/>status=ooo needs BOTH ooo_from and ooo_until — a half window is rejected (422 invalid_ooo_window)<br/>non-ooo status + window already started → window cleared · future window kept (must be complete)<br/>delegate_user_id = self → 422 invalid_delegate

        AvailSVC ->>+ DB: RunInTx{
        AvailSVC ->> DB: LockLive(user, FOR NO KEY UPDATE) — serialises with a concurrent soft-delete
        AvailSVC ->> DB: LockLive(delegate, FOR SHARE) — must be live AND active

        alt delegate missing / soft-deleted / not active
            DB -->> AvailSVC: status ≠ active
            AvailSVC -->> UPAvail: ErrInvalidDelegate (tx rolled back)
            UPAvail -->> DEL: 422 invalid_delegate
            DEL -->> User: 422 (delegate no longer valid)
        else delegate active — FOR SHARE holds off its disable/delete until commit
            opt future-dated OOO (ooo_from > now) — scheduleFutureOOO
                Note over AvailSVC,DB: not in an active absence → stored, status kept (activation sweep flips it at ooo_from)<br/>active absence + new window starts ≤ its end → EXTENDS it (keeps current start, later end)<br/>active absence + separate later window → 409 ooo_window_conflict
            end
            AvailSVC ->> DB: UPSERT user_availability (status, ooo_from, ooo_until, delegate_user_id, ...)
            AvailSVC ->> OB: INSERT outbox_events(UserAvailabilityChanged) — EnqueueOrdered user/{tenant}/{user}
            DB -->>- AvailSVC: committed — atomic, if either fails both roll back

            AvailSVC ->>+ Cache: Invalidate(up:user:{tenant}:{user}, up:llmctx:{tenant}:{user}) — 60 s tombstones
            Cache -->>- AvailSVC: ok

            AvailSVC -->>- UPAvail: *domain.Availability
            UPAvail -->>- DEL: 200 AvailabilityResponse

            Note over DEL: ONLY commits delegation row AFTER User Profile succeeds<br/>guarantees no DelegationStarted without matching availability record

            DEL ->>+ DB: RunInTx{<br/>  INSERT delegations(...)<br/>  INSERT outbox_events(DelegationStarted)<br/>}
            DB -->>- DEL: committed

            DEL -->>- User: 201 DelegationResponse
        end
    end

    Note over AvailSVC,DB: runOOOSweep (sysPool, OOO_SWEEP_INTERVAL_SECONDS): ActivatePendingOOO then SweepExpiredOOO<br/>activation: ooo_from reached → status=ooo · ooo_until already passed OR missing (legacy half window)<br/>→ scheduling fields cleared instead (status=ooo without ooo_until would violate chk_ooo_window)

    participant ProvSVC as ProvisioningService
    Note over ProvSVC,DB: Inbound-delegate sweep (LLD §8.7 J1) — TRANSACTIONAL<br/>runs on user soft-delete AND on status→disabled<br/>ProvisioningService owns the sweep — AvailabilityRepo.ClearInboundDelegates is called inside RunInTx

    ProvSVC ->>+ DB: RunInTx{
    Note over DB: The users UPDATE, delegate-pointer clear,<br/>and per-delegator UserAvailabilityChanged events<br/>all commit atomically. A crash mid-sweep is impossible.
    ProvSVC ->> DB: UPDATE users SET status=deleted (SoftDelete, under LockLive — + PII scrub) / disabled (PatchIdentity, CAS)<br/>+ UserDeleted or UserUpdated, plus UserStatusChanged
    ProvSVC ->> DB: sweepInboundDelegatesTx:<br/>UPDATE user_availability<br/>SET delegate_user_id = NULL<br/>WHERE tenant_id = $1 AND delegate_user_id = $target<br/>RETURNING user_id → affected[]
    loop for each delegator uid in affected[]
        ProvSVC ->> OB: INSERT outbox_events(UserAvailabilityChanged for uid)<br/>via port.EventPublisherFromContext(txCtx)
    end
    DB -->>- ProvSVC: committed

    Note over ProvSVC,Cache: Post-commit only: cache invalidation<br/>(pre-commit invalidation would race with concurrent reads and cache stale data)
    loop for each delegator uid in affected[]
        ProvSVC ->>+ Cache: Invalidate(up:user:{tenant}:{uid}, up:llmctx:{tenant}:{uid}) — tombstones
        Cache -->>- ProvSVC: ok (best-effort, TTL heals on failure)
    end
    Note over ProvSVC,Cache: Guarantees no dangling delegate_user_id after a user goes inactive/deleted<br/>(a concurrent SetAvailability naming the target held FOR SHARE, so the sweep sees its pointer)
```

**Scheduling rules.** The availability row holds one window. `status=ooo` requires both `ooo_from` and `ooo_until` (a half window is rejected, `422 invalid_ooo_window`; ≤ 180 days). A future-dated window (`ooo_from > now`) is stored without activating; `runOOOSweep` (`OOO_SWEEP_INTERVAL_SECONDS`, default 60) activates it when `ooo_from` is reached. While an absence is in progress, a new window that starts no later than the current one ends **extends** it (current start, later end); a separate later window is rejected with `409 ooo_window_conflict` until the current absence is over. A non-`ooo` status with a window that has already started clears that window (a future window is kept, and must be complete). The activation sweep clears — instead of activating — a window whose `ooo_until` already passed or is missing (a legacy half window would violate `chk_ooo_window` on every tick and back the sweep off for every tenant).

### Inbound-delegate sweep

When a user is soft-deleted **or** transitions to `status = disabled`, they must no longer serve as anyone else's delegate. The provisioning service runs a sweep in the same transaction:

```sql
UPDATE user_availability
   SET delegate_user_id = NULL
 WHERE tenant_id = $1 AND delegate_user_id = $2
RETURNING user_id;
```

For each returned `user_id` (the delegator whose delegate just went away) the service emits a `UserAvailabilityChanged` event via the outbox and, after commit, tombstones the delegator's `up:user:{tenant}:{delegator}` and `up:llmctx:{tenant}:{delegator}` keys. This guarantees dashboards and downstream authZ never observe a dangling `delegate_user_id` pointing at an inactive or deleted user, and it converges without requiring the Delegation service to reconcile.

---

## Signature flow

Signature upload uses a three-phase flow: the client uploads directly to S3 (no proxying through this service), and the service performs server-side SHA-256 verification before persisting the object key. Upload is owner-only. The object key is fixed per user (`domain.SignatureObjectKey` = `{tenant}/{user}/signature`), presigned URLs live `S3_PRESIGN_EXPIRY_SECONDS` (30–900, default 300 — anything else panics at startup), and the presign response's `expires_in` reports that real lifetime. A new upload is refused with `409 signature_erasure_pending` while the previous signature still awaits erasure (presign and confirm both check), since the reconciler would erase the new object together with the old one.

> Source: [`docs/architecture/mermaid/signature-flow.mmd`](docs/architecture/mermaid/signature-flow.mmd)

```mermaid
sequenceDiagram
    participant Client
    participant Presign as POST /users/:id/signature
    participant S3Store as s3.ObjectStore
    participant S3 as AWS S3
    participant Confirm as PUT /users/:id/signature
    participant VAL as service/validator.go
    participant SVC as UserService
    participant DB as PostgreSQL
    participant Cache as Valkey
    participant Approver as Approver Workflow Service

    Note over Client,S3: Phase 1 — Request presigned upload URL

    Client ->>+ Presign: POST /api/v1/users/:id/signature<br/>{content_type: "image/png", byte_size}
    Note over Presign: authZ: owner only (403 otherwise)<br/>rate limit: 10 req / 60 s per caller<br/>(Valkey fixed-window counter — RateLimitIncr, key up:rl:sig:{tenant}:{user})<br/>Valkey down → per-replica in-process counter (limit still holds, per replica)<br/>CheckSignatureWritable — 409 signature_erasure_pending while the previous signature awaits erasure

    Presign ->>+ S3Store: PresignPut(ctx, tenantID, userID, contentType, byteSize)
    Note over S3Store: key = domain.SignatureObjectKey = {tenantID}/{userID}/signature<br/>Content-Type + ContentLength signed in · SSE-KMS<br/>expiry = S3_PRESIGN_EXPIRY_SECONDS (30–900, default 300, out of range → startup panic)

    S3Store ->>+ S3: CreatePresignedPutObjectRequest
    S3 -->>- S3Store: presigned URL

    S3Store -->>- Presign: {URL, ObjectKey, ExpiresIn}
    Presign -->>- Client: 200 {upload_url, object_key, expires_in} — the URL's real lifetime in seconds

    Note over Client,S3: Phase 2 — Client uploads directly to S3 (no proxy)
    Client ->>+ S3: HTTP PUT {upload_url}<br/>Content-Type: image/png<br/>body: image bytes
    S3 -->>- Client: 200 OK (ETag, x-amz-checksum-sha256)

    Note over Client,DB: Phase 3 — Confirm upload and store key

    Note over Client,Confirm: Request field name is `sha256` (LLD §5.4 #11 rename),<br/>DB column + response field stay as `signature_image_hash`.
    Client ->>+ Confirm: PUT /api/v1/users/:id/signature<br/>{object_key, sha256, expected_version?}

    Confirm ->>+ VAL: ValidateSignatureHash("sha256", hash)
    Note over VAL: must be 64 lowercase hex chars (SHA-256)
    VAL -->>- Confirm: nil or []FieldError

    Confirm ->>+ VAL: ValidateSignatureKey("object_key", key, tenantID, userID)
    Note over VAL: must equal "{tenantID}/{userID}/signature" (the presign-issued key)
    VAL -->>- Confirm: nil or []FieldError

    alt validation fails
        Confirm -->> Client: 422 application/problem+json {type, title, status:422, errorCode:VALIDATION_FAILED, validationErrors:[{field,message}]}
    else validation passes

        Confirm ->>+ S3Store: ComputeHash(ctx, object_key)
        Note over S3Store: fetches object from S3, streams SHA-256 (1 MB cap → 413)<br/>also returns the S3 versionId the upload created
        S3Store ->>+ S3: GetObject(object_key)
        S3 -->>- S3Store: object bytes + versionId
        S3Store -->>- Confirm: serverHash, versionID

        alt serverHash != client hash
            Confirm -->> Client: 422 hash_mismatch<br/>"SHA-256 hash does not match uploaded object"
        else hashes match

            Confirm ->>+ SVC: GetUserForSignatureUpdate(ctx, tenantID, userID, objectKey, hash, versionID)
            Note over SVC: 409 signature_erasure_pending while the previous signature awaits erasure<br/>(presign checks the same) · CAS on record_version, re-read + retry on conflict
            SVC ->>+ DB: UPDATE users SET signature_key=?, signature_image_hash=?, signature_version_id=? WHERE record_version=?
            DB -->>- SVC: updated
            SVC ->>+ Cache: Invalidate(up:user:{tenant}:{user}, up:sig:{tenant}:{user}) — 60 s tombstones
            Cache -->>- SVC: ok
            SVC -->>- Confirm: *domain.User

            Confirm -->>- Client: 201 (first signature) / 200 (replaced) {user_id, signature_key, signature_image_hash, updated_at}
        end
    end

    Note over Approver,S3: Phase 4 — Approver service retrieves signature
    Approver ->>+ S3Store: GET /internal/users/:id/signature
    Note over S3Store: GetSignatureRef — up:sig:{tenant}:{user} read-through (Fill = SET NX on miss)<br/>key masked while signature_erasure_pending · 404 signature_not_found if none
    S3Store ->>+ S3: PresignGet(objectKey, versionID) — pinned to the confirmed version, S3_PRESIGN_EXPIRY_SECONDS
    S3 -->>- S3Store: presigned GET URL
    S3Store -->>- Approver: 200 {user_id, signature_url, signature_image_hash, updated_at}

    Note over Approver: verify hash client-side if tamper detection required<br/>fetch fresh URL per render — do not cache presigned URL

    Note over Client,S3: Phase 5 — GDPR erasure (two-stage, reconciler-driven)

    Client ->>+ SVC: DELETE /internal/users/:id  (or SoftDelete via provisioning)
    SVC ->>+ DB: RunInTx{ LockLive · UPDATE users SET status='deleted', signature_erasure_pending=(signature_key IS NOT NULL) · INSERT outbox_events(UserDeleted, UserStatusChanged) · sweepInboundDelegatesTx }
    Note over DB: Stage 1 — synchronous soft-delete only flips the pending flag.<br/>BEFORE UPDATE trigger track_signature_erasure stamps signature_erasure_requested_at<br/>(cleared with the flag). No best-effort S3 delete inline (eliminates the previous race).<br/>Returns 200 OK per LLD §8.8.17 (was 204).
    DB -->>- SVC: committed
    SVC -->>- Client: 200 OK

    Note over S3Store,S3: Stage 2 — asynchronous reconciler (cmd/reconciler/ CronJob, every 5 min).<br/>Uses sysPool (SYSTEM_DATABASE_URL — startup check: BYPASSRLS + UPDATE on users) for cross-tenant enumeration.<br/>Own ServiceAccount + IRSA role (reconciler-policy.json: S3 version list/delete only) + own NetworkPolicy (no ingress).
    S3Store ->>+ DB: sysPool: SELECT tenant_id, id, signature_key FROM users WHERE signature_erasure_pending<br/>ORDER BY random() LIMIT batchSize — a row that keeps failing cannot starve the rest
    DB -->>- S3Store: pending rows
    loop for each pending row
        S3Store ->>+ S3: ListObjectVersions(objectKey) — paginated, PRIMARY bucket
        S3 -->>- S3Store: versions + delete markers
        S3Store ->>+ S3: DeleteObjects(batch) — up to 1000 keys per call
        S3 -->>- S3Store: deleted

        alt S3_REPLICA_BUCKET is set (LLD §8.7 K2 — CRR erasure)
            S3Store ->>+ S3: ListObjectVersions(objectKey) — REPLICA bucket
            S3 -->>- S3Store: versions
            S3Store ->>+ S3: DeleteObjects(batch) — REPLICA
            S3 -->>- S3Store: deleted
            Note over S3Store: replica failure wrapped with "replica bucket %q:" prefix →<br/>error_reason=delete_replica label on iam_user_profile_signature_erasure_failed_total
        end

        alt all versions removed (both buckets)
            S3Store ->>+ DB: sysPool: UPDATE users SET signature_erasure_pending=false<br/>WHERE id=? AND signature_erasure_pending AND signature_key = erased key
            DB -->>- S3Store: cleared
        else S3 or DB failure
            Note over S3Store: leave flag set for retry · iam_user_profile_signature_erasure_failed_total{error_reason=list_error|delete_primary|delete_replica|clear_flag}++
        end
    end
    Note over S3Store: iam_user_profile_signature_erasure_pending gauge tracks backlog depth<br/>iam_user_profile_signature_erasure_pending_stale counts rows whose signature_erasure_requested_at is > 15 min old (stuck reconciler)<br/>Both gauges populated by runSignatureErasurePendingExporter in the long-running server (5-min tick)<br/>The CronJob is never scraped: at the end of each run it pushes its metrics<br/>(incl. the failure counter) to PROMETHEUS_PUSHGATEWAY_URL (cronjob=signature-erasure)
```

### GDPR erasure — two-stage reconciler pattern

Signature deletion is split across two commits to guarantee crash-safe, at-least-once erasure of every S3 object version:

**Stage 1 — synchronous soft-delete (`ProvisioningService.SoftDelete`):** the delete transaction flips `users.signature_erasure_pending = true` (durable marker) alongside the status change and the `UserDeleted` + `UserStatusChanged` events; the `track_signature_erasure` BEFORE UPDATE trigger stamps `signature_erasure_requested_at` when the flag flips (on every path that sets it) and clears it with the flag — that column, not `updated_at`, is what the stale gauge measures. **No best-effort S3 delete is performed inline** — this eliminates the previous race where a failing S3 call left dangling versions.

**Stage 2 — asynchronous reconciler (`cmd/reconciler/`, CronJob every 5 min):** walks the pending set in random order (`ORDER BY random() LIMIT batchSize`, so rows whose erasure keeps failing cannot fill every batch and starve the rest), and for each row calls `ObjectStore.DeleteAllVersions(objectKey)` — which pages `ListObjectVersions` and issues `DeleteObjects` in batches until no versions or delete markers remain. On success, `signature_erasure_pending` is cleared. Failures leave the flag set for retry on the next run and increment `iam_user_profile_signature_erasure_failed_total` (the CronJob pushes it to `PROMETHEUS_PUSHGATEWAY_URL` at the end of the run — the pod is never scraped); the pending gauge `iam_user_profile_signature_erasure_pending` tracks backlog depth. The reconciler checks at startup that its `sysPool` role bypasses RLS **and** can `UPDATE users` (a read-only role would never clear a flag), and runs under its own ServiceAccount/IRSA role (`deploy/iam/reconciler-policy.json`: S3 version list/delete only) and its own NetworkPolicy (no ingress); its pods carry `reconcilerSelectorLabels`, not the Deployment's, so they stay out of the server's PDB, HPA and topology spread.

---

## Cache strategy

All reads go through Valkey first. Write paths invalidate after commit (`Cache.Invalidate`) by overwriting each key with a short-lived **tombstone** (60 s), and read-through back-fills use `Fill` (`SET NX`). Without the tombstone, a read that loaded a row *before* a write committed could back-fill its stale snapshot *after* the write's invalidation — and serve, for example, a GDPR-erased profile for a full TTL. Reads treat a tombstone as a miss; the cost is that a just-written key is served from Postgres for up to 60 s. Where a read builds a richer projection than the one cached (GetUser/GetAvailability over the batch path's availability-less entry) it uses `Refresh` — replace unless tombstoned — since `Fill` would never upgrade it. `POST /users:batch` reads every key with one `MGET`; an `MGET` error treats every key as a miss and reads all of them from Postgres (rather than reporting every user missing). Short TTLs with jitter prevent thundering-herd cache stampedes.

> Source: [`docs/architecture/mermaid/cache-strategy.mmd`](docs/architecture/mermaid/cache-strategy.mmd)

```mermaid
flowchart TD
    subgraph keys["Cache Key Namespace  (Valkey)"]
        k1["up:user:{tenant}:{user}\n→ Profile + Availability JSON\nTTL: 300s ± 30s jitter"]
        k2["up:llmctx:{tenant}:{user}\n→ LLM context projection\nTTL: 300s ± 30s jitter"]
        k3["up:llmprefs:{tenant}:{user}\n→ LLMPreferences JSON\nTTL: 300s ± 30s jitter"]
        k4["up:notif:{tenant}:{user}\n→ NotificationPreference array\nTTL: 300s ± 30s jitter"]
        k5["up:sig:{tenant}:{user}\n→ SignatureRef (key, hash, version_id)\nread-through for GET /internal/users/:id/signature\nonly populated refs cached · tombstoned on signature write / delete"]
    end

    subgraph read["Read Path"]
        R1([GET /users/:id or batch]) --> R2{Cache hit?}
        R2 -- yes --> R3[Decode JSON → domain entity\nReturn immediately]
        R2 -- no  --> R4[SELECT FROM users JOIN availability\nRLS enforces tenant isolation]
        R4           --> R5["Back-fill with jitter — Fill = SET NX\nskipped if a tombstone or newer entry exists\nGetUser / GetAvailability use Refresh instead:\nreplace unless tombstoned — upgrades the batch\npath's availability-less entry\nTTL varies ±30s to prevent stampede"]
        R5           --> R6[Return entity]
    end

    subgraph batch["Batch Read  — POST /users:batch  (LLD §5.4(2) Google colon-verb path)\n(rate-limited 20 req/s · burst 5 per caller · response preserves request order)"]
        B1([MGET all N cache keys\nsingle round-trip\ntombstones read as misses\nMGET error → every key a miss → all from DB]) --> B2{Any misses?}
        B2 -- no misses --> B3[Return all from cache]
        B2 -- has misses --> B4[SELECT WHERE id = ANY misses\nsingle query, RLS scoped]
        B4 --> B5["Back-fill misses individually — Fill (SET NX)\nReturn hits + DB rows in request order"]
    end

    subgraph write["Write / Invalidation Path"]
        W1([PATCH/PUT mutation]) --> W2[RunInTx\nUPDATE business row\nINSERT outbox_events]
        W2 --> W3{Committed?}
        W3 -- no → rollback --> W4[No cache operation\ntransaction error returned]
        W3 -- yes --> W5["Invalidate — SET a tombstone on each affected key, 60s TTL\nblocks an in-flight read's stale back-fill\n(best-effort — failure logged, not fatal)"]
        W5 --> W6[Return updated entity\nNext read re-populates cache]
    end

    subgraph sweep["Delegate Sweep Invalidation\n(soft-delete OR status→disabled) — LLD §8.7 J1"]
        D1([target user becomes inactive]) --> D2["RunInTx starts:<br/>UPDATE users SET status=deleted/disabled<br/>sweepInboundDelegatesTx →<br/>UPDATE user_availability SET delegate_user_id=NULL<br/>WHERE tenant_id=X AND delegate_user_id=target<br/>RETURNING user_id → affected[]"]
        D2 --> D3["emit UserAvailabilityChanged per uid in affected[]<br/>via tx-bound publisher (port.EventPublisherFromContext(txCtx))"]
        D3 --> D3a["TX COMMITS — all writes + events atomic"]
        D3a --> D4["POST-COMMIT ONLY:<br/>tombstone up:user:{tenant}:{delegator}, up:llmctx:{tenant}:{delegator}<br/>per affected delegator<br/>(pre-commit DEL would race with concurrent reads<br/>and re-populate stale data)"]
    end

    subgraph ttl["TTL Self-Healing"]
        T1[Cache unavailable or tombstone write fails] --> T2[Stale entry expires\nat TTL boundary]
        T2 --> T3[Next read fetches from DB\nand re-populates cache]
    end

    note1["Jitter ±30s prevents thundering herd\nwhen many keys expire simultaneously\n(e.g. after a deployment restart)"]
```

**Key invariants:**
- Tenant is part of every cache key — no cross-tenant data accessible via cache
- Cache unavailability degrades latency, not correctness — all reads fall back to DB
- Jitter (±30 s) prevents cache stampede on deployment restarts
- A back-fill never overwrites an invalidation: `Invalidate` writes a 60 s tombstone, `Fill` is `SET NX`, and `Refresh` (replace unless tombstoned) is atomic with the tombstone check
- `up:sig:{tenant}:{user}` is a real read-through key for `GET /internal/users/:id/signature` (`GetSignatureRef`; only populated refs are cached, the key is masked while erasure is pending)

**Fan-out invalidation — inbound-delegate sweep.** When a user is soft-deleted or transitions to `status = disabled`, the delegate sweep clears `user_availability.delegate_user_id = NULL` for every delegator that pointed at them, and tombstones `up:user:{tenant}:{delegator}` and `up:llmctx:{tenant}:{delegator}` per affected `user_id` returned by the `RETURNING` clause. This is the only cache-invalidation path in the codebase that mutates keys for users other than the request target — every other write path invalidates only the target user's own keys.

---

## Event and outbox flow

Events are published via a **transactional outbox** — the event row is written in the same database transaction as the business row, eliminating dual-write risk. An in-process goroutine polls the outbox and publishes to SNS with at-least-once delivery.

> Source: [`docs/architecture/mermaid/event-outbox-flow.mmd`](docs/architecture/mermaid/event-outbox-flow.mmd)

```mermaid
sequenceDiagram
    participant SVC as core/service
    participant TX as pgcommon.RunInTx
    participant DB as PostgreSQL (business table)
    participant OB as outbox_events table
    participant Validator as eventbus.ValidatingCodec (aka SchemaValidator)
    participant Runner as OutboxRunner (goroutine)
    participant Codec as GlueCodec (prod) · NoopCodec (dev) — events.Codec via events.WithCodec
    participant SNS as AWS SNS  iam.user.events
    participant SQS as AWS SQS (subscriber)
    participant Consumer as Downstream Consumer
    participant InQ as SQS inbound queue (tenant-lifecycle / delegation-ended)
    participant Own as this service's consumer (inbox.Handler)
    participant DLQ as inbound queue DLQ

    Note over SVC,OB: Phase 1 — Atomic write + event enqueue (same transaction)

    SVC ->>+ TX: RunInTx(ctx, func(txCtx))
    TX ->>+ DB: UPDATE / INSERT business row
    DB -->>- TX: row affected

    TX ->>+ SVC: pub.EnqueueCtx(txCtx, domainEvent)
    SVC ->> Validator: codec.Encode(ctx, event.Type, jsonPayload)
    Note over Validator: Publisher calls Encode for its validation side effect only — returned bytes are discarded — inner codec is always NoopCodec here.<br/>Validates jsonPayload against the event's registered JSON Schema (draft-07) BEFORE the outbox INSERT — fail-closed:<br/>an invalid payload or unregistered event type returns an error here<br/>and nothing is written to the outbox (whole TX rolls back).<br/>No wire-format encoding happens here — the outbox always stores plain JSON<br/>(the *original* payload is marshaled into the envelope, not Encode's return value).
    alt schema validation fails
        Validator -->> SVC: error
        SVC -->>- TX: error
        TX ->> DB: ROLLBACK (business row change discarded too)
    else validation passes
        Validator -->> SVC: nil
        SVC ->>+ OB: outbox.EnqueueOrdered(key user/{tenant}/{user}) — INSERT outbox_events(<br/>  id           UUID v7,<br/>  event_type   VARCHAR,<br/>  payload      JSONB  — plain JSON envelope + metadata,<br/>  tenant_id    UUID,<br/>  trace_id     TEXT,<br/>  created_at   TIMESTAMPTZ  NOW(),<br/>  scheduled_at TIMESTAMPTZ  NOW()<br/>)
        OB -->>- SVC: inserted

        TX ->>+ DB: COMMIT
        DB -->>- TX: committed — both rows durable
        TX -->>- SVC: nil
    end

    Note over Runner,Consumer: Phase 2 — Outbox polling and SNS publish (at-least-once)

    loop every 500ms (OUTBOX_POLL_INTERVAL)
        Runner ->>+ OB: SELECT * FROM outbox_events<br/>WHERE published_at IS NULL<br/>ORDER BY created_at<br/>LIMIT 50 FOR UPDATE SKIP LOCKED
        OB -->>- Runner: unpublished events batch

        alt batch empty
            Runner ->> Runner: sleep OUTBOX_POLL_INTERVAL
        else events to publish

            loop for each event
                Runner ->> Codec: Encode(ctx, event.Type, jsonPayload) — inside platform-events' SNS publisher, via events.WithCodec
                Note over Codec: GlueCodec: prepend 18-byte Glue header<br/>[0x03][0x00][16-byte schema version UUID (big-endian)]<br/>schemaVersionID resolved ONCE at startup by definition<br/>(glue:GetSchemaByDefinition with the embedded schema — never "latest",<br/>no refresher, no per-event Glue call).<br/>Schema names are PascalCase (UserProvisioned, UserUpdated,<br/>UserStatusChanged, UserAvailabilityChanged, UserDeleted) — the event_type string<br/>IS the Glue schema name, no translation (LLD rev 0.46).<br/>NoopCodec: pass-through (dev/test — GLUE_REGISTRY_NAME unset)<br/>Applied transiently before publish — never written back to outbox_events.
                Codec -->> Runner: (encoded bytes, schemaID)
                Runner ->>+ SNS: Publish(<br/>  TopicArn: iam.user.events,<br/>  Message: JSON envelope,<br/>  MessageAttributes: {EventType, TenantID, Source, EventID, Subject}<br/>)
                SNS -->>- Runner: MessageID

                Runner ->>+ OB: UPDATE outbox_events<br/>SET published_at = now()<br/>WHERE id = $1
                OB -->>- Runner: marked published

                alt publish fails (network / SNS unavailable)
                    Runner ->> OB: increment attempts<br/>retry up to OUTBOX_MAX_ATTEMPTS (5)
                    Note over Runner: exponential backoff with jitter<br/>after max attempts → outbox_dead_letters,<br/>platform_dlq_messages_total{operation="outbox_publish"} → IAMUserProfileOutboxStuck
                end
            end
        end
    end

    SNS ->>+ SQS: fan-out to four queues (filtered by EventType MessageAttribute)<br/>user-audit-q: all events<br/>user-authz-q: UserUpdated · UserAvailabilityChanged · UserDeleted<br/>user-wf-q: UserAvailabilityChanged · UserDeleted<br/>delegation-cascade-q: UserStatusChanged
    SQS -->>- Consumer: SQS message

    Consumer ->>+ DB: INSERT processed_events(id, consumer, processed_at)<br/>ON CONFLICT DO NOTHING
    Note over Consumer: idempotency guard — UUID v7 id is the dedup key<br/>processed_events prevents double-processing on redelivery
    DB -->>- Consumer: idempotency checked

    Consumer ->>+ SQS: DeleteMessage (ACK)
    SQS -->>- Consumer: deleted

    Note over InQ,DLQ: Phase 3 — this service's own inbound consumers (platform-events)

    InQ ->>+ Own: ReceiveMessage → events.GlueDecodeCodec strips a producer's Glue header
    alt malformed envelope / Glue decode error
        Own ->> DLQ: forwarded at once (events.WithDLQForwarding)
    else envelope id not a UUID
        Own -->> InQ: error — cannot dedup → retried, then forwarded to the DLQ
    else already in processed_events (inbox.Store.IsProcessed)
        Own -->> InQ: ack — duplicate (platform_duplicate_messages_total + iam_user_profile_processed_events_duplicates_total)
    else new event
        Own ->> Own: handler — TenantOffboarded → ScrubTenant · DelegationEnded → ClearDelegatePointer(delegate_user_id) · other types → ackUnknown
        alt never-succeeding message (bad tenant_id, invalid payload, payload tenant ≠ envelope tenant)
            Own ->> DLQ: rejectPermanent → SendToDLQ (DLQReason invalid_tenant_id / consumed_schema_violation / tenant_id_mismatch) — not recorded, redrive replays it
        else handler succeeds
            Own ->> Own: inbox.Store.MarkProcessed(id) — recorded only after success
            Own -->> InQ: DeleteMessage (ACK)
        else handler fails
            Own -->> InQ: error — redelivered, at SQS_MAX_RECEIVE_COUNT (4) forwarded to the DLQ
        end
    end
    deactivate Own
```

**Published event types:**

`tenant_id` is carried by the envelope, **not** the data. `data.tenant_id` never appears — use `envelope.tenant_id` as the authoritative tenant identifier.

| Type (`event_type` on the wire, IS the Glue schema name) | Data key fields | Key consumers |
|------|--------------------|---------------|
| `UserProvisioned` | `user_id, email, username` | Audit, AuthZ cache warmup |
| `UserUpdated` | `user_id, changed_fields[], email?` | Audit, AuthZ enrichment |
| `UserStatusChanged` | `user_id, previous_status, new_status` | Audit, Delegation Service (`new_status=disabled` cascade; `deleted` acked as a no-op) |
| `UserAvailabilityChanged` | `user_id, status, delegate_user_id?` | Workflow Service, AuthZ |
| `UserDeleted` | `user_id` | Audit, AuthZ, Workflow safety-net |

`UserStatusChanged` is never emitted alone: every status transition writes it in the same transaction as the event that carries the change — next to `UserUpdated` when `PATCH /internal/users/:id` changes `status`, and next to `UserDeleted` on soft delete (`new_status=deleted`). Enrichment of a lazy-provisioned stub emits `UserUpdated`, never a second `UserProvisioned`. The Delegation Service's `delegation-cascade-q` subscription filters on `["UserStatusChanged"]` — cutover complete (DLG-AL-GAP-003); `scripts/init-floci.sh` mirrors this filter.

**Schema name convention.** `event_type` is PascalCase on the wire, used verbatim as the Glue Schema Registry schema name — no translation layer, matching the HLD's Event Catalog (§9.4) and every sibling IAM service (`iam-delegation`'s `DelegationStarted`, `iam-realm-provisioner`'s `TenantOffboarded`, etc.). Migrated from dot-notation (`user.provisioned`, ...) while this service was still undeployed — the old `domain.GlueSchemaName(eventType)` mapping function was removed; see CHANGELOG.md and LLD rev 0.46. If a new event is added, its PascalCase constant in `internal/core/domain/events.go` is the only name to register — in `eventschema.ByEventType` (`internal/eventschema/schemas.go`) and `api/asyncapi.yaml`.

**Consumed event types:**

This service is a producer for the five events above and, separately, a **consumer** for exactly one event on a different topic (`iam.tenant.events`, owned by the Realm Provisioner — LLD §7.1). The two directions are unrelated topics/registries and are kept visually distinct: `api/asyncapi.yaml` tags every message and operation `published` or `consumed` via `components.tags`, and the `GET /asyncapi` viewer renders them as separate "Published Messages" / "Consumed Messages" sections rather than one undifferentiated list (see Developer tools below).

| Type (`EventType` SNS attribute) | Producer | Queue this service owns | Data key fields | Drives |
|------|------|------|--------------------|---------------|
| `TenantOffboarded` | Realm Provisioner | `tenant-lifecycle-user-profile-q` (DLQ `-dlq`) | `tenant_id` | Tenant-wide GDPR PII scrub (LLD §8.7a) — per-user `SoftDelete` for every active user, idempotent via `processed_events`; emits one `UserDeleted` + one `UserStatusChanged` per user plus J1 `UserAvailabilityChanged` for cleared delegators (≤ 3N events) |

Canonical schema ownership for `TenantOffboarded` sits with the Realm Provisioner's own AsyncAPI spec, not this repo — the `TenantOffboardedEnvelope`/`TenantOffboardedPayload` schemas in `api/asyncapi.yaml` are this service's consumer-side documentation and must be kept in sync with the upstream contract manually; they deliberately do not extend `EventEnvelopeBase` (whose `type` enum is scoped to this service's own published `User*` events) for that reason.

**Consumer contract — events are informational, not authorization grants**

Events describe what happened in this service at the time they were published. They are **not** an authorization mechanism and must not be treated as one.

**Per-user publish order.** Every event is enqueued with `outbox.EnqueueOrdered` under the key `user/<tenant>/<user>` (`eventbus.orderingKey`): the outbox runner publishes one user's events one at a time, in enqueue order, across replicas — so `OUTBOX_PUBLISH_CONCURRENCY` can no longer reverse an `ooo` → `available` pair for consumers that apply last-write-wins. SNS→SQS delivery is still at-least-once and unordered, which is why payloads stay self-contained snapshots.

> **Do not make irreversible access-control decisions based solely on an event payload.** Events are delivered at-least-once, may arrive out of order, and reflect a point-in-time snapshot that can be superseded by subsequent writes before the event is consumed. A consumer that revokes a user's access or grants a privilege purely on the basis of an event — without re-reading authoritative state — is vulnerable to race conditions and replay attacks.

Concrete guidance for common event types:

| Event | Safe consumer pattern | Anti-pattern |
|-------|----------------------|--------------|
| `UserDeleted` | Flag user as pending-deletion in local cache; re-verify deletion status via `GET /internal/users/:id` before revoking hard access | Hard-delete the user's local record and ACL entries on receipt |
| `UserAvailabilityChanged` | Update a soft availability hint in local cache; re-read availability for SLA-critical routing decisions | Gate a workflow approval step on `delegate_user_id` from the event without re-verifying the current delegation in User Profile |
| `UserUpdated` | Invalidate enrichment cache for changed fields; re-fetch from User Profile before using the updated value in a decision | Promote `changed_fields` values directly into an access-control policy without re-reading the authoritative record |
| `UserProvisioned` | Warm an identity cache entry; do not bootstrap permissions from event data alone | Create role assignments or grants from `email` / `username` in the event data |

The event outbox guarantees **delivery** (at-least-once). Consumers own the responsibility of **verifying current state** before acting on event data in any decision-critical path.

---

## Observability stack

Two observability concerns run per request: Prometheus metrics (synchronous, in-process) and OpenTelemetry spans (async, OTLP export). Structured logs are written after each response. All three include `trace_id` and `request_id` for cross-signal correlation.

> Source: [`docs/architecture/mermaid/observability-stack.mmd`](docs/architecture/mermaid/observability-stack.mmd)

```mermaid
graph LR
    subgraph request["Per-request (gincommon ObservabilityMiddlewares + GUC bridge)"]
        panic["PanicRecovery\n· defer recover()\n· log panic + stack\n· record OTel error on span\n· emit platform_http_panics_total\n· return 500 JSON"]
        reqid["RequestID\n· read x-request-id or generate UUID\n· store in Gin context\n· echo X-Request-ID header"]
        trace["Tracing (OTel)\n· extract W3C traceparent\n· start HTTP server span\n· set attributes: method, route, status\n· echo X-Trace-ID header"]
        metrics["Metrics\n· increment platform_http_active_requests\n· defer: duration, sizes, status class\n· log WARN on 429"]
        logging["Logging\n· defer: structured http_request log\n· sanitize header values\n  (control chars stripped, ≤256 bytes)"]
        guc["GUCBridgeMiddleware\n· set pgcommon.GUCSet{UserID,TenantID,Roles}\n· pgx injects GUC on every transaction\n· enables PostgreSQL RLS enforcement"]
    end

    subgraph prom["Prometheus metrics  →  gincommon.MetricsHandler() on METRICS_PORT 9090\nevery series: {domain=iam, service=iam-user-profile, environment}"]
        p1["platform-gincommon\nplatform_http_requests_total · platform_http_request_duration_seconds\n{method, route, status_class, error_class}\nplatform_http_active_requests · platform_http_panics_total\nplatform_build_info{version} · platform_library_info"]
        pe["platform-events\nplatform_messages_received/processed/failed_total{queue,…}\nplatform_dlq_messages_total{operation,event_type,reason}\nplatform_duplicate_messages_total (inbox) · platform_outbox_*\nplatform_dependency_request_seconds (sns · sqs · codec)\nplatform_queue_depth · platform_dlq_depth"]
        pg["platform-pgcommon\nplatform_db_* {pool=default | system}\nslow queries · pool acquire · connections"]
        p11["Tier 2 · iam_rls_violations_total{violation_type}\nclaimed from rls_violation_log (exported_at, once per row\nacross replicas) by runRLSViolationExporter (every 1m) via AddRLSViolations\ncross_tenant_access · missing_or_invalid_guc\nmissing_primary_email · other"]
        p7["Tier 3 · iam_user_profile_stale_idp_sync_skipped_total\nPATCH /internal/users no-ops where\nevent_time <= last_idp_sync_at"]
        p8["Tier 3 · iam_user_profile_provisional_users_stale\ngauge — provisional=true rows\nolder than freshness threshold"]
        p9["Tier 3 · iam_user_profile_signature_erasure_pending\ngauge — signature_erasure_pending=true"]
        p9a["Tier 3 · iam_user_profile_signature_erasure_pending_stale\ngauge — signature_erasure_requested_at > 15 min ago\n(trigger-stamped when the flag flips; stuck-reconciler signal, LLD §11.2 K2)"]
        p10["Tier 3 · iam_user_profile_signature_erasure_failed_total\n{error_reason}: list_error, delete_primary,\ndelete_replica, clear_flag"]
        pdup["Tier 3 · iam_user_profile_processed_events_duplicates_total{consumer}\n(authoritative until platform_duplicate_messages_total is ratified)\n· unknown_event_acknowledged_total{consumer,event_type}\n· users_provisioned/deleted · availability_changes · signatures_*"]
    end

    subgraph scrape["Collection"]
        sm["ServiceMonitor (honorLabels: true)\nscrapes the server pods —\nthe app's service label wins over the operator's"]
        pgw["Prometheus Pushgateway\nPROMETHEUS_PUSHGATEWAY_URL\njob=iam-user-profile-reconciler · cronjob=signature-erasure"]
        alerts["PrometheusRule / app-alerts.yml\n18 rules, each with a runbook annotation\n→ docs/observability/runbooks.md\nSignatureErasureFailing: max_over_time(failed_total[15m]) > 0\n(per-run pushed counts, not a growing total)"]
    end

    subgraph otel["OpenTelemetry Traces (gincommon.InitTracingWithConfig)"]
        ot1["OTel HTTP span\n· service.name = APP_NAME (iam-user-profile)\n· attributes: http.method, http.route,\n  http.status_code, user_id, tenant_id\n· span error recorded on panic"]
        otdb["db.query spans\ngincommon.NewSpanTracer on both pools"]
        ot2["OTLP/gRPC export\n→ OTel Collector → Tempo\n(OTEL_EXPORTER_OTLP_ENDPOINT=none: export off,\ntrace IDs kept — local default)"]
    end

    subgraph logs["Structured Logs  (gincommon Zap → Loki)"]
        l1["http_request log\n· level: Info (2xx) / Warn (4xx,429) / Error (5xx)\n· fields: method, route, status, duration_ms,\n  request_id, trace_id, user_id, tenant_id"]
        l2["input_validation_failed log\n· level: Warn\n· fields: field, code, user_id, tenant_id, trace_id\n· NO PII values logged"]
        l3["panic recovered log\n· level: Error\n· fields: error, stack, route, trace_id, duration_ms"]
        l4["outbox / consumer logs\n· published / failed events · DLQ forwards\n· slow queries > PG_SLOW_QUERY_THRESHOLD (200ms)"]
    end

    metrics --> p1
    panic   --> p1

    subgraph bg["Background goroutines (cmd/server/main.go)"]
        rlsx["runRLSViolationExporter\n· sysPool claim of unexported rls_violation_log rows every 1m\n(UPDATE … exported_at, SKIP LOCKED — exactly once across replicas)"]
        provx["runProvisionalStaleExporter\n· sysPool COUNT users WHERE provisional AND created_at < now()-15min\n· every 5m"]
        sigx["runSignatureErasurePendingExporter\n· sysPool COUNT on signature_erasure_pending\n(+ signature_erasure_requested_at > 15 min → stale)\n· every 5m"]
        consumers["SQS consumers (platform-events)\n· inbox.Handler dedup · WithDLQForwarding"]
    end

    subgraph cron["cmd/reconciler (CronJob, every 5m — never scraped)"]
        reconciler["· startup check: sysPool role BYPASSRLS + UPDATE\n· sysPool ListSignatureErasurePending (ORDER BY random())\n· DeleteAllVersions on PRIMARY + REPLICA buckets\n· ClearSignatureErasurePending on both-buckets success\n· classifies failures via error_reason label\n· pushMetrics at the end of the run"]
    end

    rlsx --> p11
    provx --> p8
    sigx --> p9
    sigx --> p9a
    consumers --> pe
    consumers --> pdup
    reconciler --> p10
    reconciler --> pgw
    prom --> sm
    sm --> alerts
    pgw --> alerts
    trace   --> ot1
    panic   --> ot1
    ot1     --> ot2
    otdb    --> ot2
    logging --> l1
    logging --> l2
    panic   --> l3
```

**Validation log invariant:** `input_validation_failed` log entries contain only `field` and `code` — never the submitted value. This prevents PII (phone numbers, email addresses, display names) from appearing in log aggregators.

**Business metrics — Enterprise Platform Observability Standard (see `internal/adapter/outbound/metrics/business.go`):**

All metrics carry the `{domain, service, environment}` const labels (`domain="iam"`), injected by platform-gincommon's constructors: Tier 1/2 from the Platform Observability Registry (`gincommon.NewSharedCounterVec`), Tier 3 via `gincommon.NewCounterVec`/`NewGauge` (which enforce the `iam_user_profile_` prefix). The build version is only on `platform_build_info{version}`. The `/metrics` endpoint is served by `gincommon.MetricsHandler()`.

**Tier 1 — `platform_*` (cross-domain), recorded by platform-events, not by this service:**
- `platform_messages_received_total{queue}`, `platform_messages_processed_total{queue, event_type}`, `platform_messages_failed_total{queue, event_type, reason}` — per message by platform-events' SQS consumer. `queue` is the SQS queue name (`tenant-lifecycle-user-profile-q`, `delegation-ended-user-profile-q`); `reason` ∈ `handler_error`, `handler_panic`, `malformed`, `decode_error`, `dead_letter_error`.
- `platform_duplicate_messages_total{queue, event_type}` — redelivery skipped by the inbox ledger (Proposed). The Tier 3 `iam_user_profile_processed_events_duplicates_total{consumer}` stays authoritative until ratification.

**Tier 2 — `iam_*` (domain-shared):**
- `iam_rls_violations_total{violation_type}` — claimed from `rls_violation_log` every minute by `runRLSViolationExporter` (each row stamped `exported_at` by exactly one replica, so `sum()` over pods is the true count), recorded through `metrics.AddRLSViolations` (types outside `cross_tenant_access`/`missing_or_invalid_guc`/`missing_primary_email`/`other` → `other`).

**Tier 3 — `iam_user_profile_*` (service-specific):**
- `iam_user_profile_stale_idp_sync_skipped_total` — `PatchIdentity` skipped because `event_time <= last_idp_sync_at`.
- `iam_user_profile_provisional_users_stale` — gauge of `provisional=true` rows past freshness threshold.
- `iam_user_profile_signature_erasure_pending` — gauge of rows with `signature_erasure_pending=true`. Populated by `runSignatureErasurePendingExporter` (sysPool) and the reconciler.
- `iam_user_profile_signature_erasure_pending_stale` — gauge of rows whose `signature_erasure_requested_at` (trigger-stamped when the flag flips) is older than the 15-min SLA. Non-zero is a stuck-reconciler signal.
- `iam_user_profile_signature_erasure_failed_total{error_reason}` — reconciler failures by `error_reason ∈ {list_error, delete_primary, delete_replica, clear_flag}`.

**Alert rules** — 18, identical in `deploy/monitoring/app-alerts.yml` and `deploy/helm/templates/prometheusrule.yaml`, each with a `runbook` annotation pointing at [`docs/observability/runbooks.md`](docs/observability/runbooks.md) (availability, HTTP errors/latency, outbox dead-letters, provisioning spike, signature-erasure compliance, IdP sync, provisional users, RLS, inbound consumer). Notably:
- `IAMUserProfileConsumerHandlerFailing` — `rate(platform_messages_failed_total[5m]) > 0` for 5 min (warning); `IAMUserProfileConsumerNotProcessing` — received but none processed for 10 min (critical); both on platform-events' own consumer metrics.
- `IAMUserProfileSignatureErasureFailing` — `max_over_time(iam_user_profile_signature_erasure_failed_total[15m]) > 0`: the CronJob pushes a fresh registry each run (every `error_reason` prewarmed to 0), so the series is a per-run count, not a growing total — `increase()` would resolve while the same user kept failing.
- `IAMUserProfileInboundDeadLettered` — `platform_dlq_messages_total{operation="consume"}` (a `TenantOffboarded` there means a tenant was not scrubbed).
- HTTP error-rate alerts use `status_class="5xx"` (the label platform-gincommon emits; NOT `status=~"5.."`); rules on Proposed registry metrics (`platform_http_*`, `iam_rls_violations_total`) carry `metric_status: proposed`.
- The Helm rules' `service=` selectors use `APP_NAME` (`iam-user-profile.metricsService`); the ServiceMonitor's `honorLabels: true` keeps that label intact.
- `make metrics-lint` (CI) checks collector construction, that no Proposed Tier 1 metric with a Tier 3 predecessor sources an alert, and runs platform-gincommon's `metricslint` on a real scrape.

### sysPool architecture (LLD §4.4)

The server maintains **two** `*pgcommon.Pool` instances:

- `pool` — the RLS-enforced app pool, GUC-injected via `pgcommon.GUCSetFromContext`. Built from `pgcommon.ConfigFromEnv()` (env-driven `PGBouncerMode`, pool sizing, slow-query threshold). Used for every tenant-scoped request path.
- `sysPool` — a BYPASSRLS pool built from `SYSTEM_DATABASE_URL` via `pgadapter.SystemPoolConfig` (`PGBouncerMode: true` forced unconditionally — the sysPool still routes through PgBouncer in production even without `GUCProvider`; `MinConns` dropped to 0 unless `PG_MIN_CONNS` is set; `PoolName = "system"`, so its `platform_db_*` series stay separate from the app pool's `pool="default"`). It inherits pool sizing, slow-query threshold and `PG_STATEMENT_TIMEOUT`/`PG_LOCK_TIMEOUT` from `pgcommon.ConfigFromEnv()`. Used ONLY by:
  - `AvailabilityRepository.ResetExpiredOOO`/`ResetExpiredOOOAtomic`/`ActivatePendingOOOAtomic` (OOO sweeps). (`ClearInboundDelegates` is tenant-scoped and runs on the app pool, inside the soft-delete/disable transaction.)
  - `UserRepository.ListSignatureErasurePending` / `ClearSignatureErasurePending` / `CountSignatureErasurePending` / `CountSignatureErasurePendingStale`.
  - `MaintenanceSweeper.CountProvisionalStale` and `ClaimRLSViolations` (compliance exporters).
  - The signature-erasure CronJob (`cmd/reconciler`), through `UserRepository.WithSysPool`.

`SYSTEM_DATABASE_URL` must target a `BYPASSRLS` role that can **write** — `UPDATE` on `users` and `rls_violation_log` (the migrator role; locally `user_profile_migrator`). The compliance `admin_readonly` role created in `000001_schema.up.sql` is `NOLOGIN` + `SELECT`-only and is **not** a valid system-pool role: the erasure clear, the OOO sweeps and the RLS claim all `UPDATE` through this pool. At startup `checkPoolRoles` (`cmd/server`) and the reconciler read each pool's role posture (`pgadapter.PoolRolePosture`): the app pool's role must be `NOSUPERUSER NOBYPASSRLS` (always fatal otherwise), and the system pool's must bypass RLS and hold `UPDATE` (fatal outside dev, or whenever `SYSTEM_DATABASE_URL` is set; a warning in dev without it). **Outside `local`/`dev`/`test` both binaries refuse to start without `SYSTEM_DATABASE_URL`** (`validateRequiredEnv`; the reconciler's own guard) — the fallback would silently RLS-filter every cross-tenant query to zero rows with no error and no alert. In dev it falls back to `DATABASE_URL` with a startup warning. Helm passes it from the Secret.

### Cross-region GDPR erasure (LLD §8.7 K2)

`ObjectStore.WithReplica(client, bucket)` attaches a secondary S3 client + bucket for the CRR replica. `DeleteAllVersions` sweeps both primary and replica; failures on the replica are wrapped with a `"replica bucket %q:"` prefix so the reconciler classifies by `error_reason=delete_replica`. Configured via `S3_REPLICA_BUCKET` / `S3_REPLICA_REGION`, wired into the signature-erasure CronJob only — the API server never erases and has no replica access. The reconciler runs under its own least-privilege IRSA role (`deploy/iam/reconciler-policy.json`: version list/delete on the primary bucket, and on the replica bucket scoped by a `GDPRErasureReplica` tag condition); the server's role cannot delete or list object versions.

---

## Row-Level Security (RLS) and GUC injection

Every SQL query runs with `app.user_id` and `app.tenant_id` GUC parameters injected by the pgx pool. PostgreSQL RLS policies use these parameters to enforce tenant isolation at the database layer — a missing or wrong GUC fails closed (empty result, not error).

> Source: [`docs/architecture/mermaid/rls-guc-flow.mmd`](docs/architecture/mermaid/rls-guc-flow.mmd)

```mermaid
sequenceDiagram
    participant MW as GUCBridgeMiddleware
    participant RC as requestctx.RequestContext
    participant GUC as pgcommon.GUCSet
    participant Pool as pgx Pool (platform-pgcommon)
    participant DB as PostgreSQL (RLS)

    Note over Pool,DB: At startup (cmd/server checkPoolRoles · cmd/reconciler, via PoolRolePosture):<br/>app pool role must be NOSUPERUSER NOBYPASSRLS (locally user_profile_app) — otherwise panic,<br/>sysPool role must bypass RLS AND hold UPDATE on users + rls_violation_log (locally user_profile_migrator,<br/>the read-only admin_readonly role is rejected) — panic outside dev, warning in dev with SYSTEM_DATABASE_URL unset

    Note over MW,GUC: On every protected request — runs after ContextMiddleware

    MW ->>+ RC: requestctx.FromContext(ctx)
    RC -->>- MW: {UserID, TenantID, Roles, ClientIP, UserAgent}

    MW ->>+ GUC: pgcommon.GUCSetFromContext(ctx)
    GUC -->>- MW: zero-value GUCSet

    MW ->> GUC: g.UserID   = rc.UserID.String()
    MW ->> GUC: g.TenantID = rc.TenantID.String()
    MW ->> GUC: g.TenantRoles = platformRc.Roles  (raw gincommon roles — matches middleware.go)
    MW ->> GUC: pgcommon.WithGUCSet(ctx, g)
    Note over MW: GUCSet stored in context — available to all downstream calls

    Note over Pool,DB: On every transaction — injected by platform-pgcommon<br/>(PG_BOUNCER_MODE=true: transaction-local set_config(..., true) at the start of each RunInTx/WithConn,<br/>so values clear at COMMIT and never leak across PgBouncer-pooled backends)

    Pool ->>+ DB: set_config('app.user_id', '{userID}', true)
    Pool ->>+ DB: set_config('app.tenant_id', '{tenantID}', true)
    Pool ->>+ DB: set_config('app.tenant_roles', '{role1,role2}', true)
    Pool ->>+ DB: SET LOCAL statement_timeout = PG_STATEMENT_TIMEOUT (5s) · lock_timeout = PG_LOCK_TIMEOUT (2s)
    Note over DB: GUC values available to RLS policies<br/>for the duration of the current transaction

    Pool ->>+ DB: SELECT / UPDATE / INSERT (your query)
    Note over DB: RLS POLICY USING (rls_check_tenant(tenant_id, table)) — ENABLE + FORCE on users,<br/>user_availability, user_llm_preferences, user_notification_preferences, user_emails<br/>fails closed: missing GUC → empty result set, not error

    DB -->>- Pool: rows (tenant-scoped)

    Note over DB: No cross-tenant data leakage is possible<br/>even if application code omits a WHERE tenant_id = ? clause

    Note over DB: Migration 000001 — rls_check_tenant() is STABLE STRICT SECURITY DEFINER with pinned search_path.<br/>On violation it writes rls_violation_log with violation_type ∈ {missing_or_invalid_guc, cross_tenant_access}<br/>(a trigger also logs missing_primary_email) plus user_id, session_role, query_text.<br/>runRLSViolationExporter (every 1m, sysPool) claims unexported rows exactly once across replicas<br/>(UPDATE … SET exported_at, FOR UPDATE SKIP LOCKED) → metrics.AddRLSViolations → iam_rls_violations_total{violation_type}.

    Note over Pool,DB: sysPool (SYSTEM_DATABASE_URL, BYPASSRLS role with UPDATE, pool="system") has no GUC provider —<br/>OOO sweeps, compliance exporters / RLS claim and the signature-erasure CronJob only
```

**RLS policies on all tenant tables** (`users`, `user_availability`, `user_llm_preferences`, `user_notification_preferences`, `user_emails` — all `ENABLE` + `FORCE`):
```sql
-- users table (example; the other four are identical)
CREATE POLICY users_rls ON public.users
    USING      (rls_check_tenant(tenant_id, 'users'))
    WITH CHECK (rls_check_tenant(tenant_id, 'users'));
```

**Database roles.** `FORCE ROW LEVEL SECURITY` binds the table owner too, but a `SUPERUSER` or `BYPASSRLS` role skips every policy — so the app pool connects as a `NOSUPERUSER NOBYPASSRLS` DML-only role, and `cmd/server` refuses to start otherwise. Locally `scripts/init-db.sql` creates three roles: the bootstrap superuser `postgres` (only creates the other two), `user_profile_migrator` (`BYPASSRLS`, owns the schema — `MIGRATION_DATABASE_URL` and `SYSTEM_DATABASE_URL`) and `user_profile_app` (`NOSUPERUSER NOBYPASSRLS`, default-privileged DML — the app pool via PgBouncer). A volume created before that role split needs `make docker-reset`; `make rls-check` proves RLS is enforced on the running stack (app role not privileged, no cross-tenant read/write).

No cross-tenant data leakage is possible even if application code omits a `WHERE tenant_id = ?` clause.

**GUC integrity guardrail**

Missing GUC is silent at the database layer — RLS fails closed (empty result, not error). Any code path that bypasses `GUCBridgeMiddleware` (SQS consumer, background jobs, scheduled tasks) must inject the GUC set manually before calling tenant-scoped repository methods:

```go
// Required before any tenant-scoped repository call outside HTTP middleware
if _, ok := pgcommon.GUCSetFromContext(ctx); !ok {
    return domain.NewError(domain.ErrForbidden, "missing security context")
}
```

> **Note:** `pgcommon.HasGUC` does not exist. The correct idiom is `pgcommon.GUCSetFromContext(ctx)` which returns `(GUCSet, bool)` — the boolean is `false` when no GUCSet was placed on the context.

Intentional exception: `AvailabilityRepository.ResetExpiredOOO`/`ResetExpiredOOOAtomic` and their forward-direction counterpart `ActivatePendingOOOAtomic` (cross-service future-OOO bug fix — activates a row once `ooo_from` is reached, deferred there by `SetAvailability`'s future-`ooo_from` guard) use `sysPool` (a GUC-less BYPASSRLS `*pgcommon.Pool`) to execute a cross-tenant OOO sweep — they deliberately bypass RLS. This is the **only** sanctioned bypass that writes tenant availability data; the other `sysPool` users (compliance exporters, RLS-violation claim, signature-erasure reconciler — see sysPool architecture above) touch only `users` flags/counts and `rls_violation_log`. All other repository methods must go through the GUC-injecting `pgcommon.Pool`. The service-layer methods `SweepExpiredOOO`/`ActivatePendingOOO` wrap these repo calls and emit a `UserAvailabilityChanged` event per affected row; `runOOOSweep` in `main.go` calls both — `availSvc.ActivatePendingOOO(ctx)` then `availSvc.SweepExpiredOOO(ctx)` — on the same ticker each tick. `ActivatePendingOOOAtomic`'s single `UPDATE` also handles the "missed window" edge case (the service was down through an entire OOO window) — and a legacy half window with no `ooo_until` — by clearing the stale scheduling fields instead of activating a window that's already closed — see `user_availability_ooo_activation_idx` in `000001_schema` and `port.OOOActivator`.

**Hardened RLS violation logging (migration `000001`).** `rls_check_tenant(tenant_id, table)` — the function every tenant-table policy calls — is `STABLE STRICT SECURITY DEFINER` with a pinned `search_path` (prevents object-shadowing attacks) and writes `rls_violation_log` (via `log_rls_violation`) before failing closed:

| `violation_type` | Meaning |
|---|---|
| `missing_or_invalid_guc` | `app_tenant_id()` returned NULL — the request path did not run `GUCBridgeMiddleware` (or an equivalent) before touching a tenant-scoped table |
| `cross_tenant_access` | The GUC did not match the row's `tenant_id` — cross-tenant access attempt (pages: `IAMUserProfileRLSCrossTenantAccess`) |
| `missing_primary_email` | Written by a `user_emails` trigger, not by `rls_check_tenant` |

Each row carries `table_name`, `row_tenant_id`, `app_tenant_id`, `user_id`, `session_role` and `query_text`. The `runRLSViolationExporter` goroutine in `cmd/server/main.go` claims unexported rows every minute (sysPool; `UPDATE … SET exported_at` over a `FOR UPDATE SKIP LOCKED` subselect, so each row is counted by exactly one replica) and adds the claimed counts to the registry-shared `iam_rls_violations_total{violation_type}` through `metrics.AddRLSViolations`, which records any type outside the registry's fixed set as `other`.

---

## Concurrency and optimistic locking

All mutable responses include `record_version` (monotonic counter, not a timestamp). Clients may pass back the version they last read as `expected_version`; a mismatch returns `409 version_conflict` (no current version in the body — re-read and retry), even when the request would change nothing.

**The write is never unguarded.** `UserRepository.Update` writes every column from a snapshot the service read before its transaction, so without a pinned `expected_version` it compare-and-swaps on the snapshot's own `record_version`. The service re-reads and re-applies on that conflict (`retryOnVersionConflict`, 3 attempts) — "omit the version" means "apply my fields to the latest row", never "overwrite a concurrent commit": a profile PATCH cannot re-enable a user the IdP just disabled or undo a signature-erasure request. The same loop covers `PatchIdentity`, signature confirm/delete; `ClearDelegatePointer` CASes the availability row.

```sql
-- touch_row() trigger bumps record_version + updated_at (guarded by
-- OLD.* IS DISTINCT FROM NEW.*). $3 = the caller's expected_version, else the
-- version of the snapshot the service read.
UPDATE users
   SET display_name = $1, ...
 WHERE id = $2 AND deleted_at IS NULL AND record_version = $3;
-- 0 rows: checked in the same tx — a live row whose version moved →
-- version_conflict (pinned: 409; unpinned: re-read, re-apply); a missing or
-- soft-deleted row → user_not_found (404)
```

**When to use optimistic locking:**

| Scenario | Recommended |
|----------|------------|
| User editing their own profile (profile form) | Pass `expected_version` — prevents silent overwrites on double-submit |
| System/event-driven updates (IdP sync) | Omit `expected_version` — the server CAS + retry still prevents lost updates |
| OOO window with delegate | Pass version — concurrent OOO updates must be serialised |
| Notification preferences (low contention) | Omit — no version guard on this resource |

**IdP recency guard — second layer of order-independence.** `record_version` protects against concurrent user-driven edits, but Keycloak update webhooks are pushed at-least-once and can arrive out of order — an older webhook can land after a newer one. To prevent an older event from clobbering fresher data, `ProvisioningService.PatchIdentity` reads `users.last_idp_sync_at` in the same transaction and compares it to the incoming `event_time`. If `event_time <= last_idp_sync_at`, the patch is silently skipped (no columns change, no `UserUpdated` event, `iam_user_profile_stale_idp_sync_skipped_total++`); otherwise the fields are applied and `last_idp_sync_at` is bumped to `event_time` via `UserRepository.TouchLastIdpSync` inside the same tx. This layer is orthogonal to `record_version` — user-driven writes still take the version path, while IdP-driven writes are ordered by `event_time`.

---

## Failure domains

| Component | Failure mode | Impact | Fallback |
|-----------|-------------|--------|----------|
| **Valkey cache** | Unreachable | Read latency increases; post-commit tombstones skipped | All reads fall through to PostgreSQL (a batch `MGET` error reads every id from the DB); short TTL self-heals; the presign rate limit falls back to a per-replica in-process counter (limit still enforced, per replica) |
| **SNS / outbox runner** | SNS unreachable | Events queued in `outbox_events`, not published | Retry up to `OUTBOX_MAX_ATTEMPTS`; then `outbox_dead_letters` + `platform_dlq_messages_total{operation="outbox_publish"}` → `IAMUserProfileOutboxStuck` |
| **Inbound SQS consumer** | Handler keeps failing (DB/S3 down) or message malformed | `TenantOffboarded` scrub / `DelegationEnded` pointer clear delayed | Redelivered; at `SQS_MAX_RECEIVE_COUNT` (4) — or at once if malformed — platform-events forwards it to the queue's DLQ (`IAMUserProfileInboundDeadLettered`); redrive after the fix. The inbox records an id only after success, so a redriven message is processed |
| **Inbound queue without DLQ** | Missing RedrivePolicy | Dead-lettered messages would be lost | `consumer.RequireDLQ` aborts `cmd/server` startup; a transient resolution error is only logged |
| **Outbox runner (in-process)** | API traffic spike starves runner goroutine | Event publishing backlog grows; `outbox_events` rows accumulate but are not lost | `outbox_events` is durable — events publish when CPU recovers; alert on `published_at IS NULL AND created_at < now() - interval '2m'` |
| **Outbox runner (in-process)** | SNS latency spike starves request handlers | Handler p99 latency increases while outbox goroutine holds CPU during blocking SNS calls | `OUTBOX_BATCH_SIZE` caps per-cycle work; long-term mitigation: extract runner to a separate worker deployment |
| **S3** | Unreachable on presign | Handler returns 5xx | Client retries; presigned URL generation is stateless |
| **S3** | Unreachable on hash compute | 500 on confirm | Client retries PUT /signature after S3 recovers |
| **OTel Collector** | Unreachable | Spans not exported to Tempo | Traces get valid IDs but are not persisted; metrics and logs unaffected |
| **PostgreSQL** | Unreachable | All handlers return 5xx | HPA + pod readiness probe; `/readyz` returns 503 to shed load |
| **Valkey / system pool** | Unreachable | Cache: reads fall back to PostgreSQL (latency); sysPool: background sweeps and exporters fail | `/readyz` reports `degraded` but stays 200 — failing readiness on them took every replica out of rotation at once |
| **Database role posture** | App role is `SUPERUSER`/`BYPASSRLS`, or the system role cannot bypass RLS / lacks `UPDATE` | Tenant isolation would rest on application code alone; or sweeps, gauges and erasure would silently see zero rows / fail every run | `checkPoolRoles` (server) and the reconciler's own check panic at startup naming the role (system-pool problems only warn in dev without `SYSTEM_DATABASE_URL`) |
| **OOO scheduling** | Separate later window requested during an active absence; half window | Would end the current absence early or fail the activation sweep for every tenant | `409 ooo_window_conflict` / `422 invalid_ooo_window`; the activation sweep clears legacy half windows instead of activating them |
| **Panic in handler** | Any panic | `PanicRecovery` returns 500 JSON | Recorded in metrics and log; other in-flight requests unaffected |
| **Valkey cache (corrupt entry)** | Mismatched schema version or truncated write leaves an undecodable entry | Without defensive eviction: `GetUser` would return 500 instead of falling back to DB | All cache-read paths evict the corrupt key on decode failure and fall through to PostgreSQL; a `Warn` is emitted through the injected `port.Logger` (gincommon-backed in production; a nil logger is a no-op, never a stdlib `slog` fallback) |
| **Maintenance sweep** | Daily background job fails | `processed_events` (pruned by `inbox.Store.Prune` in the same sweep) and `rls_violation_log` accumulate; outbox published rows grow | Log alert on `maintenance sweep error`; tables self-limit via partial indexes; no correctness impact |
| **Signature erasure reconciler** (`cmd/reconciler/`) | CronJob unschedulable / S3 unreachable | Rows with `signature_erasure_pending = true` accumulate; deleted users retain S3 signature versions until reconciler catches up | `signature_erasure_pending` is the durable marker — failures leave the flag set and the next run retries; alerts on the `iam_user_profile_signature_erasure_pending{,_stale}` gauges (server pods) and on `iam_user_profile_signature_erasure_failed_total` (pushed by the CronJob) |
| **Pushgateway** | Unset or unreachable | The CronJob's run metrics are lost (`IAMUserProfileSignatureErasureFailing` cannot fire) | Logged as a warning, never fails the job; the server-side pending gauges still alert |
| **RLS violation exporter** (`runRLSViolationExporter`) | Goroutine crashes or DB read fails | `iam_rls_violations_total` counter stalls (does not decrement) — dashboards go silent, not wrong | `rls_violation_log` is durable; unclaimed rows are claimed by the next successful run. A pod dying between the claim commit and the counter `Add` drops that batch from the counter (rows stay in the table) |

**Outbox runner deployment options** (in order of operational complexity):

1. **Current — in-process goroutine:** simplest; shares CPU with HTTP handlers. Acceptable at low-to-moderate traffic. Risk: mutual starvation under sustained load or SNS latency spikes.
2. **Separate worker deployment:** run the outbox runner as a second container (or a dedicated Deployment) pointing at the same PostgreSQL instance. Eliminates CPU contention entirely; preferred for high-throughput tenants or SLA-sensitive event latency.
3. **Circuit breaker on SNS:** wrap SNS `Publish` calls with a circuit breaker (e.g. `gobreaker`). Opens after N consecutive SNS timeouts, letting the runner back off without blocking on every call. Prevents a slow SNS endpoint from creating a head-of-line block in the runner loop.

The `outbox_events` table is the durability backstop for all three options — events are never lost regardless of runner availability.

---

## Key invariants

| Invariant | Where enforced |
|-----------|---------------|
| No cross-tenant data access | PostgreSQL RLS policy on every table; GUCBridgeMiddleware on every request |
| Event atomicity (no dual-write) | Business row + outbox row committed in the same `pgcommon.RunInTx` |
| Cache never serves stale data across tenants | Tenant UUID is part of every cache key |
| Validation errors never log PII | `abortValidationErrors` passes field+message to platform-gincommon — no PII in the error detail sent to the client |
| Signature tenant scope | `ValidateSignatureKey` requires exactly `domain.SignatureObjectKey` (`{tenantID}/{userID}/signature`) — the key presign issued — before any S3 call |
| Username always lowercase | Handler normalises with `strings.ToLower` before `ValidateUsername` runs |
| Idempotent provisioning | `UserRepository.Insert` (`ON CONFLICT DO NOTHING`) for a new user — only the inserter seeds defaults and emits `UserProvisioned`; enrichment of a stub runs under `LockLive` with an in-tx re-read and emits `UserUpdated`; a live, non-provisional row is returned unchanged — safe to replay Keycloak webhooks |
| Enrichment never changes status | `UserRepository.Upsert`'s conflict branch does not write `status`; status moves only through `Update`/`SoftDelete`, which emit `UserStatusChanged` |
| OOO delegate ordering | User Profile write succeeds before the Delegation service commits delegation — no orphan `DelegationStarted` |
| Presigned URL not cached | Approver service must fetch a fresh URL per render — lifetime `S3_PRESIGN_EXPIRY_SECONDS` (30–900, default 300), reported as `expires_in` |
| Optimistic lock version is monotonic | DB trigger increments `record_version`; application never sets it directly |
| `payload.tenant_id` never present in events | `domain/events.go` comment + AsyncAPI `components/schemas` note; `envelope.tenant_id` is authoritative — payload structs intentionally omit it to eliminate mismatch risk |
| GUC context required for tenant-scoped repository calls | All code paths outside `GUCBridgeMiddleware` (SQS consumer, cron) must check `pgcommon.GUCSetFromContext(ctx)` before calling tenant-scoped repos; `ResetExpiredOOO`/`ActivatePendingOOOAtomic` are the only sanctioned bypasses (both use `sysPool`) |
| Batch rate limiting is per caller, not per process | `perUserLimiter` in `user_handler.go` — `get(userID)` returns an independent `*rate.Limiter` per `x-user-id`; idle entries are evicted after 1 hour when the map exceeds 10 000 entries. User A exhausting their bucket has zero effect on user B |
| Events are informational, not authorization grants | Consumers must re-read authoritative state from User Profile (or their own storage) before making decision-critical access-control changes; event payloads are at-least-once, point-in-time snapshots |
| ValidatingCodec (aka SchemaValidator) is fail-closed | `ValidatingCodec.Encode` returns an error for any event type not registered in `eventschema.ByEventType` at startup — the event is never enqueued. Prevents silent publishing of schema-less events. |
| SoftDelete is idempotent | `ProvisioningService.SoftDelete` returns `nil` when the user is not found — Keycloak may retry `UserDeleted` events after the row is already gone; treating not-found as success prevents event-processing loops. |
| Soft-deleted users are visible via FindByID and FindManyByIDs | `user_repository.go` — no `status != 'deleted'` filter; callers receive `status: "deleted"` rows (LLD §5.4) |
| `touch_row()` only bumps `record_version` when data actually changes | `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard on the trigger — no-op UPDATE leaves `record_version` unchanged; prevents spurious event publishing on idempotent writes |
| IdP recency guard on `PATCH /internal/users/:id` | `ProvisioningService.PatchIdentity` — event_time <= `users.last_idp_sync_at` short-circuits the patch (no columns, no event, `iam_user_profile_stale_idp_sync_skipped_total++`); orthogonal to `record_version`, protects against out-of-order Keycloak webhooks |
| Consumer dedup never records an unprocessed message | platform-events `inbox.Handler` (`consumer/dedup.go`): ledger check → handler → `MarkProcessed` only on success and only when the message was not dead-lettered; a non-UUID envelope id is an error, never processed unguarded |
| Cross-tenant work never runs on the RLS-scoped pool by accident | `SYSTEM_DATABASE_URL` required outside dev in both binaries |
| GDPR signature erasure is crash-safe | `SoftDelete` only flips `signature_erasure_pending = true`; `cmd/reconciler/` calls `DeleteAllVersions` (paginated `ListObjectVersions` + `DeleteObjects` loop) and clears the flag on success — a failed reconciler run leaves the flag set for retry on the next run |
| No dangling `delegate_user_id` after user goes inactive | Inbound-delegate sweep on soft-delete and status→disabled: `UPDATE user_availability SET delegate_user_id = NULL … RETURNING user_id`, then `UserAvailabilityChanged` per delegator + post-commit tombstones on `up:user:` / `up:llmctx:{tenant}:{delegator}`; a concurrent `SetAvailability` naming the target holds it `FOR SHARE`, so the sweep always sees the pointer |
| App pool cannot bypass RLS | `checkPoolRoles` panics at startup unless the app role is `NOSUPERUSER NOBYPASSRLS`; the system role must bypass RLS and hold `UPDATE` |
| Glue schema names are PascalCase, no translation layer | `domain.EventUser*` constants (`internal/core/domain/events.go`) are PascalCase and used verbatim as the Glue schema name — `GlueCodec` fetches schema version IDs at startup keyed directly by event type; any new event type only needs one registration (`eventschema.ByEventType`) |

---

## Deployment

### Container image — two binaries

The `Dockerfile` builds and copies **two** entrypoints into the distroless final image:

| Binary | Path in image | Purpose |
|---|---|---|
| `iam-user-profile` | `/iam-user-profile` (image `ENTRYPOINT`) | HTTP server (`cmd/server`) — long-running, serves the public/internal REST API, runs the outbox runner, the two SQS consumers (inbox dedup, DLQ forwarding), and five background sweepers (`runOOOSweep`, `runMaintenanceSweep`, `runRLSViolationExporter`, `runProvisionalStaleExporter`, `runSignatureErasurePendingExporter`) |
| `reconciler` | `/reconciler` | Single-purpose signature-erasure reconciler (`cmd/reconciler`) — one-shot, invoked by the signature-erasure K8s CronJob every 5 minutes (LLD §8.7 K2, §11.1 erasure SLA) |

Two-stage Dockerfile: a Go builder stage (base image pinned to a SHA digest, tracked in `.docker-digests` and updated via `make pin-base-images`; CI — `validate-quality.yml` — fails when `.docker-digests` and the Dockerfile's `@sha256:` pins disagree in either direction) compiles both binaries with `CGO_ENABLED=0` and `-ldflags="-s -w"` (no `-X` version stamp: both binaries read `BUILD_VERSION` from the environment at runtime). The runtime stage is `gcr.io/distroless/static-debian12:nonroot` (no shell, no package manager, runs as non-root, `EXPOSE 8080 9090`). The deployed container copies only the two compiled binaries, never the source tree — which is why `api/asyncapi.yaml` must be compiled in via `//go:embed` rather than read from disk at runtime (see Developer tools below).

### Helm chart

`deploy/helm/` renders a single `Deployment` for the server plus one `CronJob` for the reconciler, sharing the same image — the CronJob's container overrides `command: ["/reconciler"]` (the image's default entrypoint is the server binary).

| Setting | Value | Notes |
|---|---|---|
| Replicas | 3–10 | HPA on CPU (70%) + memory (75%) utilization; the RPS Pods metric is opt-in — `autoscaling.targetRPSPerReplica` defaults to `0` (off); set it (e.g. 500) only once prometheus-adapter serves `platform_http_requests_per_second`, since an HPA with an unavailable metric never scales down |
| PodDisruptionBudget | `minAvailable: 2` | requires `replicaCount >= 3` |
| `terminationGracePeriodSeconds` | 85 s | sequential: 5 s `preStop` sleep (`preStopSleepSeconds`) + 30 s HTTP drain + 30 s outbox drain (`OUTBOX_DRAIN_TIMEOUT`) + 10 s SQS drain (`SQS_DRAIN_TIMEOUT`, both consumers in parallel) + 5 s pool drain + 5 s buffer |
| Scheduling / rollout | `topologySpreadConstraints`, `maxSurge: 1` / `maxUnavailable: 0` | hostname skew ≤ 1 (`DoNotSchedule`), zone best-effort — replaces hard anti-affinity, which left HPA scale-ups past the node count Pending |
| HTTPRoute | `ingress.blockedPathPrefixes` (`/api/v1/internal`) | matched with no backend, so internal routes are not reachable through the public gateway; CORS allow-list excludes identity headers; gateway rate limit is a `BackendTrafficPolicy` |
| Prod render guard | `validateProdValues` | `prod`/`staging` without `env.GLUE_REGISTRY_NAME` or `env.RAG_SERVICE_URL` (the server refuses to start) — or without `env.SQS_QUEUE_URL`, `env.DELEGATION_EVENTS_QUEUE_URL` or, when the CronJob is enabled, `env.PROMETHEUS_PUSHGATEWAY_URL` (empty, the work silently never runs) — fails `helm template`; the release job passes `HELM_EXISTING_SECRET` (required) and `HELM_VALUES_FILE` |
| NetworkPolicy (server) | ingress: gateway namespace/pods → API port · `networkPolicy.internalCallers` → API port · `llmWorkersCaller` → API port · monitoring namespace → metrics port only | `internalCallers` is an explicit allow-list of NetworkPolicy peers — default `iam-event-consumer`, `iam-delegation`, `iam-org-membership` (by `app.kubernetes.io/name`) plus placeholder `rag-generation`/`ai` and `tender-service`/`workflow` entries; `[]` admits none. `llmWorkersCaller` (rev 0.76, default on) admits only pods labelled `app.kubernetes.io/name: llm-workers` in namespace `llm-workers` (the chart fails on an empty selector); the app layer holds their `llm-system` principal to `GET /internal/users/:id/llm-context`. Never `podSelector: {}`: the service trusts identity headers, so any admitted pod can claim `iam-system` for any tenant. Egress: DNS, 443, Postgres/PgBouncer, Valkey, OTLP, `httpEgressPorts` (RAG, Pushgateway) |
| NetworkPolicy (reconciler) | `<fullname>-reconciler`, selects `reconcilerSelectorLabels` | no ingress at all; same egress as the server. The CronJob pods carry their own labels (`<name>-reconciler`, `component: signature-erasure-reconciler`), so the server's policy, PDB, HPA and topology spread never select them |
| Migrations | at pod start, expand/contract | after `helm rollback` the older image continues on the newer schema (warning) instead of crash-looping |
| Secret (`existingSecret` / `secretValues`) | `DATABASE_URL`, `MIGRATION_DATABASE_URL`, `SYSTEM_DATABASE_URL`, `VALKEY_URL`, `SNS_TOPIC_ARN`, `S3_BUCKET` | `envFromSecret`; every key must exist. Shared by the Deployment and the CronJob |
| ServiceMonitor | `honorLabels: true` | keeps the app's `service="iam-user-profile"` label instead of prometheus-operator's Kubernetes-Service-name target label (`exported_service` otherwise) |
| PrometheusRule | 18 alerts, `runbook` annotations | `service=` selectors use `iam-user-profile.metricsService` (= `APP_NAME`), never the release fullname, so `nameOverride`/`fullnameOverride` cannot silence them; same rules as `deploy/monitoring/app-alerts.yml` |
| `startupProbe` | `GET /healthz`, 24 × 5 s = 120 s budget | covers the migration window on cold start; liveness/readiness take over once it passes |
| `livenessProbe` / `readinessProbe` | `GET /healthz` (15 s period) / `GET /readyz` (10 s period) | `startupProbe` owns the initial delay for both |
| `/metrics` | separate `service.metricsPort` (9090), separate `http.Server` from the API port | lets a NetworkPolicy grant the monitoring namespace scrape access without also granting it reach to the tenant-facing API surface — mirrors `iam-org-membership`'s and `iam-tender-acl`'s identical split |

**CronJob** — one, unlike the multi-job pattern some sibling IAM services use, since signature erasure is this service's only scheduled reconciliation work (the OOO sweep and the other four background exporters run as in-process goroutines inside the long-running server instead, see Observability stack):

| CronJob | Schedule | Purpose |
|---|---|---|
| `<release>-signature-erasure` | `*/5 * * * *` (`signatureErasure.schedule`) | LLD §8.7 K2 / §11.1 erasure SLA: lists `users` rows with `signature_erasure_pending=true` (batches of `signatureErasure.batchSize`, default 100), deletes every S3 object version + delete marker for each user's signature key — and the CRR replica bucket's versions too when `signatureErasure.replicaBucket` is set, since S3 does not replicate version-specific deletes — then clears the flag on confirmed erasure. Runs as `service="iam-user-profile"`, exits outside dev without `SYSTEM_DATABASE_URL`, and pushes its metrics to `PROMETHEUS_PUSHGATEWAY_URL` (it is never scraped) |

`concurrencyPolicy: Forbid` (never two runs overlapping) and `activeDeadlineSeconds: 360` mirror the reconciler's own ~5-minute client-side context timeout, so a hung run cannot outlive its schedule and pile up; `signatureErasure.enabled: false` skips rendering the CronJob entirely (e.g. local dev, where GDPR erasure is out of scope). Dedicated `resources` (CPU 100m/500m, memory 128Mi/256Mi) are set separately from the server `Deployment`'s.

Pod AWS access is via IRSA (`eks.amazonaws.com/role-arn`) — one ServiceAccount and role **per binary**: `serviceAccount` for the server and `signatureErasure.serviceAccount` (default `<fullname>-reconciler`) for the CronJob. The chart passes no static AWS keys (add `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` to `envFromSecret` only outside EKS). `deploy/iam/` documents the reference policies (**v1.4**): `policy.json` (server — signature upload/read and KMS, SNS publish, Glue read-only, SQS receive/delete on the two inbound queues, and `sqs:SendMessage` **only on their DLQs**, for platform-events' DLQ forwarding) and `reconciler-policy.json` (S3 object-version list/delete on the primary bucket and the tagged replica — no KMS, SNS, SQS or Glue). The server role cannot list or delete object versions.

### Migration safety

Rolling deploy. `migrate.Runner` appends `lock_timeout=30s` to the migration DSN to avoid long lock waits during deploys. Because this service has never been deployed, the base schema was consolidated into one file, `000001_schema.up.sql`/`.down.sql` (see Row-Level Security below and `.claude/database.md`) rather than an incremental migration history — there is no rolling-upgrade compatibility constraint to satisfy yet. Everything — including the OOO activation index, `rls_violation_log.exported_at` (exactly-once RLS export) and `users.signature_erasure_requested_at` with its trigger — lives in that one file; later additions were folded back into it while the service is still undeployed. Future changes should follow CONTRIBUTING's "Adding a new repository migration" checklist: new indexes on tenant tables via `CREATE INDEX CONCURRENTLY` (a plain `CREATE INDEX` takes an `AccessExclusiveLock` and stalls writes), and column drops split across two releases (deprecate-then-drop) to stay compatible with a rolling deploy of 3–10 replicas once a real deployment exists.

### Local development stack

`docker-compose.yml` (`make docker-up`) runs PostgreSQL, PgBouncer, Valkey and floci (S3/SNS/SQS/Glue) next to the service. Postgres is bootstrapped by `scripts/init-db.sql` with **three roles**: the `postgres` superuser (bootstrap only), `user_profile_migrator` (`BYPASSRLS`, schema owner — `MIGRATION_DATABASE_URL` and `SYSTEM_DATABASE_URL`) and `user_profile_app` (`NOSUPERUSER NOBYPASSRLS` — `PG_USER`, reached through PgBouncer), so the local stack exercises RLS exactly as production does and `checkPoolRoles` passes. `make docker-reset` drops the volumes so `init-db.sql` re-runs (needed once for a volume that predates the role split); `make rls-check` proves the app role is unprivileged and cannot read or write across tenants. floci provisions the topic, the two inbound queues + DLQs, the four downstream fan-out queues with their filter policies and the `iam-events` Glue registry with all five schemas via `scripts/init-floci.sh`; `FLOCI_INIT_HOOKS_TIMEOUT_SECONDS=180` gives that hook room to finish before the healthcheck (which waits for the last Glue schema) gates the service's start.

---

## Testing strategy

- **Unit** (`test/unit/`, no Docker) — one package per service/adapter under test (`user_service`, `availability_service`, `preferences_service`, `llm_context_service`, `provisioning_service`, `signature_erasure_service`, `validator`, `helpers`, `port`, `domain`, `events`, `cache`, `eventbus`, `handler`, `metrics`, `s3`, `postgres`, `requestctx`), each using `testify/mock` fakes of the relevant `core/port` interface. `make test-unit` runs this tree alongside the white-box internal tests below.
- **White-box internal tests** (`TEST_INTERNAL_PKGS := ./internal/... ./cmd/...` in the Makefile) — package-internal tests colocated with the code they cover, needing no Docker (e.g. `asyncapi_test.go`, `ratelimit_test.go`, `scan_helpers_test.go`, `reset_one_row_test.go`, the consumer tests, `cmd/server/env_test.go`, `cmd/reconciler/push_test.go`). The wildcard means a new package's tests run without editing the Makefile.
- **Postgres / RLS** (`test/postgres/`, testcontainers-go, real PG, full migration suite, `-tags=integration`):
  - RLS fail-closed cases (`rls_test.go`) — same-tenant reads succeed, cross-tenant reads/writes return not-found, missing GUC fails closed.
  - `TestRLSForceEnabledOnTenantTables` / `TestAppRoleLacksBypassRLS` — durable schema checks against `pg_class.relrowsecurity`/`relforcerowsecurity` and `pg_roles`, not just behavioral RLS assertions, so a future migration that silently drops `FORCE ROW LEVEL SECURITY` or grants `BYPASSRLS` to the app role is caught even though `ENABLE ROW LEVEL SECURITY` alone would still pass the behavioral tests.
  - `outbox_pgbouncer_test.go` — exercises `eventbus.Publisher.Enqueue` with `PGBouncerMode: true` (`pgx.QueryExecModeSimpleProtocol`), the one protocol mode `test/fixtures/db.go`'s default (`PGBouncerMode: false`, extended protocol) does not cover — the class of bug this catches is a JSONB column silently encoded via `fmt.Sprintf("%v", ...)` under simple-protocol mode instead of proper binary encoding.
  - `inbox_test.go` — platform-events `inbox.Store`/`inbox.Handler` against the migrated `processed_events` schema (dedup, per-consumer independence, prune).
- **Integration** (`test/integration/`, `-tags=integration`, real Postgres): repository-level tests — `user_repository_test.go`, `availability_repository_test.go`, `preferences_repository_test.go`, `outbox_publisher_test.go`, `idempotency_test.go` — plus dedicated coverage-gap files (`coverage_gaps_test.go`, `repo_error_paths_test.go`, `syspool_coverage_test.go`) exercising less-common branches (scan errors, `sysPool` fallback paths) not otherwise reachable from the main flow tests.
- **E2E** (`test/e2e/`, `-tags=e2e`, requires Docker; floci testcontainer for S3/SNS/SQS/Glue): full-stack tests against a real server process — `TestE2E_UserLifecycle`, `TestE2E_RLSCrossTenantIsolation`, `TestE2E_PatchIdentity_OverrideFlags`, `TestE2E_All18APIs_1By1_WithSQSVerification` (every HTTP endpoint driven through a real `httptest.Server`, each expected outbound event polled off its actual SQS queue one API at a time), and the event-publishing suite (`TestE2E_EventPublishing_OutboxPipeline`/`_GlueEncoding`/`_OutboxSubjectAndActor`/`_FullPipeline`, `TestE2E_SNSFilterPolicies_QueueRouting`, `TestE2E_DLQ_PoisonMessage_E2E13`). The DLQ test accounts for floci evaluating a queue's `RedrivePolicy` lazily — only when a receive is next attempted against the source queue — unlike real AWS SQS's background sweep. Any test wiring its own `outbox.Runner` against floci must explicitly set `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` (`t.Setenv`) — without them the AWS SDK's default credential chain falls through to EC2 IMDS and every publish times out, which is exactly how `TestE2E_All18APIs_1By1_WithSQSVerification` failed before this was added. Wired into CI (`validate-test.yml`'s `test` job, `make test-e2e`) as of the e2e-CI-wiring change — previously local-only.
- **Observability standard** — `internal/adapter/outbound/metrics/standard_test.go` (production registration order: no platform-events/pgcommon collector refused, `version` only on `platform_build_info`, scrape passes `obsregistry.Validate`; with `METRICS_SCRAPE_OUT` it writes the scrape `make metrics-lint` feeds to platform-gincommon's `metricslint`), `cmd/reconciler/push_test.go` (Pushgateway grouping), and `fixtures.InitMetrics()` — the one gincommon identity every test binary uses.
- **Smoke** (`make test-smoke`, CI only, `.github/scripts/smoke-tests.sh`) — inspects the CI-built image (`/healthz` 200) without making an HTTP request against a live deployment; builds the image locally first when run outside CI.

Coverage is measured over `./internal/...` and `./pkg/...` only (`-coverpkg`), merged across the unit, postgres, and integration suites (`scripts/merge_coverage.py`, max-count-per-block strategy across the three profiles) into one `coverage.out`. The CI gate (`coverage-gate.sh`) fails the build below **95%** combined statement coverage. E2E runs as its own CI gate (`make test-e2e`, no `-coverpkg`) — it must still pass, it simply doesn't contribute to this percentage. `make test` runs unit + postgres + integration in parallel for local development (~60 s wall-clock vs. ~120 s sequential); `make test-ci` additionally runs with `-race` and coverage-gates — used by `make ci`.

---

## Consumer conformance checklist

Before a downstream service subscribes to `iam.user.events`, verify the following. This checklist is referenced from `api/asyncapi.yaml § Consumer Conformance`.

**Decoding**
- [ ] Strip the 18-byte Glue header before deserialising the `EventEnvelope` JSON
- [ ] Use the 16-byte header UUID (bytes 2–17) with `glue:GetSchemaVersion` for schema lookup — it is the version matching the **publishing build's** embedded schema (resolved by definition at its startup), not the registry's latest, so it changes only when a build with a changed schema is deployed — `envelope.specversion` is always `"1"` (the message format semantic version); `envelope.dataschema` is the 16-byte Glue schema version UUID (absent in dev/NoopCodec)
- [ ] Handle unknown `event_type` values gracefully (log + skip, not error) — new types may be added in future releases
- [ ] Ignore unknown JSON fields in the payload — backward-compatible updates add fields without bumping `event_type`

**Forward-compatibility (required per-language settings)**

Non-breaking schema updates (added fields, widened enums, optional→ required relaxed) are
deployed to producers before every consumer is updated. Consumers **must** be forward-compatible
or they will fail when the producer starts emitting the new fields.

| Language / Framework | Required setting | Incorrect default |
|---|---|---|
| **Go** `encoding/json` | _no `DisallowUnknownFields()`_ on the decoder | `json.Decoder.DisallowUnknownFields()` panics on new fields |
| **Go** `github.com/bytedance/sonic` | _no `ConfigStrict`_ | `sonic.ConfigStrict` treats extra fields as errors |
| **Java** Jackson | `mapper.configure(DeserializationFeature.FAIL_ON_UNKNOWN_PROPERTIES, false)` | `@JsonIgnoreProperties(ignoreUnknown = true)` must be present |
| **Python** Pydantic v2 | `model_config = ConfigDict(extra='ignore')` | `extra='forbid'` (strict mode) raises `ValidationError` |
| **Python** dataclasses-json | `@dataclass_json` with no extra-field config | default behaviour raises on unknown fields in some versions |
| **Kotlin** kotlinx.serialization | `Json { ignoreUnknownKeys = true }` | default rejects unknown keys |
| **TypeScript** `class-validator` | no `@Exclude()` on payload class unless paired with `skipMissingProperties: true` | strict whitelist classes silently drop new fields |

**Enum safety**

- [ ] All `switch`/`match`/`when` on enum values MUST include a `default`/`else`/`otherwise` branch — enum widening (a new value added) is a backward-compatible change and will be deployed without a consumer migration cycle
- [ ] `changed_fields` items: iterate the array for known values rather than asserting a fixed set; future field names will appear in `changed_fields` before the consumer handles the new field

**Rollout sequence for non-breaking schema changes**

When `schema-gov diff` emits `⚠` consumer-impact warnings, the deploy order matters:

```
1. Merge the schema PR  →  Glue schema registered with new UUID
2. Deploy ALL consumers  →  running with forward-compatible code (ignore unknown fields)
3. Deploy the producer   →  starts emitting payloads with new fields / wider enums
```

Reversing steps 2 and 3 is safe ONLY if every consumer already satisfies all items above.
If in doubt: consumers first.

A consumer that fails to ignore unknown fields will crash or silently drop messages when the
producer deploys. Monitor DLQ depth in the 30 minutes following a producer rollout.

**Idempotency**
- [ ] Record `(id, consumer_name)` in a unique-constrained table **before** committing any side-effect
- [ ] Use `ON CONFLICT DO NOTHING` on the idempotency table — do not return an error on duplicate delivery

**Ordering**
- [ ] Do not assume SNS preserves delivery order — `time` is an ordering hint, not a guarantee
- [ ] Handle `UserUpdated` arriving before `UserProvisioned` gracefully (e.g. upsert, not insert-only)

**Authorization safety**
- [ ] Do not treat event payload fields as authorization grants — re-read authoritative state from User Profile for any decision-critical access-control change
- [ ] `envelope.tenant_id` is authoritative; `data.tenant_id` is never present

**Infrastructure**
- [ ] Configure a DLQ on the SQS subscription queue; set `maxReceiveCount` ≤ 5
- [ ] Set `visibilityTimeout` ≥ (p99 handler processing time × 2) to prevent duplicate in-flight delivery during slow consumers or retries
- [ ] Enforce `aws:SourceArn == <SNS_TOPIC_ARN>` in the SQS queue resource policy

**Observability**
- [ ] Emit a metric or alert on DLQ delivery
- [ ] Log `id` and `type` on every processed message for end-to-end traceability

---

## Schema lifecycle

Every breaking schema change requires a new versioned event type (e.g. `UserUpdated.v2`). Without
explicit lifecycle tracking these old versions accumulate in the Glue Schema Registry indefinitely —
**schema explosion**. The `x-lifecycle` annotation in `api/asyncapi.yaml` and the
`schema-gov validate` CI check (Pass 4) enforce a four-state lifecycle machine for every
registered event type.

### States

```
  active ──→ deprecated ──→ retired ──→ (deleted from repo + Glue)
```

| State | Meaning | CI behaviour |
|-------|---------|-------------|
| `active` | Current version. Producers and consumers should use this. | Pass |
| `deprecated` | A replacement exists; consumers must migrate by `retire-after`. | Warn as deadline approaches (≤ 30 days); **fail** if deadline has passed |
| `retired` | Producers have stopped emitting; Glue schema must be deleted. | **Fail** — prints `aws glue delete-schema` + `git rm` cleanup commands |
| *(removed)* | Entry removed from asyncapi.yaml and internal/eventschema/. | No check — lifecycle is clean |

### Annotation format

In `api/asyncapi.yaml`, under `components/messages/<MessageName>`:

```yaml
# Active schema — no additional fields required.
x-lifecycle:
  status: active

# Deprecated schema — replacement pointer and deadline are required.
x-lifecycle:
  status: deprecated
  deprecated-by: UserUpdated.v2   # required: name of the replacement event type
  retire-after: "2026-12-01"       # recommended: ISO-8601 deadline for consumer migration
                                   # CI warns within 30 days and fails if passed

# Retired schema — CI fails immediately with cleanup commands.
x-lifecycle:
  status: retired
```

### Typical migration protocol

When a breaking change is required:

1. **Create** `UserUpdated.v2` in `api/asyncapi.yaml`; run `make extract-schemas` to derive `internal/eventschema/user_updated.v2.json` and commit it
2. **Mark** the old message `status: deprecated`, add `deprecated-by: UserUpdated.v2`, and set a
   `retire-after` date (minimum 90 days to allow all consumer teams to migrate)
3. **Notify** consumers; link to the `x-forward-compatibility` block in asyncapi.yaml for per-language
   settings required to handle the transition safely
4. **Deploy producer** in dual-publish mode: emit both `UserUpdated` and `UserUpdated.v2`
5. **At retire-after**: confirm all consumers have migrated, move `status` to `retired`
6. **Cleanup** (within one sprint of marking `retired` — CI will fail until done):
   - Delete from Glue: `aws glue delete-schema --schema-id 'RegistryName=<REG>,SchemaName=UserUpdated'`
   - Remove the file: `git rm internal/eventschema/user_updated.json`
   - Remove the `UserUpdated` message entry from `api/asyncapi.yaml`
   - Stop dual-publish in the producer

### Enforcement layers

| Layer | What it catches |
|-------|----------------|
| `schema-gov validate` Pass 4 | Missing annotation, deprecated without pointer, overdue deadline, `retired` not yet cleaned up |
| `schema-gov validate` Pass 3 | Enum description changes that indicate a semantic break requiring a version bump |
| `schema-gov validate` Pass 7 | AsyncAPI message without a matching `*.json` schema file (coverage gap) |
| `schema-gov diff` | Structural breaking changes (field removal, type change, enum narrowing) that require a `.v2` |
| `schema-gov prune` (dry-run) | Glue schema still registered after repo file is removed (post-cleanup verification) — warns, never deletes in CI |

The first four checks are pre-upload and run via `docker run schema-gov` before AWS credentials
are configured, so violations fail the PR before any Glue state is modified.
`schema-gov prune` dry-run runs after credentials are configured (reads Glue registry state)
but never deletes — deletions require an explicit `schema-gov prune --execute` via `schema-prune.yml`.

---

## Threat model

STRIDE analysis of `iam-user-profile`. Threats marked **External** are dependencies on platform-level controls outside this service.

| STRIDE | Threat | Component | Mitigation |
|--------|--------|-----------|------------|
| **Spoofing** | Forged SQS message bypasses tenant scope | SQS consumer | `aws:SourceArn` condition on SQS resource policy; SNS Signature V1 for HTTP/S endpoints |
| **Spoofing** | Caller impersonates another user or tenant via crafted identity headers | HTTP inbound | **External (accepted infrastructure dependency):** the shared Envoy Gateway removes any client-supplied `x-user-id`, `x-tenant-id` and `x-tenant-roles` headers and sets them from validated JWT claims (`jwt_authn` + `ext_authz` / claim-to-header mapping) before forwarding. This service performs no JWT validation: it trusts those headers, and `RequireAuth` only validates their presence and shape. |
| **Elevation of Privilege** | External caller reaches an internal (`iam-system`) route | HTTP inbound | Defence in depth on top of the gateway control: the HTTPRoute matches `/api/v1/internal` with no backend (`ingress.blockedPathPrefixes`), so internal routes are not reachable through the gateway; every internal route also requires the `iam-system` role (`RequireSystemRole` + a per-handler check); NetworkPolicy limits in-cluster ingress |
| **Tampering** | Direct PostgreSQL write bypasses RLS and tenant isolation | PostgreSQL | DB access restricted to service VPC; per-role credentials; RLS `FORCE` policies (only `SUPERUSER`/`BYPASSRLS` roles bypass; the app role is `NOSUPERUSER NOBYPASSRLS`, verified by `checkPoolRoles` at startup) |
| **Tampering** | Corrupt or type-confused Valkey entry causes wrong data to be served | Valkey cache | Defensive decode: corrupt entries are evicted on unmarshal failure and re-read from DB; a `Warn` is emitted through the injected `port.Logger` (gincommon-backed) |
| **Repudiation** | Write mutation with no auditable actor | All write paths | `actor` field (caller UUID or `"iam-system"` for background workers) in every `DomainEvent` via platform-events/v2 `events.WithActor`; outbox provides an immutable per-tenant event log |
| **Information Disclosure** | Cross-tenant row read | PostgreSQL | RLS `tenant_isolation` policy on every table; GUC injection on every pool connection |
| **Information Disclosure** | PII leaked through validation error logs | HTTP handlers | `abortValidationErrors` field detail passed to gincommon RFC 9457 renderer; submitted values are never echoed in the error response |
| **Information Disclosure** | Presigned S3 URL intercepted | Signature workflow | URL lifetime `S3_PRESIGN_EXPIRY_SECONDS` (30–900, default 300); GET pinned to the confirmed version; URL not persisted in DB or cache; HTTPS enforced at the S3 bucket level |
| **Elevation of Privilege** | In-cluster pod calls the API directly with forged identity headers | HTTP inbound | NetworkPolicy admits only the gateway, the `networkPolicy.internalCallers` allow-list (default `iam-event-consumer`, `iam-delegation`, `iam-org-membership`) and the `llmWorkersCaller` peer (llm-workers pods only) on the API port — never `podSelector: {}`. The `llm-system` principal is limited to `GET /internal/users/:id/llm-context` by `llmSystemAllowedRoutes` and refused (`403`) on every other route |
| **Denial of Service** | Outbox runner goroutine starves API handlers under CPU spike | In-process runner | `OUTBOX_BATCH_SIZE` caps per-cycle work; HPA scales replicas on RPS; escalation: extract runner to a separate worker deployment |
| **Denial of Service** | Valkey unavailability cascades to DB overload | Cache layer | Cache failure is non-fatal; all reads fall through to PostgreSQL; short TTL self-heals on recovery |
| **Elevation of Privilege** | Non-HTTP code path (SQS consumer, cron) calls tenant-scoped repo without GUC context | Background workers | `pgcommon.GUCSetFromContext` guardrail check before any tenant-scoped repo call; `ResetExpiredOOO`/`ActivatePendingOOOAtomic` (repo) are the only sanctioned bypasses (both use `sysPool`); service-layer `SweepExpiredOOO`/`ActivatePendingOOO` wrap them |
| **Elevation of Privilege** | Consumer treats event payload as authorization grant | Downstream consumers | Consumer contract (see § above): events are informational; consumers must re-read authoritative state before decision-critical access changes |

**Out of scope (platform controls):**
- Identity-header integrity at the edge — the shared Envoy Gateway strips client-supplied `x-user-id` / `x-tenant-id` / `x-tenant-roles` and derives them from validated JWT claims (accepted infrastructure dependency, LLD §10.2)
- JWT issuance, MFA, Keycloak session management — owned by `iam-keycloakclient`
- Role assignments — owned by Org & Membership Service; delegation grants — owned by the Delegation Service
- AWS account-level IAM, VPC, and SNS topic policies — owned by platform infrastructure

---

## Developer tools

### Local development tooling

**Git hooks** (installed by `make setup` or `make install-hooks`; source in `.githooks/`):

| Hook | Trigger | What it does |
|------|---------|--------------|
| `pre-commit` | every commit | `make tidy`, `make fmt-check`, `make lint`, Swagger staleness check |
| `pre-push` | every push | `make trivy` — builds the Docker image and runs a Trivy CVE scan (CRITICAL/HIGH/UNKNOWN, ignore-unfixed). Skip with `SKIP_TRIVY=1 git push` or `git push --no-verify`. Only-deletion pushes skip automatically. |

**`make trivy`** — local mirror of the `ci.yml` Trivy gate: builds the `linux/amd64` image as `iam-user-profile-trivy`, then runs `trivy image --severity CRITICAL,HIGH,UNKNOWN --ignore-unfixed --ignorefile .trivyignore`. Requires `trivy` (`brew install trivy`), Docker, and `GO_PRIVATE_TOKEN` (falls back to `gh auth token`). `.trivyignore` suppressions must carry an expiry date and a justification comment; CI applies the same file.

**Claude Code automations** (`.claude/`): `settings.json` wires a `guard-invariants.sh` PreToolUse hook (blocks nine classes of edit that CI rejects) and a `gofmt.sh` PostToolUse hook. Skills and agents under `.claude/skills/` and `.claude/agents/` accelerate review and quality-gate workflows — see `.claude/CLAUDE.md` for the full list.

### API documentation viewers

Two API documentation viewers are registered in `cmd/server/main.go` when `APP_ENV != "prod"`. Both use the BCBP Solutions brand theme (purple→magenta→red gradient, Poppins font, dark/light mode toggle). Neither viewer imports from `core/` — they are pure inbound adapters.

| Handler | File | Route | Purpose |
|---------|------|-------|---------|
| `AsyncAPIHandler` | `asyncapi.go` | `GET /asyncapi` | Server-side HTML renderer for `api/asyncapi.yaml`. Parses the AsyncAPI 3.0 spec at request time, renders sorted message and schema cards with: real-time search, expand/collapse, required-field row highlights, `$ref` clickable links, example values, copy-to-clipboard, active sidebar link, deep-linking via `#schema-X.fieldName`. Messages/operations are split into separate "Published Messages" (SEND badge) and "Consumed Messages" (RECEIVE badge) sections by `components.tags.published`/`.consumed` — see Event and outbox flow above. |
| `SwaggerThemeHandler` | `swagger_theme.go` | (intercepted at `/swagger/index.css`) | Serves BCBP brand CSS overrides injected into Swagger UI by a wrapper closure in `main.go` that intercepts the `index.css` subrequest from `gin-swagger`'s wildcard handler. |
| `SwaggerInitializerHandler` | `swagger_initializer.go` | (intercepted at `/swagger/swagger-initializer.js`) | Serves a custom `swagger-initializer.js` that includes `KeepModelTogglePlugin` — preserves model collapse toggles after expand for array-type nested schemas. |

**CSS injection approach for Swagger UI:** `gin-swagger` v1.6.1 does not expose `UIConfig`. The wrapper closure in `main.go` intercepts `index.css` and `swagger-initializer.js` subrequests and short-circuits them to the theme/initializer handlers before the standard handler runs. No fork of `gin-swagger` is required.

**AsyncAPI viewer design notes:**
- No external JS/CSS runtime dependencies (CDN blocked by strict CSP in some environments). Google Fonts is the only external resource — used for Poppins.
- `api/asyncapi.yaml` is compiled into the binary via `//go:embed` (`api/embed.go`'s `AsyncAPISpec []byte`), not read from disk at runtime — the Dockerfile's distroless final stage copies only the compiled binaries, not the source tree, so a disk-read-relative-path approach 404s/500s in the deployed container. `AsyncAPIHandler` parses the embedded bytes **once**, cached in-process via `sync.Once` (`loadAsyncSpec`) for the life of the pod; `AsyncAPIYAMLHandler` (`GET /asyncapi.yaml`, the raw-spec route) serves `apispec.AsyncAPISpec` directly and needs no cache of its own — it's already an in-memory `[]byte`.
- Property ordering is lexicographic (`sortedKeys[T]`) to eliminate random map-iteration noise across page loads.
- Deep-link format: `#schema-UserProvisionedPayload.email` — hash contains `.` to signal field-level linking; HTML `id` uses `--` separator (`field--UserProvisionedPayload--email`) because `.` is invalid in element IDs.
- Messages and schemas render from `sortedKeys()` over the full `components.messages`/`components.schemas` maps, not a hardcoded name list — a prior version of `renderPage` walked a fixed `[]string{"UserProvisioned", ...}` allowlist for the main-content sections while the sidebar iterated the real map, so any message/schema not in that list (e.g. `TenantOffboarded` when it was added) got a working sidebar link to a card that never rendered. `splitMessagesByDirection` partitions the message map into published/consumed name lists once per render, reused by both the sidebar and the two Messages sections.
- Dark/light preference is persisted to `localStorage` under the key `asyncapi-theme`.
- The environment badge (DEV / STAGING / PROD) is driven by the `ENV` environment variable, independent of `APP_ENV`.

---

## Documentation assets

Architecture diagrams live as standalone Mermaid source files under `docs/architecture/mermaid/` and are embedded into this document as fenced code blocks. Each section carries a `> Source:` link.

> Source: [`docs/architecture/README.md`](docs/architecture/README.md)

```mermaid
graph LR
    subgraph sources["Documentation sources"]
        mmd["docs/architecture/mermaid/\n11 × .mmd source diagrams"]
        arch["ARCHITECTURE.md\nembeds mermaid blocks + prose"]
        claude[".claude/CLAUDE.md\ncommands · architecture · API · tests"]
        readme["README.md\nquick start · integration guide · ops"]
        asyncapi_yaml["api/asyncapi.yaml\nAsyncAPI 3.0 — iam.user.events SNS contract"]
        swagger_yaml["docs/swagger/swagger.yaml\nOpenAPI 3.0 — REST API contract (auto-generated by make swag)"]
    end

    subgraph rendered["Rendered by"]
        github["GitHub\nMarkdown + Mermaid preview"]
        ide["IDE\nMermaid Preview plugin"]
        live["mermaid.live\nonline renderer"]
        claude_ai["Claude Code\ncontext-aware assistance"]
        asyncapi_viewer["GET /asyncapi\nBCBP-branded server-side viewer\n(non-production only)"]
        swagger_ui["GET /swagger/*any\nBCBP-themed Swagger UI\n(non-production only)"]
    end

    mmd  -->|"embedded as\nfenced blocks"| arch
    arch --> github & ide
    mmd  --> live & ide
    claude --> claude_ai
    readme --> github
    asyncapi_yaml --> asyncapi_viewer
    swagger_yaml  --> swagger_ui
```

Render a diagram locally: open any `.mmd` file in VS Code with the [Mermaid Preview](https://marketplace.visualstudio.com/items?itemName=bierner.markdown-mermaid) extension, or paste into [mermaid.live](https://mermaid.live).
