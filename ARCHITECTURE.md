


# Architecture

This document describes the internal structure, dependency rules, and runtime data flows of `iam-user-profile`.

`iam-user-profile` is a **private Go service** (`github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile`, Go 1.26.6+) designed to run as a containerised microservice (3–10 replicas, HPA on CPU/memory utilization with RPS as an optional third metric) — not yet deployed to any live environment (see [`VERSIONING.md`](VERSIONING.md)). It owns the application-side user record — everything Keycloak does not own.

---

## Layer model

The service is organised in concentric Clean Architecture layers. Inner layers have **zero knowledge** of outer layers; dependencies always point inward.

> Source: [`docs/architecture/mermaid/layer-model.mmd`](docs/architecture/mermaid/layer-model.mmd)

```mermaid
graph TD
    subgraph cmd["Composition Roots  —  cmd/"]
        main["server/main.go + server/wiring.go\nwire all dependencies (wiring.go: buildGlueCodec · buildSNSPublisher)\napp pool + sysPool (BYPASSRLS from SYSTEM_DATABASE_URL)\nrouter registration + RequireJSONContentType middleware\nbackground workers: runOOOSweep · runMaintenanceSweep\nrunRLSViolationExporter · runProvisionalStaleExporter\nrunSignatureErasurePendingExporter\ngraceful shutdown order: HTTP → outbox.Stop → cancelBg → SQS → cache"]
        swagger_info["server/swagger_info.go\nSwaggo API metadata annotations"]
        reconciler["reconciler/main.go\nsignature-erasure reconciler binary\n(CronJob every 5 min — sibling of cmd/server/)\nsysPool + optional S3 replica client\nwalks users where signature_erasure_pending = true,\ncalls DeleteAllVersions on PRIMARY + REPLICA, clears the flag\nclassifies failures by error_reason label"]
    end

    subgraph adapters_in["Inbound Adapters  —  internal/adapter/inbound/"]
        http_h["http/\nUserHandler · AvailabilityHandler\nPreferencesHandler · SignatureHandler\nLLMContextHandler · InternalHandler\nAsyncAPIHandler · SwaggerThemeHandler · SwaggerInitializerHandler\nvalidation.go — respondValidationErrors · checkRateLimit · checkPresignRateLimit\nerrors.go — mustRC · unwrapDomainError\ndto.go — ErrorResponse · ValidationError · request/response DTOs"]
        consumer["consumer/\nUserEventConsumer{Handle}\n(TenantOffboarded -> ScrubTenant)\ndedup.go — skipDuplicate · ackUnknown · markProcessedInTx"]
    end

    subgraph adapters_out["Outbound Adapters  —  internal/adapter/outbound/"]
        postgres["postgres/\nUserRepository · AvailabilityRepository\nPreferencesRepository · OutboxPublisher (test-only, no schema validation)\nTxRunner · MaintenanceSweeper\nWithSysPool() on each cross-tenant repo\nSystemDSNFromEnv() (LLD §4.4)\nmigrations/ 000001-000031 (golang-migrate SQL)"]
        valkey["valkey/\nCacheAdapter (go-redis/v9)\nUser · LLMCtx · LLMPrefs · NotifPrefs keys\n(Signature key: invalidation-only) · RateLimitIncr"]
        eventbus["eventbus/\nPublisher (port.EventPublisher, takes events.Codec) · ValidatingCodec (aka SchemaValidator)\nGlueCodec (events.Codec, wired via events.WithCodec at SNS-publish\ntime — the real Glue pair, distinct from Publisher's enqueue-time codec).\nNo-op case uses platform-events' own events.NoopCodec directly (no local duplicate)"]
        s3["s3/\nObjectStore — PresignPut · PresignGet · ComputeHash · Delete\nDeleteAllVersions (paginated, primary + replica)\nWithReplica(client, bucket) — LLD §8.7 K2 CRR erasure"]
        metrics["metrics/\nbusiness.go — Enterprise Platform Observability Standard (3 tiers):\nTier 1 platform_* {domain=iam}: platform_messages_received_total · processed · failed · duplicate_messages\nTier 2 iam_*: iam_rls_violations_total{violation_type}\nTier 3 iam_user_profile_*: users_provisioned · users_deleted · availability_changes\nsignatures_uploaded · signatures_deleted · stale_idp_sync_skipped\nprovisional_users_stale (gauge) · signature_erasure_pending (gauge)\nsignature_erasure_pending_stale (gauge) · signature_erasure_failed{error_reason}\nAll carry {service,version,environment}; Tier 1 additionally {domain=iam}"]
    end

    subgraph eventschema_grp["Generated Schemas  —  internal/eventschema/"]
        eventschema["eventschema/\nJSON Schemas derived from api/asyncapi.yaml\n(make extract-schemas)"]
    end

    subgraph core["Core  —  internal/core/"]
        service["service/\nUserService · AvailabilityService\nPreferencesService · LLMContextService\nProvisioningService\nvalidator.go — ValidateDisplayName · ValidatePhone\nValidateTimezone · ValidateLocale · ValidateCredentials\nValidateOOOWindow · ValidateLLMTone\nValidateContextDocuments · ValidateTemplates\n(+ ~10 more — see validator.go)"]
        port["port/\nUserRepository · AvailabilityRepository\nPreferencesRepository · Cache\nObjectStore · EventPublisher\nProcessedEventsStore{IsProcessed,MarkProcessed} · TxRunner"]
        domain["domain/\nUser · Availability · LLMPreferences\nNotificationPreference · LLMContext\nDomainEvent · DomainError\nUserStatus · AvailabilityStatus\nUserProvisioned · UserUpdated · UserStatusChanged\nUserAvailabilityChanged · UserDeleted"]
    end

    subgraph pkg["Shared Packages  —  pkg/"]
        requestctx["requestctx/\nRequestContext{UserID, TenantID, Roles, ClientIP, UserAgent}\nWithContext · FromContext · HasRole · IsAdmin"]
    end

    subgraph tests["Tests  —  test/"]
        unit["unit/\nvalidator · user_service\navailability_service · preferences_service\nprovisioning_service · llm_context_service\ndomain · port · helpers · requestctx"]
        postgres_t["postgres/\nRLS policy enforcement (testcontainers)"]
        integration["integration/\ncross-layer tests"]
        fixtures["fixtures/\nFakeAvailabilityRepo · MockCache · FailingMockCache\nFakeTxRunner · MockContextEventPublisher\nNewUser · NewRequestContext"]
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
    http_h      --> service
    http_h      --> port
    http_h      --> requestctx
    http_h      --> metrics
    consumer    --> service
    service     --> port
    service     --> domain
    service     --> requestctx
    postgres    --> port
    postgres    --> domain
    valkey      --> port
    eventbus    --> port
    eventbus    --> eventschema
    s3          --> port
    port        --> domain
    unit        -.->|"imports"| service
    unit        -.->|"imports"| domain
    postgres_t  -.->|"imports"| postgres
    integration -.->|"imports"| http_h
    unit        -.-> fixtures
    integration -.-> fixtures
```

**Rule:** `domain` ← `port` ← `service` ← `adapter` ← `cmd`. `core/service` may also import `pkg/requestctx` (allowed by `.go-arch-lint.yml`). Nothing in `core/` imports `adapter/`. Tests import service and domain packages but are not part of the production dependency chain. Enforced in CI by `go-arch-lint`.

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
    validator(["core/service — validator.go"])

    port(["core/port"])
    domain(["core/domain"])
    eventschema(["internal/eventschema"])
    requestctx(["pkg/requestctx"])
    api(["api\nAsyncAPISpec []byte — go:embed asyncapi.yaml"])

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

    reconciler  --> postgres
    reconciler  --> s3
    reconciler  --> metrics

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
    s3          --> port
    http_h      --> metrics

    port        --> domain
```

`core/domain` is the dependency sink — it imports nothing from this module. `core/port` imports only `core/domain`. `api` (the embedded AsyncAPI spec, `api/embed.go`) is a leaf like `domain`/`requestctx` — only `adapter/inbound/http` imports it, to serve `GET /asyncapi`/`GET /asyncapi.yaml` without a disk read (see Developer tools below).

*(This diagram was previously a hand-abbreviated summary that had drifted from its own `.mmd` source — missing the `consumer`, `metrics`, and `eventschema` nodes the source already had. Re-synced to match `docs/architecture/mermaid/package-dependencies.mmd` exactly, plus the new `api` node.)*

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
        H -->> Client: 422 {"errors":[{field,code,message},...]}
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
        Note over DB: RLS enforces tenant isolation via app.* GUCs<br/>missing GUC → empty result (fail closed)
        DB -->>- SVC: rows

        opt write operation
            Note over SVC,DB: RunInTx{ UPDATE business_row + INSERT outbox_events }<br/>cache DEL after commit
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

    TX ->>+ DB: UPDATE users SET ... WHERE id=$1 AND record_version=$2
    alt record_version mismatch (0 rows affected)
        DB -->> TX: 0 rows
        TX -->> SVC: ErrVersionConflict
        SVC -->> H: 409 version_conflict
    else update succeeds
        DB -->>- TX: 1 row updated

        TX ->>+ Validator: codec.Encode(ctx, event.Type, jsonPayload) — validation only, bytes discarded
        Note over Validator: validates payload against registered JSON Schema (fail-closed).<br/>On invalid/unknown type → error → whole TX rolls back.<br/>No wire-format encoding here — Glue encoding (if GLUE_REGISTRY_NAME set)<br/>happens later, at SNS-publish time, via events.WithCodec.
        Validator -->>- TX: nil

        TX ->>+ OB: INSERT outbox_events(id, event_type, payload JSONB, tenant_id, trace_id, created_at, scheduled_at)
        Note over OB: envelope written as json.RawMessage (PgBouncer-safe JSONB — see publisher.go)
        OB -->>- TX: inserted

        TX ->>+ DB: COMMIT
        DB -->>- TX: committed
    end

    TX -->>- SVC: nil (success)

    SVC ->>+ Cache: DEL up:user:{tenant}:{user}
    Note over Cache: best-effort — short TTL self-heals on cache miss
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

    KC ->>+ EC: user.created webhook (HMAC signed)
    Note over EC: verify HMAC · dedup via processed_events · extract fields
    EC ->>+ API: POST /api/v1/internal/users<br/>{user_id, tenant_id, email, username, display_name, ...}
    API ->>+ VAL: ValidateEmail · ValidateDisplayName · ValidateUsername
    alt validation fails
        VAL -->> API: []FieldError
        API -->> EC: 422 → NACK / retry
    else passes
        VAL -->>- API: nil
        API ->>+ PROV: Provision(ctx, input)
        PROV ->>+ DB: INSERT users ... ON CONFLICT (id) DO UPDATE<br/>clears provisional=true · respects _overridden flags
        DB -->>- PROV: upserted
        PROV ->>+ DB: INSERT user_llm_preferences (defaults) ON CONFLICT DO NOTHING
        PROV ->>+ DB: INSERT user_availability (available) ON CONFLICT DO NOTHING
        PROV ->>+ OB: INSERT outbox_events(UserProvisioned) — same TX
        OB -->>- PROV: inserted
        PROV -->>- API: *domain.User
        API -->>- EC: 200 UserResponse{provisional: false}
        EC ->>+ DB: INSERT processed_events (idempotency key)
        EC -->>- KC: ACK
    end

    Note over API,DB: Subsequent Keycloak update webhooks<br/>call PATCH /internal/users/:id and apply an IdP recency guard:<br/>if event_time <= users.last_idp_sync_at → no-op, no event,<br/>iam_stale_idp_sync_skipped_total++.<br/>Otherwise: apply patch, bump last_idp_sync_at, emit UserUpdated.
```

**Lazy self-provision:** If a user calls `GET /users/:id` (self) before the inbound consumer has run, the handler creates a minimal provisional row from the trusted identity headers and seeds defaults. The inbound consumer's later `POST /internal/users` enriches it via `ON CONFLICT DO UPDATE`.

**IdP recency guard (`PATCH /internal/users/:id`):** Keycloak update webhooks carry an `event_time`. The handler compares it against `users.last_idp_sync_at` inside the same transaction — when `event_time <= users.last_idp_sync_at` the patch is a no-op: no columns change, no `UserUpdated` event is emitted, and `iam_stale_idp_sync_skipped_total` is incremented. On successful application, `last_idp_sync_at` is bumped in the same tx via `UserRepository.TouchLastIdpSync`. This makes out-of-order IdP webhook delivery order-independent — see also § Concurrency and optimistic locking.

---

## OOO with delegation

Setting OOO with a delegate is a **two-service, ordered write** coordinated by the Delegation service. User Profile is written first — this ordering guarantees no `DelegationStarted` event without a matching availability record.

> Source: [`docs/architecture/mermaid/ooo-delegate-flow.mmd`](docs/architecture/mermaid/ooo-delegate-flow.mmd)

```mermaid
sequenceDiagram
    participant User
    participant DEL as Delegation Service
    participant UPAvail as PUT /internal/users/:id/availability
    participant AvailSVC as AvailabilityService
    participant UserSVC as UserService (delegate check)
    participant DB as PostgreSQL

    User ->>+ DEL: POST /delegations {delegate_id, ooo_from, ooo_until}
    Note over DEL: pre-flight: validate delegate active + same tenant

    alt delegate invalid
        DEL -->> User: 422 invalid_delegate
    else valid
        DEL ->>+ UPAvail: PUT /internal/users/:id/availability<br/>{status:ooo, ooo_from, ooo_until, delegate_id}
        UPAvail ->>+ AvailSVC: SetAvailability(...)
        AvailSVC ->>+ UserSVC: FindByID(delegate_id) — defence-in-depth re-validation
        alt delegate raced to inactive
            UserSVC -->> DEL: 422 invalid_delegate
            DEL -->> User: 422
        else still active
            UserSVC -->>- AvailSVC: *domain.User (active)
            AvailSVC ->>+ DB: RunInTx{ UPSERT user_availability · INSERT outbox_events(UserAvailabilityChanged) }
            DB -->>- AvailSVC: committed
            AvailSVC -->>- UPAvail: *domain.Availability
            UPAvail -->>- DEL: 200 AvailabilityResponse
            Note over DEL: ONLY now commits delegation row
            DEL ->>+ DB: RunInTx{ INSERT delegations · INSERT outbox_events(DelegationStarted) }
            DB -->>- DEL: committed
            DEL -->>- User: 201 DelegationResponse
        end
    end

    Note over AvailSVC,DB: Inbound-delegate sweep — runs on soft-delete AND on status→disabled<br/>UPDATE user_availability SET delegate_id = NULL<br/>WHERE tenant_id = X AND delegate_id = target RETURNING user_id,<br/>then per delegator: emit UserAvailabilityChanged + DEL up:user:{tenant}:{delegator}
```

### Inbound-delegate sweep

When a user is soft-deleted **or** transitions to `status = disabled`, they must no longer serve as anyone else's delegate. The provisioning service runs a sweep in the same transaction:

```sql
UPDATE user_availability
   SET delegate_id = NULL
 WHERE tenant_id = $1 AND delegate_id = $2
RETURNING user_id;
```

For each returned `user_id` (the delegator whose delegate just went away) the service emits a `UserAvailabilityChanged` event via the outbox and invalidates the delegator's cache entry (`DEL up:user:{tenant}:{delegator}`). This guarantees dashboards and downstream authZ never observe a dangling `delegate_id` pointing at an inactive or deleted user, and it converges without requiring the Delegation service to reconcile.

---

## Signature flow

Signature upload uses a three-phase flow: the client uploads directly to S3 (no proxying through this service), and the service performs server-side SHA-256 verification before persisting the object key.

> Source: [`docs/architecture/mermaid/signature-flow.mmd`](docs/architecture/mermaid/signature-flow.mmd)

```mermaid
sequenceDiagram
    participant Client
    participant API1 as POST /users/:id/signature
    participant S3 as AWS S3
    participant API2 as PUT /users/:id/signature
    participant VAL as service/validator.go
    participant SVC as UserService
    participant DB as PostgreSQL

    Note over Client,S3: Phase 1 — Request presigned upload URL
    Client ->>+ API1: POST {content_type: "image/png"}
    Note over API1: rate limit 10/burst · authZ: self or admin
    API1 ->>+ S3: CreatePresignedPutObjectRequest (TTL 300s)
    S3 -->>- API1: presigned URL
    API1 -->>- Client: {upload_url, object_key, expires_in_seconds: 300}

    Note over Client,S3: Phase 2 — Direct S3 upload (no proxy)
    Client ->>+ S3: HTTP PUT {upload_url}  body: image bytes
    S3 -->>- Client: 200 OK

    Note over Client,DB: Phase 3 — Confirm and store
    Client ->>+ API2: PUT {object_key, signature_image_hash, expected_version}
    API2 ->>+ VAL: ValidateSignatureHash — 64 lowercase hex chars
    API2 ->>+ VAL: ValidateSignatureKey  — must start with {tenantID}/
    alt validation fails
        VAL -->> Client: 422 {"errors":[...]}
    else passes
        API2 ->>+ S3: GetObject(object_key) → stream SHA-256
        S3 -->>- API2: serverHash
        alt serverHash ≠ clientHash
            API2 -->> Client: 422 hash_mismatch
        else hashes match
            API2 ->>+ SVC: GetUserForSignatureUpdate(objectKey, hash)
            SVC ->>+ DB: UPDATE users SET signature_key, signature_image_hash
            DB -->>- SVC: updated
            SVC -->>- API2: *domain.User
            API2 -->>- Client: 200 {user_id, signature_key, signature_image_hash}
        end
    end
```

### GDPR erasure — two-stage reconciler pattern

Signature deletion is split across two commits to guarantee crash-safe, at-least-once erasure of every S3 object version:

**Stage 1 — synchronous soft-delete (`ProvisioningService.SoftDelete`):** the delete transaction flips `users.signature_erasure_pending = true` (durable marker) alongside the status change and outbox event. **No best-effort S3 delete is performed inline** — this eliminates the previous race where a failing S3 call left dangling versions.

**Stage 2 — asynchronous reconciler (`cmd/reconciler/`, CronJob every 5 min):** walks the pending set, and for each row calls `ObjectStore.DeleteAllVersions(objectKey)` — which pages `ListObjectVersions` and issues `DeleteObjects` in batches until no versions or delete markers remain. On success, `signature_erasure_pending` is cleared. Failures leave the flag set for retry on the next run and increment `iam_signature_erasure_failed_total`; the pending gauge `iam_signature_erasure_pending` tracks backlog depth.

---

## Cache strategy

All reads go through Valkey first. Write paths invalidate after commit. Short TTLs with jitter prevent thundering-herd cache stampedes.

> Source: [`docs/architecture/mermaid/cache-strategy.mmd`](docs/architecture/mermaid/cache-strategy.mmd)

```mermaid
flowchart TD
    subgraph keys["Cache Key Namespace (Valkey)"]
        k1["up:user:{tenant}:{user}  →  Profile + Availability JSON  TTL: 300s ± 30s"]
        k2["up:llmctx:{tenant}:{user}  →  LLM context projection  TTL: 300s ± 30s"]
        k3["up:llmprefs:{tenant}:{user}  →  LLMPreferences JSON  TTL: 300s ± 30s"]
        k4["up:notif:{tenant}:{user}  →  NotifPrefs array  TTL: 300s ± 30s"]
        k5["up:sig:{tenant}:{user}  →  invalidation-only\n(signature in k1; DEL on write to pre-evict if ever cached)"]
    end

    subgraph read["Read Path"]
        R1([GET /users/:id]) --> R2{Cache hit?}
        R2 -- yes --> R3[Return from cache]
        R2 -- no  --> R4[SELECT from DB — RLS scoped]
        R4 --> R5[Back-fill cache with jitter]
        R5 --> R6[Return entity]
    end

    subgraph batch["Batch Read  POST /users/batch\n(20 req/s · burst 5 per caller)"]
        B1([MGET all N keys — 1 round-trip]) --> B2{Any misses?}
        B2 -- no  --> B3[Return all from cache]
        B2 -- yes --> B4[SELECT WHERE id = ANY misses — 1 query]
        B4 --> B5[Back-fill misses · Return in request order]
    end

    subgraph write["Write / Invalidation"]
        W1([PATCH/PUT]) --> W2[RunInTx — UPDATE + outbox INSERT]
        W2 --> W3{Committed?}
        W3 -- no  --> W4[No cache op — error returned]
        W3 -- yes --> W5[DEL cache keys — best-effort]
        W5 --> W6[Next read repopulates]
    end
```

**Key invariants:**
- Tenant is part of every cache key — no cross-tenant data accessible via cache
- Cache unavailability degrades latency, not correctness — all reads fall back to DB
- Jitter (±30 s) prevents cache stampede on deployment restarts

**Fan-out invalidation — inbound-delegate sweep.** When a user is soft-deleted or transitions to `status = disabled`, the delegate sweep clears `user_availability.delegate_id = NULL` for every delegator that pointed at them, and issues `DEL up:user:{tenant}:{delegator}` per affected `user_id` returned by the `RETURNING` clause. This is the only cache-invalidation path in the codebase that mutates keys for users other than the request target — every other write path invalidates only the target user's own keys.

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
    participant SNS as AWS SNS  iam-user-events
    participant SQS as AWS SQS (subscriber)
    participant Consumer as Downstream Consumer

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
        SVC ->>+ OB: INSERT outbox_events(<br/>  id           UUID v7,<br/>  event_type   VARCHAR,<br/>  payload      JSONB  — plain JSON envelope + metadata,<br/>  tenant_id    UUID,<br/>  trace_id     TEXT,<br/>  created_at   TIMESTAMPTZ  NOW(),<br/>  scheduled_at TIMESTAMPTZ  NOW()<br/>)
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
                Note over Codec: GlueCodec: prepend 18-byte Glue header<br/>[0x03][0x00][16-byte schema version UUID (big-endian)]<br/>schemaVersionID resolved ONCE at startup by definition<br/>(glue:GetSchemaByDefinition with the embedded schema — never "latest",<br/>no refresher, no per-event Glue call).<br/>Schema names are PascalCase (UserProvisioned, UserUpdated, UserStatusChanged,<br/>UserAvailabilityChanged, UserDeleted) — the event_type string<br/>IS the Glue schema name, no translation (LLD rev 0.46).<br/>NoopCodec: pass-through (dev/test — GLUE_REGISTRY_NAME unset)<br/>Applied transiently before publish — never written back to outbox_events.
                Codec -->> Runner: (encoded bytes, schemaID)
                Runner ->>+ SNS: Publish(<br/>  TopicArn: iam-user-events,<br/>  Message: JSON envelope,<br/>  MessageAttributes: {EventType, TenantID, Source, EventID, Subject}<br/>)
                SNS -->>- Runner: MessageID

                Runner ->>+ OB: UPDATE outbox_events<br/>SET published_at = now()<br/>WHERE id = $1
                OB -->>- Runner: marked published

                alt publish fails (network / SNS unavailable)
                    Runner ->> OB: increment attempts<br/>retry up to OUTBOX_MAX_ATTEMPTS (5)
                    Note over Runner: exponential backoff with jitter<br/>after max attempts → dead-letter alert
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
```

**Published event types:**

`tenant_id` is carried by the envelope, **not** the data. `data.tenant_id` never appears — use `envelope.tenant_id` as the authoritative tenant identifier.

| Type (`event_type` on the wire, IS the Glue schema name) | Data key fields | Key consumers |
|------|--------------------|---------------|
| `UserProvisioned` | `user_id, email, username` | Audit, AuthZ cache warmup |
| `UserUpdated` | `user_id, changed_fields[], email?, status?` | Audit, AuthZ enrichment |
| `UserStatusChanged` | `user_id, previous_status, new_status` | Delegation Service (`delegation-cascade-q`) — precise SNS-level filter, no consumer-side guard needed |
| `UserAvailabilityChanged` | `user_id, status, delegate_user_id?` | Workflow Service, AuthZ |
| `UserDeleted` | `user_id` | Audit, AuthZ, Workflow safety-net |

**Schema name convention.** `event_type` is PascalCase on the wire, used verbatim as the Glue Schema Registry schema name — no translation layer, matching the HLD's Event Catalog (§9.4) and every sibling IAM service (`iam-delegation`'s `DelegationStarted`, `iam-realm-provisioner`'s `TenantOffboarded`, etc.). Migrated from dot-notation (`user.provisioned`, ...) while this service was still undeployed — the old `domain.GlueSchemaName(eventType)` mapping function was removed; see CHANGELOG.md and LLD rev 0.46. If a new event is added, its PascalCase constant in `internal/core/domain/events.go` is the only name to register — in `eventschema.ByEventType` (`internal/eventschema/schemas.go`) and `api/asyncapi.yaml`.

**Consumed event types:**

This service is a producer for the five events above and, separately, a **consumer** for exactly one event on a different topic (`iam.tenant.events`, owned by the Realm Provisioner — LLD §7.1). The two directions are unrelated topics/registries and are kept visually distinct: `api/asyncapi.yaml` tags every message and operation `published` or `consumed` via `components.tags`, and the `GET /asyncapi` viewer renders them as separate "Published Messages" / "Consumed Messages" sections rather than one undifferentiated list (see Developer tools below).

| Type (`EventType` SNS attribute) | Producer | Queue this service owns | Data key fields | Drives |
|------|------|------|--------------------|---------------|
| `TenantOffboarded` | Realm Provisioner | `tenant-lifecycle-user-profile-q` (DLQ `-dlq`) | `tenant_id` | Tenant-wide GDPR PII scrub (LLD §8.7a) — per-user `SoftDelete` for every active user, idempotent via `processed_events`; emits one `UserDeleted` per user plus J1 `UserAvailabilityChanged` for cleared delegators (≤ 2N events) |

Canonical schema ownership for `TenantOffboarded` sits with the Realm Provisioner's own AsyncAPI spec, not this repo — the `TenantOffboardedEnvelope`/`TenantOffboardedPayload` schemas in `api/asyncapi.yaml` are this service's consumer-side documentation and must be kept in sync with the upstream contract manually; they deliberately do not extend `EventEnvelopeBase` (whose `type` enum is scoped to this service's own `user.*` events) for that reason.

**Consumer contract — events are informational, not authorization grants**

Events describe what happened in this service at the time they were published. They are **not** an authorization mechanism and must not be treated as one.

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
    subgraph request["Per-request middleware"]
        panic["PanicRecovery\n· defer recover()\n· log panic + stack\n· OTel error annotation\n· http_panic_total\n· return 500 JSON"]
        reqid["RequestID\n· read or generate UUID\n· echo X-Request-ID"]
        trace["Tracing\n· extract W3C traceparent\n· start OTel HTTP span\n· echo X-Trace-ID"]
        metrics["Metrics\n· http_active_requests +1\n· defer: duration, sizes, status class"]
        logging["Logging\n· defer: http_request log\n· sanitize headers (≤256 bytes)"]
    end

    subgraph prom["Prometheus  →  /metrics"]
        p1["http_requests_total"]
        p2["http_request_duration_seconds"]
        p3["http_request/response_size_bytes"]
        p4["http_active_requests"]
        p5["http_panic_total"]
        p6["build_info{service,version} = 1"]
        p7["iam_stale_idp_sync_skipped_total\n(PATCH /internal/users skipped\nbecause event_time <= last_idp_sync_at)"]
        p8["iam_provisional_users_stale\n(gauge — provisional=true rows\nolder than freshness threshold)"]
        p9["iam_signature_erasure_pending\n(gauge — rows with\nsignature_erasure_pending = true)"]
        p10["iam_signature_erasure_failed_total\n(reconciler S3 DeleteAllVersions failures)"]
        p11["iam_rls_violations_total{violation_type}\n(scraped from rls_violation_log\nby runRLSViolationExporter — 5m interval)"]
    end

    subgraph otel["OpenTelemetry  →  Tempo"]
        ot1["HTTP server span\n· service.name = iam-user-profile\n· attributes: method, route,\n  status_code, user_id, tenant_id"]
        ot2["OTLP/gRPC → OTel Collector → Tempo"]
    end

    subgraph logs["Structured Logs  →  Loki"]
        l1["http_request\nInfo(2xx) · Warn(4xx) · Error(5xx)\nfields: method, route, status,\nduration_ms, trace_id, request_id"]
        l2["input_validation_failed\nWarn — field, code, user_id, tenant_id, trace_id\nNO PII values"]
        l3["panic recovered\nError — stack, route, trace_id, duration_ms"]
    end

    metrics --> p1 & p2 & p3 & p4
    panic   --> p5
    trace   --> ot1 --> ot2
    logging --> l1
    panic   --> l3
```

**Validation log invariant:** `input_validation_failed` log entries contain only `field` and `code` — never the submitted value. This prevents PII (phone numbers, email addresses, display names) from appearing in log aggregators.

**Business metrics — Enterprise Platform Observability Standard (see `internal/adapter/outbound/metrics/business.go`):**

All metrics carry `{service, version, environment}` const labels (injected centrally via `gincommonLabels()`). The `/metrics` endpoint is served via `promhttp.HandlerFor(gincommon.MetricsRegisterer(), ...)`.

**Tier 1 — `platform_*` (cross-domain, additionally carries `domain="iam"`):**
- `platform_messages_received_total{queue, event_type}` — inbound SQS messages before dedup/dispatch. Emitted by `handleWithMetrics` in `consumer/dedup.go` for all consumers.
- `platform_messages_processed_total{queue, event_type}` — handler completed successfully (incl. forward-compat acks).
- `platform_messages_failed_total{queue, event_type, reason}` — handler error; `reason="handler_error"`.
- `platform_duplicate_messages_total{queue, event_type}` — IDEMP-4 dedup hit; supersedes legacy Tier 3 counter during parallel-emit window.

**Tier 2 — `iam_*` (domain-shared):**
- `iam_rls_violations_total{violation_type}` — scraped from `rls_violation_log` every 5 min by `runRLSViolationExporter`.

**Tier 3 — `iam_user_profile_*` (service-specific):**
- `iam_user_profile_stale_idp_sync_skipped_total` — `PatchIdentity` skipped because `event_time <= last_idp_sync_at`.
- `iam_user_profile_provisional_users_stale` — gauge of `provisional=true` rows past freshness threshold.
- `iam_user_profile_signature_erasure_pending` — gauge of rows with `signature_erasure_pending=true`. Populated by `runSignatureErasurePendingExporter` (sysPool) and the reconciler.
- `iam_user_profile_signature_erasure_pending_stale` — gauge of rows whose flag exceeds the 15-min SLA. Non-zero is a stuck-reconciler signal.
- `iam_user_profile_signature_erasure_failed_total{error_reason}` — reconciler failures by `error_reason ∈ {list_error, delete_primary, delete_replica, clear_flag}`.

**Alert rules** (both `deploy/monitoring/app-alerts.yml` and `deploy/helm/templates/prometheusrule.yaml`):
- `IAMUserProfileConsumerHandlerFailing` — `rate(platform_messages_failed_total[5m]) > 0` for 5 min (warning).
- `IAMUserProfileConsumerNotProcessing` — messages received but none processed for 10 min (critical).
- HTTP error-rate alerts use `status_class="5xx"` (the label platform-gincommon v1.3.0 emits; NOT `status=~"5.."`).
- GDPR/compliance alerts on signature erasure gauges and `iam_rls_violations_total` remain unchanged.

### sysPool architecture (LLD §4.4)

The server maintains **two** `*pgcommon.Pool` instances:

- `pool` — the RLS-enforced app pool, GUC-injected via `pgcommon.GUCSetFromContext`. Built from `pgcommon.ConfigFromEnv()` (env-driven `PGBouncerMode`, pool sizing, slow-query threshold). Used for every tenant-scoped request path.
- `sysPool` — a BYPASSRLS pool built from `SYSTEM_DATABASE_URL` via `pgadapter.SystemPoolConfig` (`PGBouncerMode: true` forced unconditionally — the sysPool still routes through PgBouncer in production even without `GUCProvider`). Used ONLY by:
  - `AvailabilityRepository.ResetExpiredOOOAtomic` (OOO expiry sweep).
  - `UserRepository.ListSignatureErasurePending` / `ClearSignatureErasurePending` / `CountSignatureErasurePending` / `CountSignatureErasurePendingStale`.
  - `MaintenanceSweeper.CountProvisionalStale`.

In production `SYSTEM_DATABASE_URL` must target a `BYPASSRLS` role (`user_profile_migrator` or the compliance `admin_readonly` role provisioned in `000001_schema.up.sql`). In dev it falls back to `DATABASE_URL` with a startup warning; cross-tenant queries then return 0 rows under RLS.

### Cross-region GDPR erasure (LLD §8.7 K2)

`ObjectStore.WithReplica(client, bucket)` attaches a secondary S3 client + bucket for the CRR replica. `DeleteAllVersions` sweeps both primary and replica; failures on the replica are wrapped with a `"replica bucket %q:"` prefix so the reconciler classifies by `error_reason=delete_replica`. Configured via `S3_REPLICA_BUCKET` / `S3_REPLICA_REGION` env vars; wired into the deployment and the signature-erasure CronJob templates. IAM policy adds `SignatureReplicaListForGDPRErasure` + `SignatureReplicaDeleteForGDPRErasure` SIDs scoped to the replica bucket ARN with a `GDPRErasureReplica` tag condition.

---

## Row-Level Security (RLS) and GUC injection

Every SQL query runs with `app.user_id` and `app.tenant_id` GUC parameters injected by the pgx pool. PostgreSQL RLS policies use these parameters to enforce tenant isolation at the database layer — a missing or wrong GUC fails closed (empty result, not error).

> Source: [`docs/architecture/mermaid/rls-guc-flow.mmd`](docs/architecture/mermaid/rls-guc-flow.mmd)

```mermaid
sequenceDiagram
    participant MW as GUCBridgeMiddleware
    participant RC as requestctx.RequestContext
    participant GUC as pgcommon.GUCSet
    participant Pool as pgx Pool
    participant DB as PostgreSQL (RLS)

    MW ->>+ RC: requestctx.FromContext(ctx)
    RC -->>- MW: {UserID, TenantID, Roles, ClientIP, UserAgent}
    MW ->> GUC: g.UserID = rc.UserID.String()
    MW ->> GUC: g.TenantID = rc.TenantID.String()
    MW ->> GUC: pgcommon.WithGUCSet(ctx, g)

    Note over Pool,DB: On every SQL query

    Pool ->>+ DB: SET LOCAL app.user_id   = '{userID}'
    Pool ->>+ DB: SET LOCAL app.tenant_id = '{tenantID}'
    Pool ->>+ DB: SELECT / UPDATE / INSERT (your query)
    Note over DB: RLS POLICY USING<br/>(tenant_id = current_setting('app.tenant_id')::uuid)<br/>enforces tenant isolation at DB layer<br/>fails closed — missing GUC → empty result
    DB -->>- Pool: rows (tenant-scoped)
```

**RLS policies on all tables:**
```sql
-- users table (example)
ALTER TABLE users ENABLE ROW LEVEL SECURITY;

CREATE POLICY tenant_isolation ON users
    USING (tenant_id = current_setting('app.tenant_id', true)::uuid);
```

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

Intentional exception: `AvailabilityRepository.ResetExpiredOOO`/`ResetExpiredOOOAtomic` and their forward-direction counterpart `ActivatePendingOOOAtomic` (cross-service future-OOO bug fix — activates a row once `ooo_from` is reached, deferred there by `SetAvailability`'s future-`ooo_from` guard) use `sysPool` (`*pgxpool.Pool`, not `*pgcommon.Pool`) to execute a cross-tenant OOO sweep — they deliberately bypass RLS. This is the **only** sanctioned bypass in the codebase. All other repository methods must go through the GUC-injecting `pgcommon.Pool`. The service-layer methods `SweepExpiredOOO`/`ActivatePendingOOO` wrap these repo calls and emit a `UserAvailabilityChanged` event per affected row; `runOOOSweep` in `main.go` calls both — `availSvc.ActivatePendingOOO(ctx)` then `availSvc.SweepExpiredOOO(ctx)` — on the same ticker each tick. `ActivatePendingOOOAtomic`'s single `UPDATE` also handles the "missed window" edge case (the service was down through an entire OOO window) by clearing the stale scheduling fields instead of activating a window that's already closed — see `000002_ooo_activation_sweep_index` and `port.OOOActivator`.

**Migration 000024 — hardened RLS violation logging.** The `rls_check_tenant` trigger function was rewritten as `STRICT` with an explicit `search_path` (locks lookups to `pg_catalog` and prevents object-shadowing attacks) and now distinguishes two violation types when writing to `rls_violation_log`:

| `violation_type` | Meaning |
|---|---|
| `missing_guc` | `current_setting('app.tenant_id', true)` returned NULL — the request path did not run `GUCBridgeMiddleware` (or an equivalent) before touching a tenant-scoped table |
| `tenant_mismatch` | GUC value did not match the row's `tenant_id` — cross-tenant access attempt |

`rls_violation_log` gained columns `user_id`, `session_role`, `client_addr`, `application_name`, and `query_text` alongside the existing `tenant_id` and `table_name`, giving operators the full audit trail needed to attribute a violation to a specific caller. The `runRLSViolationExporter` goroutine in `cmd/server/main.go` polls this table every 5 minutes and increments `iam_rls_violations_total{violation_type}` by the delta observed since the last scrape.

---

## Concurrency and optimistic locking

All mutable responses include `record_version` (monotonic counter, not a timestamp). Writers must pass back the version they last read as `expected_version`. A mismatch returns `409 version_conflict` with the current version so the caller can re-read and retry.

```sql
-- Repositories UPDATE only the changed columns; touch_row() trigger bumps
-- record_version + updated_at (guarded by OLD.* IS DISTINCT FROM NEW.*).
UPDATE users
   SET display_name = $1
 WHERE id = $2 AND record_version = $3;
-- 0 rows affected → application returns 409 version_conflict
```

**When to use optimistic locking:**

| Scenario | Recommended |
|----------|------------|
| User editing their own profile (profile form) | Pass `expected_version` — prevents silent overwrites on double-submit |
| System/event-driven updates (IdP sync) | Omit `expected_version` — last-writer-wins acceptable |
| OOO window with delegate | Pass version — concurrent OOO updates must be serialised |
| Notification preferences (low contention) | Omit — last-writer-wins acceptable |

**IdP recency guard — second layer of order-independence.** `record_version` protects against concurrent user-driven edits, but Keycloak update webhooks are pushed at-least-once and can arrive out of order — an older webhook can land after a newer one. To prevent an older event from clobbering fresher data, `ProvisioningService.PatchIdentity` reads `users.last_idp_sync_at` in the same transaction and compares it to the incoming `event_time`. If `event_time <= last_idp_sync_at`, the patch is silently skipped (no columns change, no `UserUpdated` event, `iam_stale_idp_sync_skipped_total++`); otherwise the fields are applied and `last_idp_sync_at` is bumped to `event_time` via `UserRepository.TouchLastIdpSync` inside the same tx. This layer is orthogonal to `record_version` — user-driven writes still take the version path, while IdP-driven writes are ordered by `event_time`.

---

## Failure domains

| Component | Failure mode | Impact | Fallback |
|-----------|-------------|--------|----------|
| **Valkey cache** | Unreachable | Read latency increases; write DEL skipped | All reads fall through to PostgreSQL; short TTL self-heals |
| **SNS / outbox runner** | SNS unreachable | Events queued in `outbox_events`, not published | Retry up to `OUTBOX_MAX_ATTEMPTS`; DLQ alert after max |
| **Outbox runner (in-process)** | API traffic spike starves runner goroutine | Event publishing backlog grows; `outbox_events` rows accumulate but are not lost | `outbox_events` is durable — events publish when CPU recovers; alert on `published_at IS NULL AND created_at < now() - interval '2m'` |
| **Outbox runner (in-process)** | SNS latency spike starves request handlers | Handler p99 latency increases while outbox goroutine holds CPU during blocking SNS calls | `OUTBOX_BATCH_SIZE` caps per-cycle work; long-term mitigation: extract runner to a separate worker deployment |
| **S3** | Unreachable on presign | Handler returns 5xx | Client retries; presigned URL generation is stateless |
| **S3** | Unreachable on hash compute | 500 on confirm | Client retries PUT /signature after S3 recovers |
| **OTel Collector** | Unreachable | Spans not exported to Tempo | Traces get valid IDs but are not persisted; metrics and logs unaffected |
| **PostgreSQL** | Unreachable | All handlers return 5xx | HPA + pod readiness probe; `/readyz` returns 503 to shed load |
| **Panic in handler** | Any panic | `PanicRecovery` returns 500 JSON | Recorded in metrics and log; other in-flight requests unaffected |
| **Valkey cache (corrupt entry)** | Mismatched schema version or truncated write leaves an undecodable entry | Without defensive eviction: `GetUser` would return 500 instead of falling back to DB | All cache-read paths evict the corrupt key on decode failure and fall through to PostgreSQL; a `Warn` is emitted through the injected `port.Logger` (gincommon-backed in production; a nil logger is a no-op, never a stdlib `slog` fallback) |
| **Maintenance sweep** | Daily background job fails | `processed_events` and `rls_violation_log` accumulate; outbox published rows grow | Log alert on `maintenance sweep error`; tables self-limit via partial indexes; no correctness impact |
| **Signature erasure reconciler** (`cmd/reconciler/`) | CronJob unschedulable / S3 unreachable | Rows with `signature_erasure_pending = true` accumulate; deleted users retain S3 signature versions until reconciler catches up | `signature_erasure_pending` is the durable marker — failures leave the flag set and the next run retries; alert on `iam_signature_erasure_pending` gauge or `iam_signature_erasure_failed_total` rate |
| **RLS violation exporter** (`runRLSViolationExporter`) | Goroutine crashes or DB read fails | `iam_rls_violations_total` counter stalls (does not decrement) — dashboards go silent, not wrong | `rls_violation_log` is durable; next successful scrape emits accumulated delta; no data loss |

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
| Validation errors never log PII | `respondValidationErrors` logs `field` and `code` only — message field excluded from log |
| Signature tenant scope | `ValidateSignatureKey` enforces `{tenantID}/` prefix before any S3 call |
| Username always lowercase | Handler normalises with `strings.ToLower` before `ValidateUsername` runs |
| Idempotent provisioning | `INSERT ... ON CONFLICT (id) DO UPDATE` — safe to replay Keycloak webhooks |
| OOO delegate ordering | User Profile write succeeds before the Delegation service commits delegation — no orphan `DelegationStarted` |
| Presigned URL not cached | Approver service must fetch a fresh URL per render — TTL 300 s |
| Optimistic lock version is monotonic | DB trigger increments `record_version`; application never sets it directly |
| `payload.tenant_id` never present in events | `domain/events.go` comment + AsyncAPI `components/schemas` note; `envelope.tenant_id` is authoritative — payload structs intentionally omit it to eliminate mismatch risk |
| GUC context required for tenant-scoped repository calls | All code paths outside `GUCBridgeMiddleware` (SQS consumer, cron) must check `pgcommon.GUCSetFromContext(ctx)` before calling tenant-scoped repos; `ResetExpiredOOO`/`ActivatePendingOOOAtomic` are the only sanctioned bypasses (both use `sysPool`) |
| Batch rate limiting is per caller, not per process | `perUserLimiter` in `user_handler.go` — `get(userID)` returns an independent `*rate.Limiter` per `x-user-id`; idle entries are evicted after 1 hour when the map exceeds 10 000 entries. User A exhausting their bucket has zero effect on user B |
| Events are informational, not authorization grants | Consumers must re-read authoritative state from User Profile (or their own storage) before making decision-critical access-control changes; event payloads are at-least-once, point-in-time snapshots |
| ValidatingCodec (aka SchemaValidator) is fail-closed | `ValidatingCodec.Encode` returns an error for any event type not registered in `eventschema.ByEventType` at startup — the event is never enqueued. Prevents silent publishing of schema-less events. |
| SoftDelete is idempotent | `ProvisioningService.SoftDelete` returns `nil` when the user is not found — Keycloak may retry `UserDeleted` events after the row is already gone; treating not-found as success prevents event-processing loops. |
| Soft-deleted users are visible via FindByID and FindManyByIDs | `user_repository.go` — no `status != 'deleted'` filter; callers receive `status: "deleted"` rows (LLD §5.4) |
| `touch_row()` only bumps `record_version` when data actually changes | `WHEN (OLD.* IS DISTINCT FROM NEW.*)` guard on the trigger — no-op UPDATE leaves `record_version` unchanged; prevents spurious event publishing on idempotent writes |
| IdP recency guard on `PATCH /internal/users/:id` | `ProvisioningService.PatchIdentity` — event_time <= `users.last_idp_sync_at` short-circuits the patch (no columns, no event, `iam_stale_idp_sync_skipped_total++`); orthogonal to `record_version`, protects against out-of-order Keycloak webhooks |
| GDPR signature erasure is crash-safe | `SoftDelete` only flips `signature_erasure_pending = true`; `cmd/reconciler/` calls `DeleteAllVersions` (paginated `ListObjectVersions` + `DeleteObjects` loop) and clears the flag on success — a failed reconciler run leaves the flag set for retry on the next run |
| No dangling `delegate_id` after user goes inactive | Inbound-delegate sweep on soft-delete and status→disabled: `UPDATE user_availability SET delegate_id = NULL … RETURNING user_id`, then `UserAvailabilityChanged` per delegator + `DEL up:user:{tenant}:{delegator}` |
| Glue schema names are PascalCase, no translation layer | `domain.EventUser*` constants (`internal/core/domain/events.go`) are PascalCase and used verbatim as the Glue schema name — `GlueCodec` fetches schema version IDs at startup keyed directly by event type; any new event type only needs one registration (`eventschema.ByEventType`) |

---

## Deployment

### Container image — two binaries

The `Dockerfile` builds and copies **two** entrypoints into the distroless final image:

| Binary | Path in image | Purpose |
|---|---|---|
| `iam-user-profile` | `/iam-user-profile` (image `ENTRYPOINT`) | HTTP server (`cmd/server`) — long-running, serves the public/internal REST API, runs the outbox runner, the SQS consumer, and five background sweepers (`runOOOSweep`, `runMaintenanceSweep`, `runRLSViolationExporter`, `runProvisionalStaleExporter`, `runSignatureErasurePendingExporter`) |
| `reconciler` | `/reconciler` | Single-purpose signature-erasure reconciler (`cmd/reconciler`) — one-shot, invoked by the signature-erasure K8s CronJob every 5 minutes (LLD §8.7 K2, §11.1 erasure SLA) |

Two-stage Dockerfile: a Go builder stage (base image pinned to a SHA digest, tracked in `.docker-digests` and updated via `make pin-base-images`) compiles both binaries with `CGO_ENABLED=0`, the runtime stage is `gcr.io/distroless/static-debian12:nonroot` (no shell, no package manager, runs as non-root, `EXPOSE 8080 9090`). The deployed container copies only the two compiled binaries, never the source tree — which is why `api/asyncapi.yaml` must be compiled in via `//go:embed` rather than read from disk at runtime (see Developer tools below).

### Helm chart

`deploy/helm/` renders a single `Deployment` for the server plus one `CronJob` for the reconciler, sharing the same image — the CronJob's container overrides `command: ["/reconciler"]` (the image's default entrypoint is the server binary).

| Setting | Value | Notes |
|---|---|---|
| Replicas | 3–10 | HPA on CPU (70%) + memory (75%) utilization, `targetRPSPerReplica: 500` as an optional third metric |
| PodDisruptionBudget | `minAvailable: 2` | requires `replicaCount >= 3` |
| `terminationGracePeriodSeconds` | 75 s | 30 s HTTP drain + 30 s outbox drain + 15 s buffer — see the shutdown-order note in Failure domains |
| `startupProbe` | `GET /healthz`, 24 × 5 s = 120 s budget | covers the migration window on cold start; liveness/readiness take over once it passes |
| `livenessProbe` / `readinessProbe` | `GET /healthz` (15 s period) / `GET /readyz` (10 s period) | `startupProbe` owns the initial delay for both |
| `/metrics` | separate `service.metricsPort` (9090), separate `http.Server` from the API port | lets a NetworkPolicy grant the monitoring namespace scrape access without also granting it reach to the tenant-facing API surface — mirrors `iam-org-membership`'s and `iam-tender-acl`'s identical split |

**CronJob** — one, unlike the multi-job pattern some sibling IAM services use, since signature erasure is this service's only scheduled reconciliation work (the OOO sweep and the other four background exporters run as in-process goroutines inside the long-running server instead, see Observability stack):

| CronJob | Schedule | Purpose |
|---|---|---|
| `<release>-signature-erasure` | `*/5 * * * *` (`signatureErasure.schedule`) | LLD §8.7 K2 / §11.1 erasure SLA: lists `users` rows with `signature_erasure_pending=true` (batches of `signatureErasure.batchSize`, default 100), deletes every S3 object version + delete marker for each user's signature key — and the CRR replica bucket's versions too when `signatureErasure.replicaBucket` is set, since S3 does not replicate version-specific deletes — then clears the flag on confirmed erasure |

`concurrencyPolicy: Forbid` (never two runs overlapping) and `activeDeadlineSeconds: 360` mirror the reconciler's own ~5-minute client-side context timeout, so a hung run cannot outlive its schedule and pile up; `signatureErasure.enabled: false` skips rendering the CronJob entirely (e.g. local dev, where GDPR erasure is out of scope). Dedicated `resources` (CPU 100m/500m, memory 128Mi/256Mi) are set separately from the server `Deployment`'s.

Pod AWS access (SNS/SQS/S3/Glue) is via the ServiceAccount's IRSA annotation (`eks.amazonaws.com/role-arn`) when configured; falls back to `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` env vars otherwise. `deploy/iam/` documents the reference IAM policy — notably the `s3:ListBucketVersions`/`s3:DeleteObjectVersion`/`s3:GetObjectVersion` SIDs the erasure reconciler needs that a plain read/write signature policy would not otherwise grant.

### Migration safety

Rolling deploy. `migrate.Runner` appends `lock_timeout=30s` to the migration DSN to avoid long lock waits during deploys. Because this service has never been deployed, the base schema was consolidated into one file, `000001_schema.up.sql`/`.down.sql` (see Row-Level Security below and `.claude/database.md`) rather than an incremental migration history — there is no rolling-upgrade compatibility constraint to satisfy yet. A second migration, `000002_ooo_activation_sweep_index` (the cross-service future-OOO bug fix's forward activation sweep — `CREATE INDEX CONCURRENTLY user_availability_ooo_activation_idx`), was added on top of that consolidated base rather than folded back into `000001`, since a partial index addition doesn't need the "still-undeployed, so squash it" treatment a full-schema consolidation does. Future changes should follow CONTRIBUTING's "Adding a new repository migration" checklist: new indexes on tenant tables via `CREATE INDEX CONCURRENTLY` (a plain `CREATE INDEX` takes an `AccessExclusiveLock` and stalls writes), and column drops split across two releases (deprecate-then-drop) to stay compatible with a rolling deploy of 3–10 replicas once a real deployment exists.

---

## Testing strategy

- **Unit** (`test/unit/`, no Docker) — one package per service/adapter under test (`user_service`, `availability_service`, `preferences_service`, `llm_context_service`, `provisioning_service`, `signature_erasure_service`, `validator`, `helpers`, `port`, `domain`, `events`, `cache`, `eventbus`, `handler`, `metrics`, `s3`, `postgres`, `requestctx`), each using `testify/mock` fakes of the relevant `core/port` interface. `make test-unit` runs this tree alongside the white-box internal tests below.
- **White-box internal tests** (`TEST_INTERNAL_PKGS` in the Makefile: `internal/adapter/inbound/http`, `internal/adapter/outbound/eventbus`, `internal/adapter/outbound/postgres`, `internal/adapter/outbound/s3`, `internal/core/service`) — package-internal tests colocated with the code they cover, needing no Docker (e.g. `asyncapi_test.go`, `ratelimit_test.go`, `scan_helpers_test.go`, `reset_one_row_test.go`).
- **Postgres / RLS** (`test/postgres/`, testcontainers-go, real PG, full migration suite, `-tags=integration`):
  - RLS fail-closed cases (`rls_test.go`) — same-tenant reads succeed, cross-tenant reads/writes return not-found, missing GUC fails closed.
  - `TestRLSForceEnabledOnTenantTables` / `TestAppRoleLacksBypassRLS` — durable schema checks against `pg_class.relrowsecurity`/`relforcerowsecurity` and `pg_roles`, not just behavioral RLS assertions, so a future migration that silently drops `FORCE ROW LEVEL SECURITY` or grants `BYPASSRLS` to the app role is caught even though `ENABLE ROW LEVEL SECURITY` alone would still pass the behavioral tests.
  - `outbox_pgbouncer_test.go` — exercises `eventbus.Publisher.Enqueue` with `PGBouncerMode: true` (`pgx.QueryExecModeSimpleProtocol`), the one protocol mode `test/fixtures/db.go`'s default (`PGBouncerMode: false`, extended protocol) does not cover — the class of bug this catches is a JSONB column silently encoded via `fmt.Sprintf("%v", ...)` under simple-protocol mode instead of proper binary encoding.
  - `processed_events_repository_test.go` — SQS consumer idempotency-ledger behavior.
- **Integration** (`test/integration/`, `-tags=integration`, real Postgres): repository-level tests — `user_repository_test.go`, `availability_repository_test.go`, `preferences_repository_test.go`, `outbox_publisher_test.go`, `idempotency_test.go` — plus dedicated coverage-gap files (`coverage_gaps_test.go`, `repo_error_paths_test.go`, `syspool_coverage_test.go`) exercising less-common branches (scan errors, `sysPool` fallback paths) not otherwise reachable from the main flow tests.
- **E2E** (`test/e2e/`, `-tags=e2e`, requires Docker + LocalStack for SNS/SQS/S3): full-stack tests against a real server process — `TestE2E_UserLifecycle`, `TestE2E_RLSCrossTenantIsolation`, `TestE2E_PatchIdentity_OverrideFlags`, `TestE2E_All18APIs_1By1_WithSQSVerification` (every HTTP endpoint driven through a real `httptest.Server`, each expected outbound event polled off its actual SQS queue one API at a time), and the event-publishing suite (`TestE2E_EventPublishing_OutboxPipeline`/`_GlueEncoding`/`_OutboxSubjectAndActor`/`_FullPipeline`, `TestE2E_SNSFilterPolicies_QueueRouting`, `TestE2E_DLQ_PoisonMessage_E2E13`). The DLQ test accounts for LocalStack evaluating a queue's `RedrivePolicy` lazily — only when a receive is next attempted against the source queue — unlike real AWS SQS's background sweep. Any test wiring its own `outbox.Runner` against LocalStack must explicitly set `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` (`t.Setenv`) — without them the AWS SDK's default credential chain falls through to EC2 IMDS and every publish times out, which is exactly how `TestE2E_All18APIs_1By1_WithSQSVerification` failed before this was added. Wired into CI (`validate-test.yml`'s `test` job, `make test-e2e`) as of the e2e-CI-wiring change — previously local-only.
- **Smoke** (`make test-smoke`, CI only, `.github/scripts/smoke-tests.sh`) — inspects the CI-built image (`/healthz` 200) without making an HTTP request against a live deployment; builds the image locally first when run outside CI.

Coverage is measured over `./internal/...` and `./pkg/...` only (`-coverpkg`), merged across the unit, postgres, and integration suites (`scripts/merge_coverage.py`, max-count-per-block strategy across the three profiles) into one `coverage.out`. The CI gate (`coverage-gate.sh`) fails the build below **95%** combined statement coverage. E2E runs as its own CI gate (`make test-e2e`, no `-coverpkg`) — it must still pass, it simply doesn't contribute to this percentage. `make test` runs unit + postgres + integration in parallel for local development (~60 s wall-clock vs. ~120 s sequential); `make test-ci` additionally runs with `-race` and coverage-gates — used by `make ci`.

---

## Consumer conformance checklist

Before a downstream service subscribes to `iam-user-events`, verify the following. This checklist is referenced from `api/asyncapi.yaml § Consumer Conformance`.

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
| **Spoofing** | Caller impersonates another tenant via crafted identity header | HTTP inbound | `GUCBridgeMiddleware` extracts identity from Keycloak-validated JWT claims via `gincommon`; raw headers are never used as identity |
| **Tampering** | Direct PostgreSQL write bypasses RLS and tenant isolation | PostgreSQL | DB access restricted to service VPC; per-role credentials; RLS `FORCE` policies (only `SUPERUSER` can bypass, and the app role is not a superuser) |
| **Tampering** | Corrupt or type-confused Valkey entry causes wrong data to be served | Valkey cache | Defensive decode: corrupt entries are evicted on unmarshal failure and re-read from DB; a `Warn` is emitted through the injected `port.Logger` (gincommon-backed) |
| **Repudiation** | Write mutation with no auditable actor | All write paths | `actor` field (caller UUID or `"iam-system"` for background workers) in every `DomainEvent` via `platform-events v1.3.0 WithActor`; outbox provides an immutable per-tenant event log |
| **Information Disclosure** | Cross-tenant row read | PostgreSQL | RLS `tenant_isolation` policy on every table; GUC injection on every pool connection |
| **Information Disclosure** | PII leaked through validation error logs | HTTP handlers | `respondValidationErrors` logs `field` + `code` only; the submitted value is never logged |
| **Information Disclosure** | Presigned S3 URL intercepted | Signature workflow | URL TTL 300 s; URL not persisted in DB or cache; HTTPS enforced at the S3 bucket level |
| **Denial of Service** | Outbox runner goroutine starves API handlers under CPU spike | In-process runner | `OUTBOX_BATCH_SIZE` caps per-cycle work; HPA scales replicas on RPS; escalation: extract runner to a separate worker deployment |
| **Denial of Service** | Valkey unavailability cascades to DB overload | Cache layer | Cache failure is non-fatal; all reads fall through to PostgreSQL; short TTL self-heals on recovery |
| **Elevation of Privilege** | Non-HTTP code path (SQS consumer, cron) calls tenant-scoped repo without GUC context | Background workers | `pgcommon.GUCSetFromContext` guardrail check before any tenant-scoped repo call; `ResetExpiredOOO`/`ActivatePendingOOOAtomic` (repo) are the only sanctioned bypasses (both use `sysPool`); service-layer `SweepExpiredOOO`/`ActivatePendingOOO` wrap them |
| **Elevation of Privilege** | Consumer treats event payload as authorization grant | Downstream consumers | Consumer contract (see § above): events are informational; consumers must re-read authoritative state before decision-critical access changes |

**Out of scope (platform controls):**
- JWT issuance, MFA, Keycloak session management — owned by `iam-keycloakclient`
- Role assignments — owned by Org & Membership Service; delegation grants — owned by the Delegation Service
- AWS account-level IAM, VPC, and SNS topic policies — owned by platform infrastructure

---

## Developer tools

Two API documentation viewers are registered in `cmd/server/main.go` when `APP_ENV != "production"`. Both use the BCBP Solutions brand theme (purple→magenta→red gradient, Poppins font, dark/light mode toggle). Neither viewer imports from `core/` — they are pure inbound adapters.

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
        asyncapi_yaml["api/asyncapi.yaml\nAsyncAPI 3.0 — iam-user-events SNS contract"]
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
