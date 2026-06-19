# Architecture

This document describes the internal structure, dependency rules, and runtime data flows of `iam-user-profile`.

`iam-user-profile` is a **private Go service** (`github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile`, Go 1.26.4+) deployed as a containerised microservice (3–10 replicas, HPA on RPS). It owns the application-side user record — everything Keycloak does not own.

---

## Layer model

The service is organised in concentric Clean Architecture layers. Inner layers have **zero knowledge** of outer layers; dependencies always point inward.

> Source: [`docs/architecture/mermaid/layer-model.mmd`](docs/architecture/mermaid/layer-model.mmd)

```mermaid
graph TD
    subgraph cmd["Composition Root  —  cmd/server/"]
        main["main.go\nwire all dependencies · pool setup\ngraceful shutdown · router registration"]
        swagger_info["swagger_info.go\nSwaggo API metadata annotations"]
    end

    subgraph adapters_in["Inbound Adapters  —  internal/adapter/inbound/"]
        http_h["http/\nUserHandler · AvailabilityHandler\nPreferencesHandler · SignatureHandler\nLLMContextHandler · InternalHandler\nvalidation.go — HandlerLogger · RegisterValidators · respondValidationErrors\ndto.go — request/response DTOs · ValidationErrorsResponse"]
        consumer["consumer/\nUserEventConsumer\n(wired, empty subscription at MVP)"]
    end

    subgraph adapters_out["Outbound Adapters  —  internal/adapter/outbound/"]
        postgres["postgres/\nUserRepository · AvailabilityRepository\nPreferencesRepository\nmigrations/ (golang-migrate SQL)"]
        valkey["valkey/\nCacheAdapter (go-redis/v9)\nUser · LLMCtx · Signature · NotifPrefs keys"]
        eventbus["eventbus/\nSNSPublisher · OutboxRunner"]
        s3["s3/\nObjectStore — PresignPut · PresignGet\nComputeHash · Delete"]
    end

    subgraph core["Core  —  internal/core/"]
        service["service/\nUserService · AvailabilityService\nPreferencesService · LLMContextService\nProvisioningService\nvalidator.go — ValidateEmail · ValidatePhone\nValidateUsername · ValidateDisplayName\nValidateTimezone · ValidateLocale\nValidateCredentials · ValidateOOOWindow\nValidateLLMTone · ValidateSignatureHash · ValidateSignatureKey"]
        port["port/\nUserRepository · AvailabilityRepository\nPreferencesRepository · Cache\nObjectStore · EventPublisher"]
        domain["domain/\nUser · Availability · LLMPreferences\nNotificationPreference · LLMContext\nDomainEvent · DomainError\nUserStatus · AvailabilityStatus\nUserProvisioned · UserUpdated\nUserAvailabilityChanged · UserDeleted"]
    end

    subgraph pkg["Shared Packages  —  pkg/"]
        requestctx["requestctx/\nRequestContext{UserID,TenantID,Roles}\nWithContext · FromContext · IsAdmin"]
    end

    main        --> http_h
    main        --> consumer
    main        --> postgres
    main        --> valkey
    main        --> eventbus
    main        --> s3
    http_h      --> service
    http_h      --> port
    http_h      --> requestctx
    service     --> port
    service     --> domain
    service     --> requestctx
    postgres    --> port
    valkey      --> port
    eventbus    --> port
    s3          --> port
    port        --> domain
```

**Rule:** `domain` ← `port` ← `service` ← `adapter` ← `cmd`. Nothing in `core/` imports `adapter/`. Tests import service and domain packages but are not part of the production dependency chain. Enforced in CI by `go-arch-lint`.

---

## Package dependency graph

Arrows represent Go `import` relationships (module-internal only).

> Source: [`docs/architecture/mermaid/package-dependencies.mmd`](docs/architecture/mermaid/package-dependencies.mmd)

```mermaid
graph LR
    main(["cmd/server/main.go"])
    http_h(["adapter/inbound/http"])
    postgres(["adapter/outbound/postgres"])
    valkey(["adapter/outbound/valkey"])
    eventbus(["adapter/outbound/eventbus"])
    s3(["adapter/outbound/s3"])
    user_svc(["core/service — UserService"])
    avail_svc(["core/service — AvailabilityService"])
    prefs_svc(["core/service — PreferencesService"])
    llm_svc(["core/service — LLMContextService"])
    prov_svc(["core/service — ProvisioningService"])
    validator(["core/service — validator.go"])
    port(["core/port"])
    domain(["core/domain"])
    requestctx(["pkg/requestctx"])

    main     --> http_h
    main     --> postgres
    main     --> valkey
    main     --> eventbus
    main     --> s3
    main     --> user_svc & avail_svc & prefs_svc & llm_svc & prov_svc
    http_h   --> user_svc & avail_svc & prefs_svc & llm_svc & prov_svc
    http_h   --> validator & port & domain & requestctx
    user_svc & avail_svc & prefs_svc & llm_svc & prov_svc --> port
    user_svc & avail_svc & prefs_svc & llm_svc & prov_svc --> domain
    validator --> domain
    postgres & valkey & eventbus & s3 --> port
    port     --> domain
```

`core/domain` is the dependency sink — it imports nothing from this module. `core/port` imports only `core/domain`.

---

## Request flow

Every HTTP request passes through the full middleware stack before reaching a handler. Each deferred action runs in reverse as the call stack unwinds.

> Source: [`docs/architecture/mermaid/request-flow.mmd`](docs/architecture/mermaid/request-flow.mmd)

```mermaid
sequenceDiagram
    participant Client
    participant GW as API Gateway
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
    Note over AUTH: RequireAuth — 401 if headers absent/invalid<br/>ContextMiddleware — build RequestContext{UserID,TenantID,Roles}<br/>GUCBridgeMiddleware — set pgcommon.GUCSet for RLS injection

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

    H -->>- AUTH: response (200/201/204/4xx/5xx)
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
    participant OB as outbox_events table
    participant Cache as Valkey
    participant Runner as OutboxRunner
    participant SNS as AWS SNS

    H ->>+ SVC: UpdateUser(ctx, tenantID, userID, input)
    SVC ->>+ TX: RunInTx(ctx, func)
    TX ->>+ DB: UPDATE users SET ... WHERE id=$1 AND record_version=$2
    alt record_version mismatch
        DB -->> TX: 0 rows affected
        TX -->> H: 409 version_conflict
    else update succeeds
        DB -->>- TX: 1 row updated
        TX ->>+ OB: INSERT outbox_events(id UUID-v7, type, payload JSONB)
        OB -->>- TX: inserted (same transaction)
        TX ->>+ DB: COMMIT
        DB -->>- TX: both rows durable
    end
    TX -->>- SVC: nil
    SVC ->>+ Cache: DEL up:user:{tenant}:{user}
    Cache -->>- SVC: ok (best-effort)
    SVC -->>- H: updated entity

    loop every 500ms
        Runner ->>+ OB: SELECT ... WHERE published_at IS NULL LIMIT 50 FOR UPDATE SKIP LOCKED
        OB -->>- Runner: batch
        Runner ->>+ SNS: Publish(topicARN, event JSON)
        SNS -->>- Runner: MessageID
        Runner ->>+ OB: UPDATE SET published_at = now()
        OB -->>- Runner: marked published
    end
```

---

## Provisioning flow

New users are provisioned when Keycloak fires a `user.created` webhook. The flow is idempotent — safe to replay.

> Source: [`docs/architecture/mermaid/provisioning-flow.mmd`](docs/architecture/mermaid/provisioning-flow.mmd)

```mermaid
sequenceDiagram
    participant KC as Keycloak
    participant EC as Event Consumer
    participant API as POST /internal/users
    participant VAL as service/validator.go
    participant PROV as ProvisioningService
    participant DB as PostgreSQL
    participant OB as outbox_events

    KC ->>+ EC: user.created webhook (HMAC signed)
    Note over EC: verify HMAC · dedup via processed_events · extract fields
    EC ->>+ API: POST /api/v1/internal/users\n{user_id, tenant_id, email, username, display_name, ...}
    API ->>+ VAL: ValidateEmail · ValidateDisplayName · ValidateUsername
    alt validation fails
        VAL -->> API: []FieldError
        API -->> EC: 422 → NACK / retry
    else passes
        VAL -->>- API: nil
        API ->>+ PROV: Provision(ctx, input)
        PROV ->>+ DB: INSERT users ... ON CONFLICT (id) DO UPDATE\nclears provisional=true · respects _overridden flags
        DB -->>- PROV: upserted
        PROV ->>+ DB: INSERT user_llm_preferences (defaults) ON CONFLICT DO NOTHING
        PROV ->>+ DB: INSERT user_availability (available) ON CONFLICT DO NOTHING
        PROV ->>+ OB: INSERT outbox_events(UserProvisioned) — same TX
        OB -->>- PROV: inserted
        PROV -->>- API: *domain.User
        API -->>- EC: 201 UserResponse{provisional: false}
        EC ->>+ DB: INSERT processed_events (idempotency key)
        EC -->>- KC: ACK
    end
```

**Lazy self-provision:** If a user calls `GET /users/:id` (self) before the event consumer has run, the handler creates a minimal provisional row from the trusted identity headers and seeds defaults. The event consumer's later `POST /internal/users` enriches it via `ON CONFLICT DO UPDATE`.

---

## OOO with delegation

Setting OOO with a delegate is a **two-service, ordered write** coordinated by Org & Membership. User Profile is written first — this ordering guarantees no `DelegationStarted` event without a matching availability record.

> Source: [`docs/architecture/mermaid/ooo-delegate-flow.mmd`](docs/architecture/mermaid/ooo-delegate-flow.mmd)

```mermaid
sequenceDiagram
    participant User
    participant OM as Org & Membership
    participant UPAvail as PUT /internal/users/:id/availability
    participant AvailSVC as AvailabilityService
    participant UserSVC as UserService (delegate check)
    participant DB as PostgreSQL

    User ->>+ OM: POST /delegations {delegate_id, ooo_from, ooo_until}
    Note over OM: pre-flight: validate delegate active + same tenant

    alt delegate invalid
        OM -->> User: 422 invalid_delegate
    else valid
        OM ->>+ UPAvail: PUT /internal/users/:id/availability\n{status:ooo, ooo_from, ooo_until, delegate_id}
        UPAvail ->>+ AvailSVC: SetAvailability(...)
        AvailSVC ->>+ UserSVC: FindByID(delegate_id) — defence-in-depth re-validation
        alt delegate raced to inactive
            UserSVC -->> OM: 422 invalid_delegate
            OM -->> User: 422
        else still active
            UserSVC -->>- AvailSVC: *domain.User (active)
            AvailSVC ->>+ DB: RunInTx{ UPSERT user_availability · INSERT outbox_events(UserAvailabilityChanged) }
            DB -->>- AvailSVC: committed
            AvailSVC -->>- UPAvail: *domain.Availability
            UPAvail -->>- OM: 200 AvailabilityResponse
            Note over OM: ONLY now commits delegation row
            OM ->>+ DB: RunInTx{ INSERT delegations · INSERT outbox_events(DelegationStarted) }
            DB -->>- OM: committed
            OM -->>- User: 201 DelegationResponse
        end
    end
```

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

---

## Cache strategy

All reads go through Valkey first. Write paths invalidate after commit. Short TTLs with jitter prevent thundering-herd cache stampedes.

> Source: [`docs/architecture/mermaid/cache-strategy.mmd`](docs/architecture/mermaid/cache-strategy.mmd)

```mermaid
flowchart TD
    subgraph keys["Cache Key Namespace (Valkey)"]
        k1["up:user:{tenant}:{user}  →  Profile + Availability JSON  TTL: 300s ± 30s"]
        k2["up:llmctx:{tenant}:{user}  →  LLM context projection  TTL: 300s ± 30s"]
        k3["up:sig:{tenant}:{user}  →  {signature_key, hash}  TTL: 600s"]
        k4["up:notif:{tenant}:{user}  →  NotifPrefs array  TTL: 300s ± 30s"]
    end

    subgraph read["Read Path"]
        R1([GET /users/:id]) --> R2{Cache hit?}
        R2 -- yes --> R3[Return from cache]
        R2 -- no  --> R4[SELECT from DB — RLS scoped]
        R4 --> R5[Back-fill cache with jitter]
        R5 --> R6[Return entity]
    end

    subgraph batch["Batch Read  POST /users/batch"]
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

---

## Event and outbox flow

Events are published via a **transactional outbox** — the event row is written in the same database transaction as the business row, eliminating dual-write risk. An in-process goroutine polls the outbox and publishes to SNS with at-least-once delivery.

> Source: [`docs/architecture/mermaid/event-outbox-flow.mmd`](docs/architecture/mermaid/event-outbox-flow.mmd)

```mermaid
sequenceDiagram
    participant SVC as core/service
    participant TX as pgcommon.RunInTx
    participant OB as outbox_events table
    participant Runner as OutboxRunner (goroutine)
    participant SNS as AWS SNS  iam.user.events
    participant SQS as AWS SQS (subscriber)
    participant Consumer as Downstream Consumer

    SVC ->>+ TX: RunInTx(ctx, func)
    TX ->>+ OB: INSERT outbox_events(id UUID-v7, type, payload JSONB)\n— same transaction as business UPDATE
    OB -->>- TX: inserted
    TX ->>+ OB: COMMIT — both rows durable
    OB -->>- TX: committed
    TX -->>- SVC: nil

    loop every 500ms
        Runner ->>+ OB: SELECT ... WHERE published_at IS NULL LIMIT 50\nFOR UPDATE SKIP LOCKED
        OB -->>- Runner: batch
        Runner ->>+ SNS: Publish(TopicArn, Message, MessageAttributes{event_type})
        SNS -->>- Runner: MessageID
        Runner ->>+ OB: UPDATE SET published_at = now()
        OB -->>- Runner: marked published
    end

    SNS ->>+ SQS: fan-out (filtered by event_type)
    SQS -->>- Consumer: SQS message

    Consumer ->>+ OB: INSERT processed_events(event_id, consumer) ON CONFLICT DO NOTHING
    Note over Consumer: idempotency guard — UUID v7 id is the dedup key
    Consumer ->>+ SQS: DeleteMessage (ACK)
```

**Published event types:**

| Type | Payload key fields | Key consumers |
|------|--------------------|---------------|
| `UserProvisioned` | `user_id, tenant_id, email, username` | Audit, AuthZ cache warmup |
| `UserUpdated` | `user_id, tenant_id, fields[], email_changed` | Audit, AuthZ enrichment |
| `UserAvailabilityChanged` | `user_id, tenant_id, status, delegate_id?` | Workflow Service, AuthZ |
| `UserDeleted` | `user_id, tenant_id` | Audit, AuthZ, Workflow safety-net |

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
    RC -->>- MW: {UserID, TenantID, Roles}
    MW ->> GUC: g.UserID = rc.UserID.String()
    MW ->> GUC: g.TenantID = rc.TenantID.String()
    MW ->> GUC: pgcommon.WithGUCSet(ctx, g)

    Note over Pool,DB: On every SQL query

    Pool ->>+ DB: SET LOCAL app.user_id   = '{userID}'
    Pool ->>+ DB: SET LOCAL app.tenant_id = '{tenantID}'
    Pool ->>+ DB: SELECT / UPDATE / INSERT (your query)
    Note over DB: RLS POLICY USING\n(tenant_id = current_setting('app.tenant_id')::uuid)\nenforces tenant isolation at DB layer\nfails closed — missing GUC → empty result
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

---

## Concurrency and optimistic locking

All mutable responses include `record_version` (monotonic counter, not a timestamp). Writers must pass back the version they last read as `expected_version`. A mismatch returns `409 version_conflict` with the current version so the caller can re-read and retry.

```sql
-- All mutable tables use a DB trigger to increment record_version on UPDATE
UPDATE users
   SET display_name = $1, record_version = record_version + 1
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

---

## Failure domains

| Component | Failure mode | Impact | Fallback |
|-----------|-------------|--------|----------|
| **Valkey cache** | Unreachable | Read latency increases; write DEL skipped | All reads fall through to PostgreSQL; short TTL self-heals |
| **SNS / outbox runner** | SNS unreachable | Events queued in `outbox_events`, not published | Retry up to `OUTBOX_MAX_ATTEMPTS`; DLQ alert after max |
| **S3** | Unreachable on presign | Handler returns 5xx | Client retries; presigned URL generation is stateless |
| **S3** | Unreachable on hash compute | 500 on confirm | Client retries PUT /signature after S3 recovers |
| **OTel Collector** | Unreachable | Spans not exported to Tempo | Traces get valid IDs but are not persisted; metrics and logs unaffected |
| **PostgreSQL** | Unreachable | All handlers return 5xx | HPA + pod readiness probe; `/readyz` returns 503 to shed load |
| **Panic in handler** | Any panic | `PanicRecovery` returns 500 JSON | Recorded in metrics and log; other in-flight requests unaffected |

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
| OOO delegate ordering | User Profile write succeeds before Org & Membership commits delegation — no orphan `DelegationStarted` |
| Presigned URL not cached | Approver service must fetch a fresh URL per render — TTL 300 s |
| Optimistic lock version is monotonic | DB trigger increments `record_version`; application never sets it directly |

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
    end

    subgraph rendered["Rendered by"]
        github["GitHub\nMarkdown + Mermaid preview"]
        ide["IDE\nMermaid Preview plugin"]
        live["mermaid.live\nonline renderer"]
        claude_ai["Claude Code\ncontext-aware assistance"]
    end

    mmd  -->|"embedded as\nfenced blocks"| arch
    arch --> github & ide
    mmd  --> live & ide
    claude --> claude_ai
    readme --> github
```

Render a diagram locally: open any `.mmd` file in VS Code with the [Mermaid Preview](https://marketplace.visualstudio.com/items?itemName=bierner.markdown-mermaid) extension, or paste into [mermaid.live](https://mermaid.live).
