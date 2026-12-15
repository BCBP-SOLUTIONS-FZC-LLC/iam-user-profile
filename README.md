# iam-user-profile

Application-side user record for the XpertPMS platform — everything about a user that Keycloak does not own.

**Repository:** `github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile`  
**Module:** Go 1.26.11+ · private module · designed to run as a containerised microservice (3–10 replicas, HPA on CPU/memory utilization with RPS as an optional third metric) — not yet deployed to any live environment (`v0.1.0` is the only Git tag pushed so far; see [`VERSIONING.md`](VERSIONING.md))

---

## Mental model

This service is the authoritative store for the **mutable, application-layer profile** that lives alongside Keycloak's immutable identity record.

| Layer | What it owns | What it does NOT own |
|-------|-------------|----------------------|
| **Identity display** | `display_name`, `job_title`, timezone, locale, phone, credentials | Email, username, roles, password — owned by Keycloak |
| **Availability** | Current status (`available` / `busy` / `ooo`), OOO window, delegate pointer | Delegation grants — owned by the Delegation service |
| **Signature** | S3 object key for the approver signature image, SHA-256 hash | Signature verification workflow — owned by Approver service |
| **LLM preferences** | Preferred model, writing tone, prompt templates, context documents | Model routing, inference — owned by RAG & Generation service |
| **Notifications** | Per-event-type channel and urgency threshold settings | Notification delivery — owned by Notification service |
| **Audit** | Nothing | Audit logs — owned by Audit service |

**Source of truth for two platform-wide contracts:**
- `signature_key` — bare S3 object key consumed by the Approver workflow service
- `GET /internal/users/:id/llm-context` — composed snapshot consumed by the RAG & Generation service for personalised system prompts

---

## Why this service exists

Keycloak is the IdP for authentication. It is **not** designed to store mutable, application-layer user state like OOO windows, per-user LLM preferences, or signature images. Without a dedicated service every downstream team would build their own partial copy of the user record, leading to:

- Divergent profile data across services with no single source of truth
- No consistent way to propagate availability state to delegation and routing logic
- LLM context scattered across services with no audit trail for model or tone changes
- Signature keys stored ad-hoc, bypassing tenant-scoped access controls

This service **centralises** all mutable user profile data so every platform service reads from one authoritative record.

---

## API overview

All endpoints require `x-user-id` and `x-tenant-id` headers injected by the API gateway.  
Base path: `/api/v1` · Developer tools (outside `prod`, or `DOCS_ENABLED=true` + `DOCS_AUTH_TOKEN` in `prod`): Swagger UI at `GET /swagger/*any` · AsyncAPI viewer at `GET /asyncapi` (raw spec: `GET /asyncapi.yaml`) · Probes: `GET /healthz`, `GET /readyz` · Metrics: `GET /metrics` on `METRICS_PORT`

### User profile

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/users/:id` | Get profile (lazy self-provision for self-requests) |
| `PATCH` | `/users/:id` | Update display name, job title, timezone, locale, phone, credentials |
| `POST` | `/users:batch` | Batch get up to 200 profiles (Google custom-method colon syntax) |

### Availability

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/users/:id/availability` | Get current availability status |
| `PUT` | `/users/:id/availability` | Set status (`available` / `busy` / `ooo` with window). A future-dated window is scheduled, not activated; a window must be complete (`ooo_from` + `ooo_until`) — half windows are rejected; while an absence is in progress a separate later window returns `409 ooo_window_conflict` |

### LLM preferences

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/users/:id/llm-preferences` | Get model, tone, templates, context documents |
| `PUT` | `/users/:id/llm-preferences` | Replace LLM preferences |

### Notification preferences

| Method | Path | Description |
|--------|------|-------------|
| `GET` | `/users/:id/notification-preferences` | Get per-event routing rules |
| `PUT` | `/users/:id/notification-preferences` | Replace all notification preferences |

### Signature

| Method | Path | Description |
|--------|------|-------------|
| `POST` | `/users/:id/signature` | Request presigned S3 PUT URL (rate-limited 10/min per caller); `expires_in` reports the URL's real lifetime (`S3_PRESIGN_EXPIRY_SECONDS`, 30–900) |
| `PUT` | `/users/:id/signature` | Confirm upload (server-side SHA-256 verification) |
| `DELETE` | `/users/:id/signature` | Soft-delete + async S3 cleanup |

### Internal (service-to-service only — requires `iam-system` role)

Reachable only from the in-cluster callers admitted by the Helm `networkPolicy.internalCallers` allow-list and the `llmWorkersCaller` peer (the gateway route blocks `/api/v1/internal`), and every route also checks the `iam-system` role — except `POST /internal/users:notification-context`, which Notification calls as its own `notification-system` principal (admitted there and nowhere else; LLD rev 0.77), and except `GET /internal/users/:id/llm-context`, which also accepts the `llm-system` principal (llm-workers, LLD rev 0.76). `llm-system` is refused (`403`) on every other route, internal or user-facing.

| Method | Path | Description |
|--------|------|-------------|
| `POST` | `/internal/users` | Provision / upsert profile (triggered by Keycloak) |
| `PATCH` | `/internal/users/:id` | Sync identity fields from Keycloak update event |
| `DELETE` | `/internal/users/:id` | Soft-delete + GDPR PII erasure |
| `GET` | `/internal/users/:id/llm-context` | Composed LLM context snapshot (consumed by the RAG service and the llm-workers; `iam-system` or `llm-system`) |
| `GET` | `/internal/users/:id/signature` | Presigned GET URL (consumed by Approver service) |
| `PUT` | `/internal/users/:id/availability` | Admin/system availability override |
| `DELETE` | `/internal/users/:id/availability/delegate` | Clear the delegate pointer (status/window kept); optional `?delegate_user_id=` clears only if the pointer still names that delegate — mismatch is `204` with no write; absent → unconditional clear. `204`, idempotent |
| `POST` | `/internal/users:notification-context` | Batch fetch notification-relevant fields for up to 100 users. Accepts `notification-system` **or** `iam-system`; refuses `llm-system`. Called by notification-api for recipient resolution (C-IAM-12). Unknown IDs are omitted silently — never a `404`. See request/response schema below. |

**`POST /internal/users:notification-context` — request/response contract**

Request body (all fields required):
```json
{
  "tenant_id": "<uuid>",
  "user_ids":  ["<uuid>", "…"]
}
```
Constraints: `tenant_id` must equal the `x-tenant-id` header (`400 tenant_mismatch` otherwise); `user_ids` must have 1–100 entries (`400 VALIDATION_FAILED` for 0 or >100).

Response body (`200`):
```json
{
  "users": [
    {
      "user_id":        "<uuid>",
      "email":          "<string | null>",
      "email_verified": true,
      "display_name":   "<string>",
      "locale":         "<string>",
      "status":         "active | disabled | deleted",
      "preferences": [
        {
          "event_type":        "<string>",
          "channels":          ["email", "push"],
          "urgency_threshold": "normal | high | critical"
        }
      ]
    }
  ]
}
```
Field notes:
- `email` is **always present** in the JSON object — it is `null` (not absent/omitted) when the user has no primary address, the user is deleted, or the address is still the provisional placeholder (ends in `@invalid`). It is a string (the verified primary email) in all other cases.
- `email_verified` is `true` exactly when `email` is non-null; every stored primary address is verified by a schema constraint.
- `preferences` is an empty array `[]` for deleted users or users with no saved notification preferences.
- Soft-deleted users are included in the response with `"status": "deleted"`, `"email": null`, and `"preferences": []`.

---

## Input validation

Validation runs in two layers and both answer `errorCode: VALIDATION_FAILED` in an RFC 9457 body, with `validationErrors[]` (`field` + `message`) for field-rule failures:

- **Binding (struct tags) → `400`**, type `…/platform/validation-failed` — length limits, `required`; unknown JSON keys or malformed JSON get the same code with no `validationErrors`. Example: `{"locale":""}` → `400`, `locale: must be at least 2 characters`.
- **Service rules → `422`**, type `…/user-profile/validation-failed` — the rules below; all failing fields are collected before responding:

```json
{
  "type": "https://errors.company.com/user-profile/validation-failed",
  "status": 422,
  "errorCode": "VALIDATION_FAILED",
  "validationErrors": [
    { "field": "phone", "message": "must be in E.164 format (+<digits>, e.g. +12125551234) or empty" },
    { "field": "timezone", "message": "must be a valid IANA timezone (e.g. America/New_York)" }
  ]
}
```

The "Error codes" column below names the internal rule codes; they are not returned in the response (only `field` and `message` are).

### Field rules

| Field | Rule | Error codes |
|-------|------|-------------|
| `display_name` | 1–200 chars, no control characters | `required` · `too_long` · `invalid_chars` |
| `email` | RFC 5321 + RFC 5322, fully lowercase, max 254 chars total, local part ≤ 64 chars, no consecutive dots, no leading/trailing dot in local part, TLD ≥ 2 chars, ASCII domain only (IDN must be punycode-encoded). IdP is source of truth — validated on ingest from the IdP but not user-mutable here. | `required` · `too_long` · `invalid_format` · `not_lowercase` · `invalid_tld` |
| `phone` | E.164 format (`+` followed by 7–15 digits, no spaces/dashes) or empty | `invalid_format` |
| `timezone` | Non-empty valid IANA timezone name (e.g. `America/New_York`) | `invalid_timezone` |
| `locale` | BCP-47 tag (e.g. `en-US`, `zh-Hans-CN`), 2–20 chars; `""` is rejected with `400` by the length rule | `invalid_locale` |
| `username` | 3–64 chars, lowercase alphanumeric + `_` and `-` only (no spaces, no unicode). Immutable from IdP — normalised to lowercase on ingest. | `too_short` · `too_long` · `invalid_format` |
| `credentials` | Map of ≤ 32 keys (each key ≤ 64 chars); each value a comma-separated list, each item 1–64 chars, `[a-zA-Z0-9\-/(). ]` only (e.g. `AWS-SAA, GCP-Associate`) | `too_many_keys` · `key_too_long` · `invalid_item` · `item_too_long` · `invalid_chars` |
| `ooo_from` / `ooo_until` | Both required when `status=ooo`; `until` must be after `from`; window ≤ 180 days. With a non-`ooo` status, a window that has already started is dropped and a future one must be complete: a future `ooo_from` without `ooo_until` → `422 INVALID_OOO_WINDOW`; an `ooo_until` sent alone is stored as sent | `required` · `invalid_window` · `window_too_large` |
| `writing_tone` | One of `formal`, `technical`, `concise`, `persuasive`, `neutral` or empty | `invalid_tone` |
| `sha256` | Exactly 64 lowercase hex characters (SHA-256); field on `ConfirmSignatureRequest` (previously `signature_image_hash`) | `invalid_hash` |
| `byte_size` | Integer, `1..1_048_576`; required on `PresignRequest` — server rejects mismatched uploads | `required` · `out_of_range` |
| `object_key` | Must be exactly the key presign issued for this user: `<tenant_id>/<user_id>/signature` | `invalid_key` |
| `context_documents` | ≤ 10 items; each item ≤ 1000 characters; no null entries | `too_many_items` · `item_too_long` |
| `templates` | ≤ 20 items; each item ≤ 500 characters; no null entries | `too_many_items` · `item_too_long` |

Validation errors are logged at **WARN** level with `{field, code, user_id, tenant_id, trace_id}` — no PII values are logged.

---

## Architecture

Clean Architecture — dependencies point inward; outer layers never import inner layers.

```
iam-user-profile/
├── cmd/
│   ├── server/                        # Composition root: wiring, pool setup, middleware, DLQ preflight, graceful shutdown
│   └── reconciler/                    # Signature-erasure CronJob (LLD §8.7 K2); pushes its metrics to the Pushgateway
├── internal/
│   ├── core/
│   │   ├── domain/                    # Entities, value objects, domain errors (no external deps)
│   │   ├── port/                      # Interfaces: UserRepository, Cache, ObjectStore, EventPublisher, …
│   │   └── service/                   # Use cases + pure input validators (ValidateDisplayName, ValidatePhone, …)
│   ├── eventschema/                   # Generated JSON Schemas (`make extract-schemas`) — read by schema-gov validate
│   ├── glueformat/                    # Glue wire-format header (prepend/strip) behind the publish-side GlueCodec
│   └── adapter/
│       ├── inbound/
│       │   ├── http/                  # Gin handlers, DTOs, middleware; also serves /asyncapi and /swagger UI
│       │   └── consumer/              # SQS consumers — TenantOffboarded → ScrubTenant; DelegationEnded → ClearDelegatePointer; dedup via platform-events inbox.Handler, Glue decode via events.GlueDecodeCodec, DLQ via events.WithDLQForwarding (consumer metrics are recorded by platform-events)
│       └── outbound/
│           ├── postgres/              # Repository implementations + migrations/ (single 000001_schema) + MaintenanceSweeper (rls_violation_log); DSN/system-pool config over pgcommon.ConfigFromEnv
│           ├── valkey/                # Cache (go-redis/v9)
│           ├── eventbus/              # ValidatingCodec (aka SchemaValidator) → Publisher (transactional outbox, plain JSON); GlueCodec/NoopCodec used later, at SNS-publish time via events.WithCodec
│           ├── s3/                    # Signature object store (aws-sdk-go-v2)
│           └── metrics/               # Registry-shared Tier 1/2 + Tier 3 iam_user_profile_* collectors, all built by platform-gincommon (Enterprise Platform Observability Standard); standard_test.go pins the registration order and writes the scrape metricslint checks
├── pkg/requestctx/                    # Typed RequestContext{UserID, TenantID, Roles, ClientIP, UserAgent}
├── pkg/txcontext/                     # Context carrier for active pgcommon.Tx — bridges postgres adapter (transaction creator) and eventbus adapter (outbox enqueuer) without either importing the other (go-arch-lint: adapters_outbound members may not depend on each other)
├── api/
│   ├── asyncapi.yaml                  # AsyncAPI 3.0 spec — iam.user.events SNS channel + Glue schemas, plus the two consumed messages, TenantOffboarded and DelegationEnded (tagged `published`/`consumed`)
│   └── embed.go                       # `//go:embed asyncapi.yaml` → AsyncAPISpec []byte, so GET /asyncapi(.yaml) work from the compiled binary alone — the Dockerfile's distroless stage never copies the source tree in
├── docs/
│   ├── swagger/                       # Auto-generated Swaggo output (checked in)
│   ├── architecture/                  # README + mermaid/*.mmd source diagrams
│   ├── observability/                 # Observability standard as implemented here: README, generated metric-registry.md, migration.md, runbooks.md
│   └── lld/                           # Low-Level Design — the runtime contract in full
├── deploy/
│   ├── helm/                          # Helm chart: Deployment, signature-erasure CronJob, ServiceMonitor (honorLabels), PrometheusRule; classic Ingress or Envoy Gateway HTTPRoute
│   ├── monitoring/                    # README (incl. enabling RPS autoscaling), flat copies of the alert rules (app-alerts.yml — same 19 rules as the PrometheusRule), schema-registry alerts, prometheus-adapter HPA rule
│   └── iam/                           # Reference IRSA policies — policy.json (server) + reconciler-policy.json (CronJob), v1.4 — Terraform snippet, rollout notes
├── .github/scripts/                   # CI scripts — incl. metricslint.sh, metrics-inventory.py, check-metric-naming.sh, metrics-registry-lint.sh (make metrics-lint)
├── scripts/                           # Local dev + build tooling only (governance lives in platform-schemagov)
└── test/
    ├── unit/                          # Fast unit tests — no Docker required
    ├── postgres/                      # RLS + DB integration (testcontainers-go)
    ├── integration/                   # Cross-layer tests
    ├── e2e/                           # End-to-end
    └── fixtures/                      # Shared fakes (FakeAvailabilityRepo, MockCache, FakeTxRunner, …)
```

Smoke tests are shell-level HTTP probes under `.github/scripts/smoke-tests.sh`, invoked by
`make test-smoke` — not a Go test suite.

### Dependency rules (enforced by `go-arch-lint` in CI)

| Package | May import |
|---------|-----------|
| `core/domain` | Nothing outside itself |
| `core/port` | `core/domain` only |
| `core/service` | `core/domain` + `core/port` + `pkg/requestctx` |
| `adapter/*` | Implements `core/port`; nothing in `core/` imports `adapter/`. Inbound and outbound adapters never import each other — shared logic goes through `core/port` or a leaf package (`eventschema`, `glueformat`, the `api/` embed) |

### Storage and messaging

| Concern | Technology | Notes |
|---------|-----------|-------|
| **Primary store** | PostgreSQL 17 | Row-Level Security on every table; GUC `app.user_id` / `app.tenant_id` set per transaction |
| **Cache** | Valkey (Redis-compatible) | User profiles cached 5 min ± 30 s jitter. A write invalidates by writing a 60 s **tombstone**; read-through misses use `Fill` (SET NX) and upgrades use `Refresh` (replace unless tombstoned), so a slow reader can never re-cache data older than a committed write |
| **Events** | AWS SNS + transactional outbox | `platform-events` — outbox runner polls every 500 ms |
| **Signature storage** | AWS S3 | One object per user, `<tenant_id>/<user_id>/signature`; presigned URLs expire after `S3_PRESIGN_EXPIRY_SECONDS` (default 300, allowed 30–900); a new upload is refused (`409 signature_erasure_pending`) while the previous one is being erased |
| **Message queue** | AWS SQS | Two inbound subscriptions — `tenant-lifecycle-user-profile-q` (`TenantOffboarded` from the Realm Provisioner's `iam.tenant.events`, driving the tenant-wide GDPR scrub) and `delegation-ended-user-profile-q` (`DelegationEnded` from `iam.delegation.events`, clearing stale delegate pointers). Both need a RedrivePolicy DLQ: the consumers forward malformed and over-`SQS_MAX_RECEIVE_COUNT` messages there, and `cmd/server` refuses to start without one |
| **Consumer dedup** | PostgreSQL `processed_events` | platform-events' `inbox` ledger, one `inbox.Store` per consumer; pruned by `inbox.Store.Prune` from the 24 h maintenance sweep |

### Shared library dependencies

| Library | Version | Purpose |
|---------|---------|---------|
| `platform-gincommon/v2` | v2.3.0 | HTTP middleware, Zap logging (`logger.NewLogger`), OTel tracing (`InitTracingWithConfig`, `NewSpanTracer` for DB query spans, `NewTracer` for S3/Glue spans), metrics (`NewSharedCounterVec` for registry Tier 1/2, `NewCounterVec`/`NewGauge` for Tier 3, `MetricsHandler` for `/metrics`), type aliases (`pgcommon.Tx`, `pgcommon.TxOptions`, `pgcommon.ErrNoRows`) eliminating direct pgx imports from adapters, **RFC 9457 Problem Details** (`gincommon.AbortWithProblem`, `gincommon.BindingError`, `pkg/problem.New*Error`, `pkg/problem.FromResponse`) — all logs/metrics/traces/errors route through this library only |
| `platform-pgcommon/v2` | v2.0.2 | pgx/v5 pool (`NewPool`, `ConfigFromEnv` — incl. `PG_STATEMENT_TIMEOUT`/`PG_LOCK_TIMEOUT`, applied per transaction with `SET LOCAL`), `MigrationDSNFromEnv`, RLS GUC injection, migrations, pool/query metrics (`pgmetrics.InitWithIdentity`), error helpers (`IsUniqueViolation`, `ConstraintName`, `IsConnectionException`, `IsInsufficientResources`, `IsOperatorIntervention`, `IsQueryCanceled`, `IsLockNotAvailable`, `IsSystemError`, `IsPoolClosed`) — all DB connections/config/operations route through this library only |
| `platform-events/v2` | v2.2.1 | Transactional outbox (`outbox.Enqueue`, `outbox.Runner`), SNS publisher (`events.NewSNSPublisher`), SQS consumer (`events.NewSQSConsumerWithClient`, `events.GlueDecodeCodec`), consumer dedup (`inbox.Store`, `inbox.Handler`, `Store.Prune`), DLQ forwarding (`events.NewSQSDLQPublisherWithClient`, `events.WithDLQForwarding`, `ResolveDLQ` preflight), env config (`config.LoadSQS`/`LoadOutbox`/`LoadSNS`), metrics (`events.InitMetrics`), codec (`events.Codec`, `events.NoopCodec`) — all event/outbox/dedup operations route through this library only |

---

## Cross-service dependencies

### 1. Synchronous outbound calls (this service → other services)

Read endpoints (`GET /users/:id`, `POST /users:batch`, `GET /users/:id/availability`, `GET /internal/users/:id/llm-context`) have **no** synchronous cross-service dependency — Postgres + Valkey only; `GET /internal/users/:id/signature` additionally presigns locally with the S3 SDK (no S3 round trip).

| Operation | Dependency | Adapter package | Posture | On failure |
|---|---|---|---|---|
| Signature presign (`POST /users/:id/signature`) | AWS S3 | `outbound/s3/` | fail-closed | `503 dependency_unavailable` — no presigned URL returned |
| Signature confirm (`PUT /users/:id/signature`) | AWS S3 (hash verification) | `outbound/s3/` | fail-closed | `422 hash_mismatch` or `503 dependency_unavailable` |
| GDPR signature erasure (CronJob reconciler) | AWS S3 (primary + optional CRR replica) | `outbound/s3/` | fail-open, retried next tick | `signature_erasure_pending` flag stays set; retried on next CronJob cycle |

### 2. Inbound callers (other services → this service)

| Caller | Endpoints used | Purpose |
|---|---|---|
| **RAG & Generation Service** | `GET /internal/users/:id/llm-context` | Fetch personalised LLM context (model, tone, templates, context docs) for system-prompt assembly |
| **LLM Workers** (`llm-workers` namespace, ServiceAccount `llm-workers`, pod label `app.kubernetes.io/name: llm-workers`) | `GET /internal/users/:id/llm-context` only | Temporal workers with no user request read the principal's prompt layer 3 before each section, as `x-user-id: llm-system`, `x-tenant-roles: llm-system`, `x-tenant-id: <target tenant>`. Admitted by `llmWorkersCaller` (NetworkPolicy, API port) and `llmSystemAllowedRoutes` (app layer; `403` elsewhere) |
| **Approver Service** | `GET /internal/users/:id/signature` | Fetch presigned S3 URL to render the user's signature in approval documents |
| **Delegation Service** | `GET /users/:id/availability`, `PUT /internal/users/:id/availability`, `DELETE /internal/users/:id/availability/delegate?delegate_user_id=` | OOO pre-flight check; set delegator to OOO with delegate pointer; clear delegate pointer on delegation end (conditional on the ended delegate) |
| **Event Consumer** (`iam-event-consumer`) | `POST /internal/users`, `PATCH /internal/users/:id`, `DELETE /internal/users/:id` | Keycloak webhook bridge — provisions, patches, and soft-deletes user rows based on Keycloak events (`REGISTER`, `USER-UPDATE`, `USER-DELETE`) |
| **Realm Provisioner** | — (event producer only) | Publishes `TenantOffboarded` on `iam.tenant.events`; this service consumes it to run tenant-wide GDPR PII scrub (`ScrubTenant`) |

### 3. Async event dependencies

**Events this service consumes:**

| Queue | Producer | Events | Action |
|---|---|---|---|
| `tenant-lifecycle-user-profile-q` | Realm Provisioner | `TenantOffboarded` | Scrubs all user PII for the offboarded tenant (`ScrubTenant`) |
| `delegation-ended-user-profile-q` | Delegation Service | `DelegationEnded` | Self-heals stale `delegate_user_id` pointer in `user_availability` (Gap 7 Option C) |

**Events this service produces** (via `iam.user.events` SNS) and their downstream consumers:

| Consumer | Queue | Events consumed | Purpose |
|---|---|---|---|
| **Audit Log Service** | `user-audit-q` | All 5 event types (no filter) | Immutable audit trail |
| **AuthZ Enrichment** | `user-authz-q` | `UserUpdated`, `UserAvailabilityChanged`, `UserDeleted` | Cache invalidation for authorization context |
| **Workflow Service** | `user-wf-q` | `UserAvailabilityChanged`, `UserDeleted` | Task rerouting on OOO; safety-net on user deletion |
| **Delegation Service** | `delegation-cascade-q` | `UserStatusChanged` | Ends active delegations where the disabled user is the delegate (`new_status=disabled`) |

### 4. Infrastructure dependencies

| System | Role |
|---|---|
| **PostgreSQL** (`iam_user_profile` DB, PgBouncer transaction pooling) | Primary store — `users`, `user_availability`, `llm_preferences`, `notification_preferences`, `outbox_events`, `processed_events`; `FORCE ROW LEVEL SECURITY` on all tenant-scoped tables |
| **Valkey** (Redis-compatible) | Profile cache (`up:user:{tenant}:{user}`, 300 s ± jitter, 60 s tombstones on invalidation); LLM context cache; notification prefs cache; presign rate-limit counters (per-replica fallback when Valkey is down); provisioning `Idempotency-Key` replay cache |
| **AWS SNS** | `iam.user.events` topic — 5 event types published via transactional outbox + `platform-events/v2` v2.2.1 |
| **AWS SQS** | `tenant-lifecycle-user-profile-q` + DLQ (inbound, TenantOffboarded); `delegation-ended-user-profile-q` + DLQ (inbound, DelegationEnded) |
| **AWS S3** | Signature object store — presigned PUT/GET, versioned deletion for GDPR reconciler; optional CRR replica bucket |
| **AWS Glue Schema Registry** | `iam-events` registry — 5 schemas (`UserProvisioned`, `UserUpdated`, `UserStatusChanged`, `UserAvailabilityChanged`, `UserDeleted`); wire-format validation at publish time |
| **Shared Envoy Gateway** (platform) | **Required security control, configured outside this repo:** strips any client-supplied `x-user-id`, `x-tenant-id` and `x-tenant-roles` headers and sets them from validated JWT claims before forwarding. This service performs no JWT validation and trusts those headers. This is an accepted infrastructure dependency. Defence in depth here: `/api/v1/internal/*` is not routed by the chart's HTTPRoute, the chart's NetworkPolicy admits direct (non-gateway) traffic only from the `networkPolicy.internalCallers` allow-list, and every internal route also requires the `iam-system` role. |

---

## Integrating with other services

This section is for **platform service authors** who need to read user profile data, react to profile events, or call internal endpoints from another service in the mesh.

### 1. Prerequisites

Every caller must:

1. Run in-cluster **and be listed in the chart's `networkPolicy.internalCallers`** allow-list (defaults: `iam-event-consumer`, `iam-delegation`, `iam-org-membership` — add the RAG and Approver services when they call the internal routes). The public gateway never routes `/internal/*`.
2. Forward `x-user-id`, `x-tenant-id`, and `x-tenant-roles` headers — populated by your own middleware from the incoming request context.
3. Add `x-tenant-roles: iam-system` **only** on `/internal/*` calls. Any pod the NetworkPolicy admits can claim it, which is why the allow-list must stay limited to the real internal callers.
4. **Exception — LLM Workers:** they send `x-user-id: llm-system` and `x-tenant-roles: llm-system` (never `iam-system`) with the target tenant's `x-tenant-id`, are admitted by the separate `llmWorkersCaller` NetworkPolicy peer, and may call only `GET /internal/users/:id/llm-context`. The subject is the path `:id`.

### 2. HTTP client setup

Use `platform-gincommon/v2`'s `PropagateIdentityHeaders` to forward trace context and identity headers on every outbound call to a trusted internal service. Without this, distributed traces break and the receiving service cannot enforce tenant isolation. (`PropagateHeaders` sends only `traceparent`/`tracestate`/`x-request-id` and is safe for external destinations; use `PropagateIdentityHeaders` for internal mesh calls that need `x-user-id`, `x-tenant-id`, and `x-tenant-roles`.)

```go
import (
    "fmt"
    "net/http"

    "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
    "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"
    "github.com/gin-gonic/gin"
)

func callUserProfile(c *gin.Context, baseURL, userID string) (*UserResponse, error) {
    req, err := http.NewRequestWithContext(
        c.Request.Context(),
        http.MethodGet,
        fmt.Sprintf("%s/api/v1/users/%s", baseURL, userID),
        nil,
    )
    if err != nil {
        return nil, err
    }

    // Injects: traceparent, x-request-id, x-user-id, x-tenant-id, x-tenant-roles
    gincommon.PropagateIdentityHeaders(c, req)

    resp, err := http.DefaultClient.Do(req)
    if err != nil {
        return nil, err
    }
    defer resp.Body.Close()

    if resp.StatusCode != http.StatusOK {
        // All errors are application/problem+json; branch on ErrorCode, not Title or Detail.
        if p, err := problem.FromResponse(resp); err == nil {
            return nil, fmt.Errorf("user-profile: %s (traceId=%s)", p.ErrorCode, p.TraceID)
        }
        return nil, fmt.Errorf("user-profile: HTTP %d", resp.StatusCode)
    }

    var profile UserResponse
    return &profile, json.NewDecoder(resp.Body).Decode(&profile)
}
```

### 3. Reading a single profile

```bash
GET /api/v1/users/:id
x-user-id:    <caller's user UUID>
x-tenant-id:  <tenant UUID>
```

**Response fields most consumers need:**

| Field | Type | Use |
|-------|------|-----|
| `display_name` | string | UI labels, email salutations |
| `timezone` | string | Schedule localisation |
| `locale` | string | i18n formatting |
| `availability.status` | `available` \| `busy` \| `ooo` | Routing, assignment logic |
| `availability.delegate_user_id` | UUID? | Who to assign work to when OOO |
| `record_version` | int64 | Pass back as `expected_version` on writes |

**Handling 404:** If the user has never logged in, the record may not exist yet. Either treat 404 as "available" (default) or trigger a lazy provision via `POST /internal/users`.

**PII gating:** On cross-user reads (caller ≠ requested user), `phone` is redacted from the response unless the caller carries the `tenant_admin` or `tenant_owner` role. Self-reads always include `phone`. Consumers that need phone for a colleague must either be an admin/owner or fall back to a directory-level lookup.

### 4. Batch reading profiles (hot path)

Use the batch endpoint when resolving lists of users (participant lists, assignee dropdowns, team views). Saves N-1 round trips.

```bash
POST /api/v1/users:batch
Content-Type: application/json
x-user-id:   <caller>
x-tenant-id: <tenant>

{ "ids": ["uuid1", "uuid2", "..."] }   # max 200 per request
```

The path uses the Google AIP custom-method colon syntax (`:batch`, not `/batch`) — the resource collection remains `/users`, and `:batch` names the non-standard action performed against it. Any older client that still hits `POST /users/batch` will receive `404`.

```json
{
  "users":   [ { "id": "uuid1", "display_name": "Alice", ... } ],
  "missing": [ "uuid2" ]
}
```

`missing` contains IDs that have no profile yet — handle them gracefully (default display name, assume available).

This endpoint is rate-limited **per caller**: 20 req/s with a burst of 5 (keyed by `x-user-id`). Check `X-RateLimit-Remaining` on each response; back off and retry after `X-RateLimit-Reset` on a `429`.

### 5. RAG & Generation Service — LLM context

Call this once per generation request to build the personalised system prompt. Response is a denormalised snapshot — no N+1 joins needed.

```bash
GET /api/v1/internal/users/:id/llm-context
x-user-id:       <system UUID>
x-tenant-id:     <tenant UUID>
x-tenant-roles:  iam-system
```

The llm-workers send instead (LLD rev 0.76; any other route answers them `403`):

```bash
GET /api/v1/internal/users/:id/llm-context
x-user-id:       llm-system
x-tenant-id:     <target tenant UUID>
x-tenant-roles:  llm-system
```

```json
{
  "user_id":             "...",
  "display_name":        "Alice Smith",
  "job_title":           "Staff Engineer",
  "timezone":            "America/New_York",
  "locale":              "en-US",
  "preferred_model":     "claude-opus-4-7",
  "writing_tone":        "technical",
  "templates":           ["Summarise in 3 bullets:", "Draft a reply:"],
  "context_documents":   ["s3://docs/glossary.pdf"],
  "deleted":             false
}
```

The field set is the exact contract from LLD §5.4 (13): `tenant_id` is intentionally omitted (the caller already scopes by `x-tenant-id`), and `availability_status` is no longer part of the LLM context — consumers who need it should call `GET /users/:id/availability` instead. `deleted` is `true` for a GDPR soft-deleted user (the other fields are then scrubbed placeholders such as `display_name: "Deleted user"` — callers must not put them in a prompt); a missing or other-tenant user still returns `200` with defaults and `deleted: false`.

**Caching:** This endpoint is served from a Valkey projection key (`up:llmctx:{tenant}:{user}`, TTL 300 s). Safe to call on every generation request without a local cache.

### 6. Approver workflow service — signature URL

```bash
GET /api/v1/internal/users/:id/signature
x-user-id:      <system UUID>
x-tenant-id:    <tenant UUID>
x-tenant-roles: iam-system
```

```json
{
  "user_id":       "a1b2c3d4-...",
  "signature_url": "https://s3.amazonaws.com/...?X-Amz-Signature=...",
  "signature_image_hash": "e3b0c44...",
  "updated_at":    "2026-06-19T10:30:00Z"
}
```

- 404 means the user has not uploaded a signature yet — render a placeholder.
- URL expires after `S3_PRESIGN_EXPIRY_SECONDS` (default 300 s; not echoed in this response). Fetch a fresh URL per document render; do not cache the presigned URL.
- `updated_at` reflects the last confirm-upload timestamp — use it to invalidate any caller-side rendering cache.
- Verify `signature_image_hash` (SHA-256) client-side if tamper detection is required for the approval record.

**Upload path fields (public `POST /users/:id/signature`):** the presign request now requires `byte_size` (integer, `1..1_048_576`) — the server rejects uploads that do not match this declared size, so the caller must know the byte length before requesting a URL. The presign response's `expires_in` (seconds) is the URL's real lifetime, `S3_PRESIGN_EXPIRY_SECONDS`; the previous `expires_in_seconds` and `max_file_size_bytes` fields have been removed. On the confirm call (`PUT /users/:id/signature`), the SHA-256 hash field is `sha256` (previously `signature_image_hash`).

### 7. Delegation service — OOO with delegation

When a user sets OOO through the Delegation service (which manages the delegation grant), that service **drives the User Profile write** after its own pre-flight checks:

```bash
PUT /api/v1/internal/users/:id/availability
x-user-id:      <system UUID>
x-tenant-id:    <tenant UUID>
x-tenant-roles: iam-system
Content-Type:   application/json

{
  "status":           "ooo",
  "ooo_from":         "2026-07-01T00:00:00Z",
  "ooo_until":        "2026-07-14T23:59:59Z",
  "delegate_user_id": "b2c3d4e5-...",
  "note":             "Annual leave",
  "expected_version": 3
}
```

**Call order is critical:**
1. The Delegation service validates delegate (active, same tenant).
2. The Delegation service calls `PUT /internal/users/:id/availability` — User Profile re-validates delegate as defence-in-depth.
3. **Only if step 2 succeeds** does the Delegation service commit its own delegation row and emit `DelegationStarted`.

This ordering guarantees no `DelegationStarted` event without a matching `user_availability` record.

Scheduling rules: a future `ooo_from` stores the window without activating it (the OOO sweep activates it); a window that starts no later than the current absence ends extends it, while one starting after it ends returns `409 ooo_window_conflict` until the current absence is over. The write locks the user's row (`UserRepository.LockLive`, `FOR NO KEY UPDATE`) and the delegate's row `FOR SHARE`, so a concurrent disable/delete of either cannot interleave.

When a delegation ends, clear the pointer with `DELETE /api/v1/internal/users/:id/availability/delegate?delegate_user_id=<ended delegate>` — the clear is skipped (`204`, no write, no event) if a newer delegation has already set a different delegate; UUIDs are compared parsed, so case does not matter.

### 8. Event Consumer (Keycloak provisioning)

The IAM event consumer calls these endpoints on Keycloak webhook events:

| Keycloak event | Endpoint | Notes |
|----------------|----------|-------|
| `user.created` | `POST /internal/users` | Idempotent — safe to replay. Send `Idempotency-Key` (≤ 128 chars): the first 200 is replayed for 24 h, the same key with a different body returns `422 idempotency_key_reuse`, and a concurrent in-flight duplicate `409 duplicate_request`. Body `tenant_id` must equal `x-tenant-id` (`400 tenant_mismatch`). A brand-new user is created with `UserRepository.Insert` (insert-if-absent), so a concurrent create wins instead of being overwritten |
| `user.updated` | `PATCH /internal/users/:id` | Only fields present in payload are updated; `_overridden` flags respected. Optional `event_time` (RFC 3339) enables a recency guard — when supplied, the PATCH is idempotent-skipped if `event_time <= users.last_idp_sync_at`, so replayed or out-of-order Keycloak webhooks cannot overwrite a newer sync. |
| `user.deleted` | `DELETE /internal/users/:id` | GDPR PII scrub + soft-delete |

```go
// Provision example (Go)
body, _ := json.Marshal(ProvisionRequest{
    UserID:      keycloakSub,
    TenantID:    tenantID,
    Email:       strings.ToLower(keycloakEmail), // must be lowercase
    Username:    strings.ToLower(keycloakUsername), // normalised
    DisplayName: keycloakName,
    JobTitle:    keycloakJobTitle,
    Attributes:  map[string]string{"department": dept},
})
req, _ := http.NewRequestWithContext(ctx, http.MethodPost,
    baseURL+"/api/v1/internal/users", bytes.NewReader(body))
req.Header.Set("Content-Type", "application/json")
req.Header.Set("x-user-id",     systemUserID)
req.Header.Set("x-tenant-id",   tenantID.String())
req.Header.Set("x-tenant-roles","iam-system")
```

### 9. Subscribing to SNS events

User Profile publishes to **`iam.user.events`** via a transactional outbox. Subscribe via SQS filter policy on `EventType` MessageAttribute.

`tenant_id` is in the **envelope**, not the data. Read it from `envelope.tenant_id` — it is never duplicated inside the `data` object.

| Event type | Data fields | When to consume |
|------------|---------------|-----------------|
| `UserProvisioned` | `user_id`, `email`, `username?`, `source`, `created_at` | Seed user records in other services (Audit, AuthZ cache warmup) |
| `UserUpdated` | `user_id`, `changed_fields[]`, `email?`, `status?` | Invalidate downstream caches; re-enrich AuthZ context if `email` is present in the data |
| `UserStatusChanged` | `user_id`, `previous_status`, `new_status` | React to a specific status transition (e.g. end delegations on `new_status=disabled`) without inspecting `UserUpdated.changed_fields` |
| `UserAvailabilityChanged` | `user_id`, `status`, `ooo_from?`, `ooo_until?`, `delegate_user_id?` | Trigger workflow reassignment; update routing tables |
| `UserDeleted` | `user_id`, `deleted_at` | Hard-delete or anonymise references in your own tables |

**Envelope shape (SNS → SQS):**

```json
{
  "id":             "01926f3a-...",
  "type":           "UserAvailabilityChanged",
  "tenant_id":      "f0e1d2c3-...",
  "subject":        "a1b2c3d4-...",    // duplicates data.user_id — present for broker-level filtering
  "source":         "iam-user-profile",
  "time":           "2026-06-19T10:30:00Z",
  "specversion":    "1",
  "actor":          "a1b2c3d4-...",    // user_id of the actor who triggered the event
  "trace_id":       "425f7b61f1af064f3b84e42503a3e4d1",   // OTel trace id (empty for background workers)
  "correlation_id": "3b84e42503a3e4d1",                   // OTel span id at enqueue time
  "data": {
    "user_id":      "a1b2c3d4-...",
    "status":       "ooo",
    "delegate_user_id": "b2c3d4e5-..."
  }
}
```

`tenant_id` appears only at the top-level envelope — it is intentionally absent from `data`. `dataschema` (Glue schema version UUID) is added when `GLUE_REGISTRY_NAME` is set; absent under the dev/test `NoopCodec` path.

**Idempotency:** The `id` field is a UUID v7. Record `(id, consumer_name)` in a `processed_events` table and skip duplicates — the outbox uses at-least-once delivery.

> This section covers the direction you'll integrate with most: subscribing to what this service publishes. For completeness, this service also has two *inbound* subscriptions of its own — `TenantOffboarded` on `iam.tenant.events` (produced by the Realm Provisioner, drives the tenant-wide GDPR scrub) and `DelegationEnded` on `iam.delegation.events` (produced by iam-delegation, clears stale delegate pointers). They aren't something other services call, so they're not covered here; see `api/asyncapi.yaml` (tagged `consumed`) or the `GET /asyncapi` viewer's "Consumed Messages" section if you need its schema.

### 10. Handling errors

All error responses return `Content-Type: application/problem+json` — the [RFC 9457 Problem Details](https://www.rfc-editor.org/rfc/rfc9457) standard, implemented by `platform-gincommon/v2`. Branch on `errorCode` (stable, `UPPER_SNAKE_CASE`) never on `title` or `detail` (human text, may change).

**Standard error body:**

```json
{
  "type":      "https://errors.company.com/user-profile/version-conflict",
  "title":     "Version Conflict",
  "status":    409,
  "detail":    "record was modified by another writer",
  "instance":  "/api/v1/users/a1b2c3d4-...",
  "traceId":   "4bf92f3577b34da6a3ce929d0e0e4736",
  "errorCode": "VERSION_CONFLICT",
  "tenantId":  "550e8400-e29b-41d4-a716-446655440000",
  "timestamp": "2026-10-17T14:30:00Z"
}
```

**Validation errors (400 / 422)** also include a `validationErrors` extension:

```json
{
  "type":      "https://errors.company.com/user-profile/validation-failed",
  "title":     "Validation Failed",
  "status":    422,
  "errorCode": "VALIDATION_FAILED",
  "validationErrors": [
    { "field": "timezone", "message": "must be a valid IANA timezone identifier" },
    { "field": "locale",   "message": "must be a valid BCP-47 language tag" }
  ]
}
```

| Status | `errorCode` values |
|--------|-------------------|
| 400 | `INVALID_REQUEST`, `INVALID_ID`, `EMPTY_PATCH`, `EMPTY_BATCH`, `TOO_MANY_IDS`, `INVALID_IDEMPOTENCY_KEY`, `DUPLICATE_EVENT_TYPE`, `TENANT_MISMATCH`, `VALIDATION_FAILED` (binding-level field errors with `validationErrors[]`) |
| 401 / 403 | `UNAUTHORIZED` / `FORBIDDEN` |
| 404 | `USER_NOT_FOUND`, `SIGNATURE_NOT_FOUND` |
| 409 | `VERSION_CONFLICT`, `USER_ALREADY_EXISTS`, `DUPLICATE_REQUEST`, `SIGNATURE_ERASURE_PENDING`, `OOO_WINDOW_CONFLICT` |
| 413 / 415 | `INVALID_SIZE` / `UNSUPPORTED_MEDIA_TYPE` |
| 422 | `VALIDATION_FAILED` (service-layer field errors with `validationErrors[]`, incl. timezone/locale), `INVALID_DELEGATE`, `UNKNOWN_MODEL`, `INVALID_CHANNEL`, `INVALID_URGENCY_THRESHOLD`, `INVALID_CONTENT_TYPE`, `HASH_MISMATCH`, `INVALID_OOO_WINDOW`, `IDEMPOTENCY_KEY_REUSE`. `INVALID_TIMEZONE`, `INVALID_LOCALE` and `INVALID_VERSION` are defined but never returned by the HTTP API (LLD §17). |
| 429 / 503 | `RATE_LIMITED` / `DEPENDENCY_UNAVAILABLE` (database or S3 unavailable, including statement/lock timeouts and a refused DB connection). Known limitation: the first requests after an outage that reuse stale pooled connections (up to the pool size per pod — `PG_MAX_CONNS` 10 locally, 15 in Helm — because pgx skips the liveness ping for connections idle ≤ 1 s) get pgx's `conn closed` error, which carries no SQLSTATE or network type, and still return `500 INTERNAL_ERROR` until platform-pgcommon classifies it (tracked, cross-service). |
| 500 | `INTERNAL_ERROR` (no internal detail disclosed to client) |

```go
// Parsing errors in a Go consumer — use problem.FromResponse from platform-gincommon/v2
import "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"

if resp.StatusCode >= 400 {
    p, err := problem.FromResponse(resp)
    if err != nil {
        return fmt.Errorf("HTTP %d (non-problem body)", resp.StatusCode)
    }
    // Branch on ErrorCode and Status — never on Title or Detail.
    switch p.ErrorCode {
    case "VERSION_CONFLICT":
        // retry with the current record_version from a fresh GET
    case "VALIDATION_FAILED":
        for _, fe := range p.ValidationErrors {
            log.Warn("field error", map[string]any{"field": fe.Field, "message": fe.Message})
        }
    }
    // p.TraceID links to the distributed trace in Tempo
    return fmt.Errorf("user-profile %s (traceId=%s)", p.ErrorCode, p.TraceID)
}
```

### 11. Optimistic locking

All mutable responses include `record_version`. Pass it back as `expected_version` on updates to detect concurrent writes:

```go
// Read
profile, _ := getProfile(userID)      // profile.RecordVersion == 3

// Write — include the version you read
patch := PatchUserRequest{
    DisplayName:     ptr("Alice Smith"),
    ExpectedVersion: ptr(profile.RecordVersion), // 3
}
// 409 version_conflict if another writer updated between your GET and PATCH
```

Omit `expected_version` to apply your fields to the latest row: the server still compare-and-swaps on the version it read and, if another write committed in between, re-reads and re-applies your change — it never overwrites a concurrent commit (e.g. an IdP disable). A pinned `expected_version` that no longer matches returns `409 version_conflict`, even when the request would change nothing. A `PUT /llm-preferences` that changes nothing is a no-op `200`.

### 12. Rate limits

| Endpoint | Limit | Scope |
|----------|-------|-------|
| `POST /users:batch` | 20 req/s sustained · burst 5 | Per caller (`x-user-id`) — in-process token bucket; `X-RateLimit-Limit` header reports **20** (sustained rate per replica); idle buckets evicted after 1 hour |
| `POST /users/:id/signature` | 10 req/min per caller | Valkey fixed-window counter, key `up:rl:sig:{tenant}:{user}`, shared by all replicas; on a cache error it falls back to a per-replica in-memory counter (logged `presign_rate_limit_unavailable`) instead of failing open or closed |
| All other endpoints | No hard limit | Subject to API gateway throttling |

A `429 Too Many Requests` response includes `X-RateLimit-Limit`, `X-RateLimit-Remaining`, and `X-RateLimit-Reset` headers. The caller should back off until the reset timestamp.

### 13. Background reconcilers you may observe

These run independently of the HTTP path and are worth knowing about when integrating:

- **Signature-erasure reconciler (CronJob, every 5 min):** when a user is soft-deleted or has their signature scrubbed, the row is marked `signature_erasure_pending = true`. The CronJob scans up to `SIGNATURE_ERASURE_RECONCILE_BATCH` such rows per tick, deletes **all S3 versions and delete markers** for the object key (fully purging versioned history for GDPR compliance), and clears the flag on success — only if the row is still pending on the key it erased. Failures, including a single version S3 refuses to delete inside an otherwise successful `DeleteObjects`, leave the flag set so the next tick retries — the operation is idempotent. While the flag is set, the user's signature presign/confirm returns `409 signature_erasure_pending`.
- **Inbound-delegate sweep (inline on write):** on soft-delete of a user **and** on any status transition to `disabled`, the service scans for other users whose availability record names the affected user as their delegate. For each such delegator it emits `UserAvailabilityChanged` (with `delegate_user_id` cleared) and evicts their Valkey profile and LLM-context cache entries. Downstream services that route work by delegate must react to these events — otherwise they may keep sending work to a deactivated user.
- **OOO sweep (every `OOO_SWEEP_INTERVAL_SECONDS`, default 60 s):** activates scheduled (future-dated) OOO windows once `ooo_from` passes and expires ended ones, emitting `UserAvailabilityChanged` for each.

---

## Local development

### Prerequisites

- Go 1.26.11+
- Docker (for PostgreSQL, Valkey, and floci)
- `GOPRIVATE=github.com/BCBP-SOLUTIONS-FZC-LLC/*` (private modules)

### Setup

```bash
make setup    # copies .env-example → .env and installs .githooks/pre-commit and .githooks/pre-push (run once before anything else)
make tidy     # go mod tidy
make docker-up  # start PostgreSQL + PgBouncer + Valkey + floci + floci-ui via docker-compose
```

### Common commands

| Command | Description |
|---------|-------------|
| `make setup` | Copy `.env-example` → `.env` and install `.githooks/pre-commit` and `.githooks/pre-push` |
| `make tidy` | `go mod tidy` |
| `make fmt` | `go fmt ./...` |
| `make fmt-check` | Verify formatting without modifying files (mirrors CI) |
| `make vet` | `go vet ./...` — default build plus every test build tag |
| `make lint` | `golangci-lint run` — default build plus every test build tag |
| `make arch-lint` | `go-arch-lint` against `.go-arch-lint.yml` (the same script CI runs) |
| `make metrics-lint` | Observability standard checks CI runs: collector construction/naming (`check-metric-naming.sh`), no Proposed Tier 1 metric in a live alert (`metrics-registry-lint.sh`), platform-gincommon `metricslint` on a real scrape + inventory drift (`metricslint.sh`) — see [`docs/observability/`](docs/observability/README.md) |
| `make metrics-inventory` | Regenerate `docs/observability/metric-registry.md` from the pinned registry and a real scrape |
| `make mod-verify` | `go mod verify` — check module download integrity |
| `make vuln-check` | `govulncheck ./internal/... ./pkg/...` |
| `make build` | Compile both binaries to `bin/` (`iam-user-profile`, `iam-user-profile-reconciler` — binary names; both run with the observability identity `service="iam-user-profile"`) |
| `make test` | All tests (unit + postgres + integration, requires Docker) |
| `make test-ci` | Unit + postgres + integration with `-race` + coverage (CI) |
| `make test-unit` | Unit tests — `./test/unit/...` plus the white-box tests in `./internal/...` and `./cmd/...`; no Docker |
| `make test-postgres` | PostgreSQL + RLS integration (testcontainers-go, Docker required) |
| `make test-e2e` | End-to-end tests (`-tags=e2e`; real HTTP server + Postgres/floci testcontainers) |
| `make test-smoke` | Image size + startup gate checks against a locally built image (`.github/scripts/smoke-tests.sh`; needs `GO_PRIVATE_TOKEN`) |
| `make race` | All tests with `-race` flag |
| `make cover` | Coverage HTML report (runs `test-ci`; measures `./internal/...`, `./pkg/...`) |
| `make cover-func` | Per-function coverage summary (terminal) |
| `make swag` | Regenerate Swagger docs from handler annotations → `docs/swagger/` |
| `make swag-check` | Fail if regenerating Swagger docs would change `docs/swagger/` |
| `make install-hooks` | Install `.githooks/pre-commit` and `.githooks/pre-push` into `.git/hooks/`; also run by `make setup` |
| `make trivy` | Build the Docker image (`linux/amd64`) and scan it for CRITICAL/HIGH/UNKNOWN CVEs with fixes using Trivy — mirrors the `ci.yml` gate. Requires `trivy` (`brew install trivy`) and Docker. Suppress a specific CVE by adding it to `.trivyignore` with an expiry date and a comment. Skip once with `SKIP_TRIVY=1 git push` or `git push --no-verify` |
| `make ci` | `tidy` + `fmt-check` + `vet` + `lint` + `arch-lint` + `metrics-lint` + `test-ci` + `build` (full pipeline) |
| `make docker-up` | Start PostgreSQL + PgBouncer + Valkey + floci + floci-ui |
| `make docker-down` | Stop containers |
| `make docker-reset` | Stop containers **and drop their volumes** — re-runs `scripts/init-db.sql` (needed once for a volume created before the role split) |
| `make rls-check` | Prove row-level security is enforced on the local stack: the app role is not a superuser and cannot read or write across tenants |
| `make clean` | Remove `bin/` artefacts and coverage files |
| `make pin-base-images` | Fetch SHA digests and pin the Dockerfile base images |
| `make extract-schemas` | Derive `internal/eventschema/*.json` from `api/asyncapi.yaml` (runs Docker) |
| `make schema-pull` | Pull the `platform-schemagov` Docker image (`0.4`) |
| `make schema-validate` | Validate AsyncAPI + event schemas — 8 passes, no AWS credentials needed |
| `make schema-diff CURRENT=… PROPOSED=…` | Show compatibility diff between two schema files |
| `make schema-register` | Register the produced schemas (PascalCase staged copy) to Glue (requires `GLUE_REGISTRY_NAME`) |
| `make schema-verify` | Pre-deploy check that every produced schema definition is registered and `AVAILABLE` — the same lookup the pod runs at startup |
| `make schema-prune` | Dry-run: list orphaned Glue schemas; add `EXECUTE=true` to delete |

### Pre-push hook (CVE scanning)

`.githooks/pre-push` runs `make trivy` before every push — a Trivy CVE scan that fails on CRITICAL/HIGH/UNKNOWN vulnerabilities with a fix available. `.trivyignore` suppresses known accepted CVEs (each entry must carry an expiry date and a justification comment).

Skip the scan when needed:

```bash
SKIP_TRIVY=1 git push          # skip via env var
git push --no-verify           # skip via git flag
```

A push that only deletes remote refs (no commits) skips the scan automatically. If Docker is not running the hook exits with an error — start Docker or skip with one of the methods above.

### Database migrations

There is **one** migration, `internal/adapter/outbound/postgres/migrations/000001_schema.{up,down}.sql`. The service has never been deployed, so schema changes are folded into it rather than added as `000002_*` files — after pulling a schema change, run `make docker-reset` (drops local data) so `000001` re-applies. Migrations run at server start as the migrator role (`MIGRATION_DATABASE_URL`, direct to Postgres). Once the service ships, new changes become new, expand/contract-safe migration files.

### Running a single test

```bash
go test ./test/unit/user_service/... -run TestUserUpdate -v
go test ./test/unit/validator/... -run TestEmail -v
go test ./test/postgres/... -run TestRLSPolicyEnforcement -v
```

### Calling the API locally

```bash
# After make docker-up and make build:
./bin/iam-user-profile

# Get a user profile (self — lazy provision on first call)
curl -i http://localhost:8080/api/v1/users/a1b2c3d4-e5f6-7890-abcd-ef1234567890 \
  -H "x-user-id: a1b2c3d4-e5f6-7890-abcd-ef1234567890" \
  -H "x-tenant-id: f0e1d2c3-b4a5-6789-0fed-cba987654321"

# Update profile — all errors returned in one response
curl -i -X PATCH http://localhost:8080/api/v1/users/a1b2c3d4-e5f6-7890-abcd-ef1234567890 \
  -H "x-user-id: a1b2c3d4-e5f6-7890-abcd-ef1234567890" \
  -H "x-tenant-id: f0e1d2c3-b4a5-6789-0fed-cba987654321" \
  -H "Content-Type: application/json" \
  -d '{"display_name":"Alice Smith","timezone":"America/New_York","locale":"en-US","phone":"+12125551234"}'

# Set OOO availability
curl -i -X PUT http://localhost:8080/api/v1/users/a1b2c3d4-e5f6-7890-abcd-ef1234567890/availability \
  -H "x-user-id: a1b2c3d4-e5f6-7890-abcd-ef1234567890" \
  -H "x-tenant-id: f0e1d2c3-b4a5-6789-0fed-cba987654321" \
  -H "Content-Type: application/json" \
  -d '{"status":"ooo","ooo_from":"2026-07-01T00:00:00Z","ooo_until":"2026-07-14T23:59:59Z","note":"Annual leave"}'

# Provision a user (internal endpoint — requires iam-system role)
curl -i -X POST http://localhost:8080/api/v1/internal/users \
  -H "x-user-id: a1b2c3d4-e5f6-7890-abcd-ef1234567890" \
  -H "x-tenant-id: f0e1d2c3-b4a5-6789-0fed-cba987654321" \
  -H "x-tenant-roles: iam-system" \
  -H "Content-Type: application/json" \
  -d '{"user_id":"a1b2c3d4-e5f6-7890-abcd-ef1234567890","tenant_id":"f0e1d2c3-b4a5-6789-0fed-cba987654321","email":"alice.smith@acmecorp.com","username":"alice_smith","display_name":"Alice Smith"}'
```

---

### Developer tools

Two API documentation viewers are available when `APP_ENV` is not `prod` (in `prod` only with `DOCS_ENABLED=true`, behind `DOCS_AUTH_TOKEN`). Both use the BCBP Solutions brand theme (gradient, Poppins font, dark/light mode toggle).

| Tool | URL | Description |
|------|-----|-------------|
| **Swagger UI** | `http://localhost:8080/swagger/index.html` | Interactive REST API explorer — try-it-out, model schemas, authentication headers |
| **AsyncAPI viewer** | `http://localhost:8080/asyncapi` | Event contract browser — SNS message types, payload schemas, Glue wire-format docs, deep-linking to individual fields via `#schema-X.fieldName` |

The AsyncAPI viewer shows an environment badge (`DEV` / `STAGING` / `PROD`) driven by `APP_ENV` (green / amber / red). Search, expand/collapse per schema, copy field names, and light/dark mode are all built in — no CDN dependencies, rendered server-side. Messages render in two separate sections — **Published Messages** (this service is the producer — `SEND` badge) and **Consumed Messages** (this service is the subscriber — `RECEIVE` badge) — driven by the `published`/`consumed` tags in `api/asyncapi.yaml`.

```bash
# Open after make run
open http://localhost:8080/swagger/index.html
open http://localhost:8080/asyncapi
```

---

### Testing domain events locally

Every write that mutates a user (provision, update, availability change, delete) publishes a domain event through a **transactional outbox → SNS → SQS** pipeline. This section shows how to observe that pipeline end-to-end without deploying anything outside your laptop.

#### How the pipeline works

```
HTTP write
    │
    ▼
service layer  ──(same tx)──▶  outbox_events (Postgres)
                                      │
                               outbox runner (500 ms poll)
                                      │
                                      ▼
                               SNS topic: iam.user.events        (floci)
                                      │
                               SNS fan-out to: user-audit-q, user-authz-q, user-wf-q, delegation-cascade-q   (floci)
                                      │
                               your consumer / curl / floci-ui
```

The outbox insert is atomic with the business write — if the HTTP request succeeds (2xx) an event **will** appear in `outbox_events`. The runner delivers it to SNS within one poll interval (default 500 ms).

#### Step 1 — Start infrastructure

```bash
make docker-up
```

`docker-compose.yml` starts PostgreSQL, PgBouncer, Valkey, and **floci** — an open-source (MIT), always-free AWS emulator (drop-in LocalStack replacement). Unlike LocalStack Community, floci includes Glue Schema Registry in its free tier, so the real `GlueCodec` wire format runs locally out of the box (`GLUE_REGISTRY_NAME=iam-events` is the `.env-example` default). The floci init script (`scripts/init-floci.sh`) automatically creates:

| Resource | Type | ARN / URL |
|----------|------|-----------|
| `iam.user.events` | SNS topic | `arn:aws:sns:ap-south-1:000000000000:iam.user.events` |
| `user-audit-q` | SQS queue (all events) | `http://localhost:4566/000000000000/user-audit-q` |
| `user-authz-q` | SQS queue (UserUpdated, UserAvailabilityChanged, UserDeleted) | `http://localhost:4566/000000000000/user-authz-q` |
| `user-wf-q` | SQS queue (UserAvailabilityChanged, UserDeleted) | `http://localhost:4566/000000000000/user-wf-q` |
| `delegation-cascade-q` | SQS queue (`UserStatusChanged`) — iam-delegation's cascade queue | `http://localhost:4566/000000000000/delegation-cascade-q` |
| `tenant-lifecycle-user-profile-q` | SQS queue — **inbound**, this service's own consumer (`SQS_QUEUE_URL`) | `http://localhost:4566/000000000000/tenant-lifecycle-user-profile-q` |
| `delegation-ended-user-profile-q` | SQS queue — **inbound**, the DelegationEnded consumer (`DELEGATION_EVENTS_QUEUE_URL`) | `http://localhost:4566/000000000000/delegation-ended-user-profile-q` |

Every queue gets a `<name>-dlq` with a RedrivePolicy (`maxReceiveCount` 5). The two inbound queues' DLQs are required: `cmd/server` resolves them at startup (`consumer.RequireDLQ`) and platform-events forwards malformed messages, and messages still failing at `SQS_MAX_RECEIVE_COUNT` (4), to them.

Fan-out queues are subscribed to the topic with `RawMessageDelivery=true` — SQS bodies are plain JSON envelopes, not wrapped in an SNS notification object.

The two inbound queues are different from the four fan-out queues: they're not subscribers to `iam.user.events` — they're the queues *this service* consumes from (`TenantOffboarded`, produced in real environments by the Realm Provisioner on `iam.tenant.events`; `DelegationEnded`, produced by iam-delegation on `iam.delegation.events`). There's no local SNS topic or subscription for them, since there's no local producer; see Step 4a below to exercise them directly.

`init-floci.sh` runs as a floci ready hook. floci kills a hook that outlives `FLOCI_INIT_HOOKS_TIMEOUT_SECONDS` (default 30 s), and the script makes ~40 sequential AWS CLI calls, so `docker-compose.yml` sets it to `180`.

#### Step 2 — Verify SNS/SQS exist

Use the plain `aws` CLI inside the floci container (no local AWS CLI install needed):

```bash
# List SNS topics
docker compose exec floci \
  aws --region ap-south-1 sns list-topics

# List SQS queues
docker compose exec floci \
  aws --region ap-south-1 sqs list-queues

# Check queue depth (does not consume messages)
docker compose exec floci \
  aws --region ap-south-1 sqs get-queue-attributes \
    --queue-url http://floci:4566/000000000000/user-audit-q \
    --attribute-names ApproximateNumberOfMessages ApproximateNumberOfMessagesNotVisible
```

If the init script failed (check with `docker compose logs floci | grep -i error`), create the resources manually:

```bash
# Create SNS topic
docker compose exec floci \
  aws --region ap-south-1 sns create-topic --name iam.user.events

TOPIC_ARN=arn:aws:sns:ap-south-1:000000000000:iam.user.events

# Create user-audit-q (all events) and subscribe it
QUEUE_URL=$(docker compose exec floci \
  aws --region ap-south-1 sqs create-queue --queue-name user-audit-q \
    --query QueueUrl --output text)

QUEUE_ARN=$(docker compose exec floci \
  aws --region ap-south-1 sqs get-queue-attributes \
    --queue-url "$QUEUE_URL" --attribute-names QueueArn \
    --query 'Attributes.QueueArn' --output text)

docker compose exec floci \
  aws --region ap-south-1 sns subscribe \
    --topic-arn "$TOPIC_ARN" \
    --protocol sqs --notification-endpoint "$QUEUE_ARN" \
    --attributes RawMessageDelivery=true
```

#### Step 2b — Verify event delivery in the browser (floci-ui)

`make docker-up` also starts **floci-ui**, a web console for floci, at **http://localhost:4503**. It's a faster way to confirm an event landed on the right queue than shelling into the CLI each time:

1. Open **http://localhost:4503** → sidebar → **Integration → SQS**. You'll see all the queues `init-floci.sh` provisioned (`user-audit-q`, `user-authz-q`, `user-wf-q`, `tenant-lifecycle-user-profile-q`, ...), each with a **Messages** column.
2. Trigger an event (Step 4 below), then refresh — the matching queue's **Messages** count increments.
3. The UI shows queue metadata (message counts, ARN, retention) only, not message bodies or SNS topics/subscriptions — see Steps 5 and 2 above for the CLI equivalents.

#### Step 3 — Start the service

```bash
make run
```

The server connects to Postgres through PgBouncer (host port 5433 → PgBouncer container, transaction pooling). `MIGRATION_DATABASE_URL` points migrations directly at Postgres, bypassing PgBouncer's advisory-lock restrictions — use host port `5434` in local dev (docker-compose maps host `5434:5432`), or the in-cluster Postgres service on port `5432` in deployed environments.

#### Step 4 — Trigger an event

Generate a new UUID pair for user and tenant, then provision a user:

```bash
USER_ID=$(python3 -c 'import uuid; print(uuid.uuid4())')
TENANT_ID=$(python3 -c 'import uuid; print(uuid.uuid4())')

curl -s -X POST http://localhost:8080/api/v1/internal/users \
  -H "Content-Type: application/json" \
  -H "x-user-id:     $USER_ID" \
  -H "x-tenant-id:   $TENANT_ID" \
  -H "x-tenant-roles: iam-system" \
  -d "{\"user_id\":\"$USER_ID\",\"tenant_id\":\"$TENANT_ID\",
       \"email\":\"alice@acmecorp.com\",\"display_name\":\"Alice Smith\"}" | jq .
```

A `200` response means the user row and the `UserProvisioned` outbox event were committed atomically (LLD §8.8.15 — provisioning returns 200 OK whether the row was newly created or an existing enrichment returned). Expect the message in SQS within ~500 ms.

Other events you can trigger:

```bash
# UserUpdated — change display name or availability
curl -s -X PATCH http://localhost:8080/api/v1/users/$USER_ID \
  -H "Content-Type: application/json" \
  -H "x-user-id: $USER_ID" -H "x-tenant-id: $TENANT_ID" \
  -d '{"display_name":"Alice B. Smith"}' | jq .

# UserAvailabilityChanged
curl -s -X PUT http://localhost:8080/api/v1/users/$USER_ID/availability \
  -H "Content-Type: application/json" \
  -H "x-user-id: $USER_ID" -H "x-tenant-id: $TENANT_ID" \
  -d '{"status":"busy"}' | jq .

# UserDeleted (with UserStatusChanged, emitted in the same transaction)
curl -s -X DELETE http://localhost:8080/api/v1/internal/users/$USER_ID \
  -H "x-user-id: $USER_ID" -H "x-tenant-id: $TENANT_ID" \
  -H "x-tenant-roles: iam-system" | jq .
```

#### Step 4a — Trigger the inbound path (`TenantOffboarded`)

Everything above is the *outbound* direction (this service publishing). This service also **consumes** two events — `TenantOffboarded` on `tenant-lifecycle-user-profile-q` and `DelegationEnded` on `delegation-ended-user-profile-q`, both created in Step 1. There's no local SNS topic for them (no local producer), so exercise a consumer by sending directly to its queue — `TenantOffboarded` shown here:

```bash
docker compose exec floci \
  aws --region ap-south-1 sqs send-message \
    --queue-url http://floci:4566/000000000000/tenant-lifecycle-user-profile-q \
    --message-body "{\"id\":\"$(python3 -c 'import uuid; print(uuid.uuid4())')\",\"type\":\"TenantOffboarded\",\"source\":\"iam-realm-provisioner\",\"specversion\":\"1\",\"tenant_id\":\"$TENANT_ID\",\"time\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",\"data\":{\"tenant_id\":\"$TENANT_ID\"}}"
```

The service's SQS consumer picks this up, dedups on `id` against `processed_events`, and scrubs every not-already-deleted `users` row for `tenant_id` to the same PII-erased state as a per-user GDPR delete (LLD §8.7a) — a `UserDeleted` event is emitted per affected user via the transactional outbox, so downstream services (Audit, AuthZ, Workflow) react to each deletion exactly as they would for an individual user delete. Confirm with:

```bash
docker compose exec postgres \
  psql -U user_profile_migrator -d user_profile -c \
  "SELECT id, status, display_name, email FROM users WHERE tenant_id = '$TENANT_ID';"
```

#### Step 5 — Read messages from SQS

```bash
# Receive up to 10 messages (makes them invisible for 30 s, does NOT delete them)
docker compose exec floci \
  aws --region ap-south-1 sqs receive-message \
    --queue-url http://floci:4566/000000000000/user-audit-q \
    --max-number-of-messages 10 | jq '.Messages[].Body | fromjson'
```

Example output for a `UserProvisioned` event:

```json
{
  "id":             "019ee815-610d-73d8-87fa-ad523fe75a33",
  "type":           "UserProvisioned",
  "source":         "iam-user-profile",
  "tenant_id":      "f0e1d2c3-b4a5-6789-0fed-cba987654321",
  "subject":        "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
  "actor":          "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
  "trace_id":       "425f7b61f1af064f3b84e42503a3e4d1",
  "time":           "2026-06-21T02:49:35.757252Z",
  "specversion":    "1",
  "data": {
    "user_id":    "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
    "email":      "alice@acmecorp.com",
    "source":     "local",
    "created_at": "2026-06-21T02:49:35.747656Z"
  }
}
```

> **`tenant_id` is in the envelope, not the payload.** Read it from the top-level `tenant_id` field — it is intentionally absent from `payload`.

To delete a message after inspecting it (so it does not reappear after the visibility timeout):

```bash
RECEIPT=$(docker compose exec floci \
  aws --region ap-south-1 sqs receive-message \
    --queue-url http://floci:4566/000000000000/user-audit-q \
    --max-number-of-messages 1 \
    --query 'Messages[0].ReceiptHandle' --output text)

docker compose exec floci \
  aws --region ap-south-1 sqs delete-message \
    --queue-url http://floci:4566/000000000000/user-audit-q \
    --receipt-handle "$RECEIPT"
```

#### Step 6 — Inspect the outbox in Postgres

The outbox table is the ground truth for what was enqueued and whether it was delivered:

```bash
# All events — published and pending
docker compose exec postgres \
  psql -U user_profile_migrator -d user_profile -c \
  "SELECT id, event_type, attempts,
          published_at IS NOT NULL AS published,
          last_error
   FROM outbox_events
   ORDER BY created_at DESC LIMIT 20;"

# Events that failed and were moved to the dead-letter table
docker compose exec postgres \
  psql -U user_profile_migrator -d user_profile -c \
  "SELECT id, event_type, attempts, last_error, created_at
   FROM outbox_dead_letters
   ORDER BY created_at DESC LIMIT 10;"
```

| Column | Meaning |
|--------|---------|
| `published_at IS NOT NULL` | Runner delivered to SNS; row will be pruned later |
| `attempts > 0`, `published_at IS NULL` | Delivery failed at least once; runner will retry |
| `last_error` | Last SNS error string (e.g. `404 NotFound` when topic missing) |
| Row in `outbox_dead_letters` | Exhausted `OUTBOX_MAX_ATTEMPTS` (default 5); requires manual reprocessing |

#### Step 7 — Browse resources in floci-ui

See Step 2b above — floci-ui at **http://localhost:4503** is the visual resource browser for this stack (no licence or auth token needed; floci is always free). Use `docker exec ... aws` (Steps 2–5 above) for anything floci-ui doesn't show yet (message bodies, SNS topics/subscriptions).

#### Troubleshooting events

| Symptom | Likely cause | Fix |
|---------|-------------|-----|
| SQS queue is empty after a successful write | SNS topic or SQS subscription was not created | Run Step 2 manual setup commands |
| `outbox_events` row has `last_error` containing `404 NotFound` | Topic ARN in `SNS_TOPIC_ARN` does not match the created topic | Verify topic exists; recreate with Step 2 commands |
| `outbox_events` is empty after a write | Event was published and the row was pruned, **or** the write did not go through | Re-check the HTTP response code; a `2xx` guarantees the outbox row was committed |
| Messages keep reappearing after `receive-message` | Normal — `receive-message` only hides messages (visibility timeout). Use `delete-message` to remove them permanently |
| `NewGlueCodec` fails at startup with `resolve glue schema ... by definition` | The Glue registry has no version matching this build's embedded schema definition (common when `GLUE_REGISTRY_NAME` is set but floci hasn't finished its ready-hook yet, a schema file changed since floci started, or a schema was renamed without updating `scripts/init-floci.sh`) — versions are resolved by definition, never "latest" | Run `scripts/init-floci.sh` (dev) or `make schema-verify` (any env) to confirm the five expected schemas exist, or leave `GLUE_REGISTRY_NAME` empty to use `NoopCodec` |
| `panic: DLQ preflight: queue … has no usable RedrivePolicy` at startup | A configured inbound queue (`SQS_QUEUE_URL` / `DELEGATION_EVENTS_QUEUE_URL`) has no DLQ — dead-lettered messages would be lost | Give the queue a RedrivePolicy (`scripts/init-floci.sh` does locally), or leave the URL empty for an idle consumer |
| Inbound message lands in `<queue>-dlq` | Malformed envelope / non-UUID `id` (the inbox cannot dedup it) / Glue decode failure — forwarded at once; a message the service rejects as never-succeeding (`DLQReason` `invalid_tenant_id`, `consumed_schema_violation`, `tenant_id_mismatch` — e.g. a `TenantOffboarded` whose payload tenant differs from the envelope's); or the handler failed `SQS_MAX_RECEIVE_COUNT` times | Read its `DLQReason` attribute; fix the cause; redrive the DLQ (`docs/observability/runbooks.md#iamuserprofileinbounddeadlettered`) |
| `floci` never reports healthy / `app`'s `depends_on` hangs | `init-floci.sh` is still provisioning (~40 sequential `aws` CLI round-trips) or failed partway — including floci killing the hook at `FLOCI_INIT_HOOKS_TIMEOUT_SECONDS` | Check `docker compose logs floci`; the healthcheck polls for the last resource the script creates (the `UserDeleted` Glue schema), so a slow but successful run just needs more time. If the hook was killed, raise `FLOCI_INIT_HOOKS_TIMEOUT_SECONDS` (compose sets `180`) and `make docker-reset` |

---

## Testing

- Tests live under **`test/`** (separate package tree from `internal/`), plus white-box tests next to the code in `internal/` and `cmd/` — `make test-unit` runs both.
- Always use `-coverpkg=./internal/...,./pkg/...` when measuring coverage; `make cover` handles this correctly.
- **Testcontainers:** PostgreSQL and Valkey integration tests spin up real containers. Docker must be running. Pass `-short` to skip integration tests without Docker.
- **`test/fixtures/`** provides shared fakes: `FakeAvailabilityRepo`, `MockCache`, `FailingMockCache`, `FakeTxRunner`, `MockContextEventPublisher`, `NewUser`, `NewRequestContext`, and `InitMetrics()` / `TestObservabilityConfig()` — the single gincommon identity (`service="iam-user-profile"`, `environment="test"`) every test binary must use (gincommon rejects a second identity and validates Tier 3 names against the `iam_user_profile_` prefix).
- **Suites:** `make test-unit` (no Docker), `make test-postgres` (RLS + DB), `make test` (unit + postgres + integration), `make test-ci` (the same with `-race` and merged coverage — the CI gate), `make test-e2e` (separate, `-tags=e2e`).
- **Observability standard:** `internal/adapter/outbound/metrics/standard_test.go` runs the production registration order (no library collector refused, scrape passes the registry validator); `make metrics-lint` runs platform-gincommon's `metricslint` on the scrape it writes.

### Coverage targets

| Package | Gate | Notes |
|---------|------|-------|
| `internal/core/service/validator.go` | **100%** | All branches tested; run `make cover-func` to verify |
| `internal/core/service/...` | **100%** | All service layer branches covered by unit tests |
| `internal/adapter/...` | ≥70% | Handler + adapter coverage; postgres adapter covered by `test/postgres/` |

---

## Environment variables

| Variable | Example | Default | Purpose |
|----------|---------|---------|---------|
| `APP_NAME` | `iam-user-profile` | `iam-user-profile` | The observability identity: `service` label on every metric and OTel `service.name`, in **both** binaries (server and signature-erasure CronJob). Helm sets it explicitly and its alert rules filter on it (`iam-user-profile.metricsService`) — keep it `iam-user-profile` (gincommon only accepts Tier 3 metric names under this service's `iam_user_profile_` prefix) |
| `APP_ENV` | `local` / `dev` / `test` / `staging` / `prod` | `dev` | Zap log format; OTLP insecure default; controls whether dev tools (`/swagger`, `/asyncapi`) are served and the AsyncAPI page's environment badge; relaxes the required-env checks in `local`/`dev`/`test`; the `environment` label on every metric. Any other value (e.g. `production`, `development`) aborts startup |
| `OBSERVABILITY_DOMAIN` | `iam` | `iam` (set in code) | `domain` label on every metric (Enterprise Platform Observability Standard); the code sets `Config.Domain="iam"` explicitly |
| `APP_PORT` | `8080` | `8080` | HTTP listen port (API) |
| `BUILD_VERSION` | `v0.2.0` | `dev` | `version` label/identity of both binaries (set by `make run`/the image build) |
| `METRICS_PORT` | `9090` | `9090` | `/metrics` listen port — a separate `http.Server` from `APP_PORT`, so a NetworkPolicy can grant Prometheus scrape access without also granting API access |
| `DATABASE_URL` | `postgres://...` | — | Full DSN (overrides individual `PG_*` vars). In `prod`/`staging` it — like `MIGRATION_DATABASE_URL` and `SYSTEM_DATABASE_URL` — must carry `sslmode=require`, `verify-ca` or `verify-full`, or startup aborts |
| `PG_HOST` | `localhost` | — | PostgreSQL host |
| `PG_PORT` | `5433` | `5432` | PostgreSQL port; `5433` in local dev (PgBouncer) |
| `PG_USER` | `user_profile_app` | — | PostgreSQL user |
| `PG_PASSWORD` | `devpassword` | — | PostgreSQL password |
| `PG_DBNAME` | `user_profile` | — | Database name |
| `PG_SSLMODE` | `disable` / `require` | `require` | TLS mode; set `disable` for local dev. In `prod`/`staging` a value other than `require`/`verify-ca`/`verify-full` aborts startup |
| `PG_BOUNCER_MODE` | `true` / `false` | `false` (prod); `true` (local dev) | Enables simple-query protocol; required when pool routes through PgBouncer transaction pooling |
| `MIGRATION_DATABASE_URL` | `postgres://...@localhost:5434/...` | — | **Required whenever `PG_BOUNCER_MODE=true`** — even with `DATABASE_URL` set, which points at PgBouncer too (`validateRequiredEnv` aborts startup otherwise); without PgBouncer it falls back to the app DSN. Direct Postgres DSN for migrations, no statement timeout applied (bypasses PgBouncer — advisory locks are session-scoped). In local dev use host port `5434` (docker-compose maps `5434:5432`); in deployed environments use the in-cluster Postgres service on port `5432`. Must NOT point at PgBouncer. |
| `SYSTEM_DATABASE_URL` | `postgres://user_profile_migrator:...@postgres:5432/user_profile?sslmode=require` | — | **LLD §4.4** BYPASSRLS pool DSN. Used by the erasure reconciler, the OOO expiry sweep, and the compliance-metric exporters (`runProvisionalStaleExporter`, `runSignatureErasurePendingExporter`, `runRLSViolationExporter`). Must target a role with `BYPASSRLS` that **can write** — such as `user_profile_migrator` (the reconciler, OOO sweeps and RLS export UPDATE through it). A read-only role (e.g. the SELECT-only `admin_readonly` compliance role) is rejected: both binaries refuse to start, outside dev, on a system role without `BYPASSRLS` or without UPDATE. **Required outside dev** (`APP_ENV` other than `local`/`dev`/`test`): `cmd/server` (`validateRequiredEnv`) and `cmd/reconciler` refuse to start without it. In dev it falls back to `DATABASE_URL` with a startup warning, and cross-tenant queries then return 0 rows under RLS. Helm passes it from the Secret (`envFromSecret`). |
| `PG_MAX_CONNS` | `10` | `10` | Pool max connections |
| `PG_MIN_CONNS` | `0` | `0` | Pool min idle connections |
| `PG_SLOW_QUERY_THRESHOLD` | `200ms` | `200ms` | Log queries slower than this |
| `PG_STATEMENT_TIMEOUT` | `5s` | `5s` | platform-pgcommon `Config.StatementTimeout`, applied per transaction with `SET LOCAL` (holds behind PgBouncer); not applied to migrations |
| `PG_LOCK_TIMEOUT` | `2s` | `2s` | platform-pgcommon `Config.LockTimeout` (`SET LOCAL lock_timeout`); an expired lock wait (SQLSTATE 55P03) is a 503 `dependency_unavailable` |
| `VALKEY_URL` | `rediss://localhost:6379` | — | Valkey / Redis connection string. **Must use `rediss://` scheme in `prod` and `staging` (`APP_ENV`)** — plaintext URL causes startup failure in those environments. |
| `SNS_TOPIC_ARN` | `arn:aws:sns:...` | — | SNS topic for `iam.user.events`. Required outside dev; empty in dev → a no-op publisher marks outbox rows published without sending them |
| `SQS_QUEUE_URL` | `https://sqs...` | — | `TenantOffboarded` consumer queue (`tenant-lifecycle-user-profile-q`; empty = consumer idle). **Required outside dev** (`validateRequiredEnv`; dev may leave it empty), and the Helm prod render guard requires it. |
| `SQS_CONCURRENCY` | `2` | `2` | Concurrent message handler goroutines |
| `SQS_MAX_MESSAGES` | `10` | `10` | Messages per `ReceiveMessage` poll |
| `SQS_WAIT_SECONDS` | `20` | `20` | Long-poll wait time |
| `SQS_VISIBILITY_TIMEOUT` | `30s` | `30s` | Message visibility timeout while a handler runs |
| `SQS_MAX_RECEIVE_COUNT` | `4` | `0` (no consumer-side threshold) | Deliveries after which platform-events forwards a still-failing message to the queue's DLQ (`WithDLQForwarding`); keep strictly below the queues' RedrivePolicy `maxReceiveCount` (5) |
| `SQS_RETRY_BACKOFF` / `SQS_MAX_RETRY_BACKOFF` | `60s` / `15m` | `0` (off) / `15m` | Retry backoff for a message that is not settled (platform-events v2.1 `WithRetryBackoff`): hidden for base·2^(n-1) after its n-th delivery, capped, with jitter — ~1m, 2m, 4m before the 4th-delivery dead-letter, so a dependency outage no longer dead-letters scrubs and pointer clears that would succeed. Local: `5s` / `1m` |
| `SQS_DRAIN_TIMEOUT` | `10s` | `30s` (library) | How long consumer `Stop()` waits for in-flight handlers; 10 s (both consumers stop in parallel) keeps the sequential shutdown (preStop 5 s + HTTP 30 s + outbox 30 s + SQS + pool 5 s) inside the 85 s grace period. `SQS_HANDLER_TIMEOUT` is deliberately unset (a large tenant scrub must not be cut off) |
| `SQS_QUEUE_DEPTH_INTERVAL` | `60s` (Helm) | `0` (off) | `platform_queue_depth` / `platform_dlq_depth` sampling interval (Proposed metrics) |
| `DELEGATION_EVENTS_QUEUE_URL` | `http://localhost:4566/.../delegation-ended-user-profile-q` | — | DelegationEnded consumer queue (empty = idle); shares the `SQS_*` settings above. **Required outside dev** (`validateRequiredEnv`; dev may leave it empty), and the Helm prod render guard requires it. |
| `AWS_REGION` | `ap-south-1` | `ap-south-1` | AWS region. **Validated at startup**: value must start with a known geo prefix (`us-`, `eu-`, `ap-`, `ca-`, `sa-`, `af-`, `me-`, `il-`, `mx-`); invalid values panic |
| `AWS_ACCESS_KEY_ID` | `test` | — | Local/floci only. Deployed pods use IRSA — the Helm chart passes no static AWS keys (reference IAM policy, Terraform snippet, and setup guide live under [`deploy/iam/`](deploy/iam/)) |
| `AWS_SECRET_ACCESS_KEY` | `test` | — | Local/floci only (see `AWS_ACCESS_KEY_ID`) |
| `AWS_ENDPOINT_URL` | `http://localhost:4566` | — | floci endpoint (leave unset in production) |
| `GLUE_REGISTRY_NAME` | `iam-events` | `iam-events` (local dev) | AWS Glue Schema Registry name; leave blank to fall back to `NoopCodec` (allowed only in dev — required outside it). The registry **ARN** is not an env var: it is only the IAM policy's `glue_registry_arn` input ([`deploy/iam/`](deploy/iam/)) |
| `S3_BUCKET` | `user-profile-signatures` | — | S3 bucket for signature images. Always required (Helm passes it from the Secret) |
| `S3_PRESIGN_EXPIRY_SECONDS` | `300` | `300` | Presigned URL TTL — must be 30–900, startup fails otherwise; the presign response reports it |
| `S3_REPLICA_BUCKET` | `user-profile-signatures-replica` | — | **LLD §8.7 K2. Signature-erasure CronJob only** (Helm `signatureErasure.replicaBucket`; the API server never erases and has no replica access). Cross-region CRR replica bucket name. When set, `ObjectStore.DeleteAllVersions` sweeps BOTH primary and replica during GDPR erasure (S3 does not replicate version-specific deletes). Leave empty for single-region deployments. |
| `S3_REPLICA_REGION` | `eu-west-1` | — | Region of the replica bucket. If the replica is in the same region as the primary, leave empty. |
| `OTEL_TRACES_SAMPLER_RATIO` | `1.0` (dev) | `0.1` (Helm) | platform-gincommon head-sampling ratio for root spans. OTel `service.name` is `APP_NAME` — there is no `OTEL_SERVICE_NAME` (the identity is passed to `InitTracingWithConfig` explicitly) |
| `LOG_LEVEL` / `LOG_SAMPLING` | `debug` / `false` | `info` / `false` (Helm) | platform-gincommon logger |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `none` (`.env-example`, docker-compose — no collector runs locally) | `""` → `localhost:4317` (Helm: set your collector) | OTLP/gRPC collector; `none` (or `OTEL_TRACES_EXPORTER=none`) disables trace export but keeps trace/request IDs (platform-gincommon v1.6.0) |
| `OTEL_PROPAGATOR_BAGGAGE` / `OTEL_TRACES_IGNORE_REMOTE_PARENT_SAMPLED` | `false` / `false` | `false` / `false` (Helm) | platform-gincommon: W3C baggage propagation; whether to ignore an incoming parent's sampled flag |
| `OTEL_EXPORTER_OTLP_INSECURE` | `true` | `true` in dev | Plaintext OTLP (set `false` in production) |
| `OUTBOX_POLL_INTERVAL` | `500ms` | `500ms` | Transactional outbox poll frequency |
| `OUTBOX_BATCH_SIZE` | `50` | `50` | Events per outbox batch |
| `OUTBOX_MAX_ATTEMPTS` | `5` | `5` | Max outbox retry attempts before dead-letter |
| `OUTBOX_DRAIN_TIMEOUT` | `30s` | `30s` | Time to wait for in-flight outbox publishes to complete during graceful shutdown |
| `OUTBOX_PUBLISH_CONCURRENCY` | `4` | `1` | Number of concurrent SNS publish goroutines in the outbox runner |
| `OUTBOX_PUBLISH_TIMEOUT` | `10s` | (platform default) | Per-message publish timeout for SNS calls |
| `OUTBOX_STARTUP_JITTER` | `2s` | `0` | Random delay before the first outbox poll cycle (prevents thundering herd on deployment) |
| `OUTBOX_CLAIM_LEASE_DURATION` | `10m` | `10m` | How long the outbox runner leases a batch before another runner can claim it |
| `OUTBOX_RETENTION_DAYS` | `8` | `8` | Days to retain published `outbox_events` rows before `PrunePublished` deletes them. Independent of `PROCESSED_EVENTS_TTL_DAYS` — one is the outbox's own retention, the other is the SQS consumer's dedup ledger |
| `SIGNATURE_ERASURE_RECONCILE_BATCH` | `100` | `100` | Max user rows processed per signature-erasure reconcile tick |
| `PROMETHEUS_PUSHGATEWAY_URL` | `http://pushgateway:9091` | — (no push) | Signature-erasure CronJob only: Pushgateway its run's metrics are pushed to (job `iam-user-profile-reconciler`, grouping `cronjob="signature-erasure"`). A CronJob pod is never scraped, so without it `iam_user_profile_signature_erasure_failed_total` never reaches Prometheus. **Required outside dev** — `cmd/reconciler` exits without it; empty in dev = no push |
| `PROCESSED_EVENTS_TTL_DAYS` | `8` | `8` | Days to retain processed SQS event IDs in `processed_events` before pruning via platform-events' `inbox.Store.Prune`, per consumer (PE-1: strictly > 7-day SQS lifetime) |
| `CACHE_TTL_SECONDS` | `300` | `300` | Base TTL in seconds for Valkey cache entries (actual TTL = base ± 30 s jitter). Invalidation tombstones are a fixed 60 s. Valid range: 60–3600; out-of-range or non-integer values log a `Warn` and fall back to 300 s (never blocks startup) |
| `OOO_SWEEP_INTERVAL_SECONDS` | `60` | `60` | Interval of the OOO sweep (activates scheduled windows, then expires ended ones) |
| `RAG_SERVICE_URL` | `http://localhost:8081` | — | RAG & Generation service (LLM model allow-list). Required outside dev |
| `RAG_MODELS_CACHE_TTL` | `5m` | `5m` | Cache TTL for allowed model list |
| `FALLBACK_LLM_MODELS` | `claude-sonnet-4-6,claude-haiku-4-5` | (built-in list) | Comma-separated override for the LLM model allow-list; used when RAG service is unavailable or returns no models |
| `DOCS_AUTH_TOKEN` | `<random-secret>` | — | Bearer token required to access `/swagger` and `/asyncapi` when `APP_ENV=prod`. Fails closed: with `DOCS_ENABLED=true` but no token, the docs routes return 404 (startup warning logged) |
| `DOCS_ENABLED` | `true` / `false` | — | When `APP_ENV=prod`, opt-in to serving `/swagger` and `/asyncapi` (also needs `DOCS_AUTH_TOKEN`); ignored outside `prod`, where the docs are always served |

---

## Deployment (Helm)

`deploy/helm/` deploys the server (Deployment, HPA, PDB, Service, ServiceMonitor, PrometheusRule, Ingress or Envoy Gateway HTTPRoute + SecurityPolicy (CORS) + BackendTrafficPolicy (gateway rate limit)) and the signature-erasure CronJob from **one image**. Both get the same `env` map and Secret keys.

| Piece | What to provide |
|---|---|
| **Secret** (`existingSecret`, recommended; or `secretValues` for dev/CI) | Exactly the `envFromSecret` keys: `DATABASE_URL`, `MIGRATION_DATABASE_URL`, `SYSTEM_DATABASE_URL`, `VALKEY_URL`, `SNS_TOPIC_ARN`, `S3_BUCKET`. Every key must exist (`secretKeyRef` is not optional); with `secretValues` the chart refuses to render an empty one |
| **AWS access** | IRSA, **one least-privilege role per binary** (policy v1.4). API server: `serviceAccount.annotations` → [`deploy/iam/policy.json`](deploy/iam/policy.json) (signature upload/read, SNS, both inbound queues **and their DLQs**, Glue). Signature-erasure CronJob: its own ServiceAccount (`<fullname>-reconciler`; `signatureErasure.serviceAccount.name` is required when `create: false` — it must never share the server's), `signatureErasure.serviceAccount.annotations` → [`deploy/iam/reconciler-policy.json`](deploy/iam/reconciler-policy.json) (S3 version list/delete only). The chart passes no static AWS keys; see [`deploy/iam/README.md`](deploy/iam/README.md) for the rollout order |
| **`env` overrides** | At least `SQS_QUEUE_URL`, `DELEGATION_EVENTS_QUEUE_URL`, `GLUE_REGISTRY_NAME`, `RAG_SERVICE_URL`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `PROMETHEUS_PUSHGATEWAY_URL`; the rest have production defaults in `values.yaml` |
| **Graceful shutdown** | `terminationGracePeriodSeconds: 85` = `preStopSleepSeconds` (5 s, lets the gateway drop the pod first) + HTTP drain (30 s) + outbox drain (`OUTBOX_DRAIN_TIMEOUT` 30 s) + SQS drain (`SQS_DRAIN_TIMEOUT` 10 s, both consumers in parallel) + pool drain (5 s) + 5 s buffer — the steps run in sequence, so raise the grace period with any of them |
| **Scheduling / rollout** | `topologySpreadConstraints` (hostname skew ≤ 1, zone best-effort) instead of hard anti-affinity, so the HPA can scale past the node count; rollouts surge (`maxSurge: 1`, `maxUnavailable: 0`) |
| **Gateway** | `ingress.blockedPathPrefixes` (default `/api/v1/internal`) are matched with no backend — internal routes are not reachable through the public gateway; identity headers are not in the CORS allow-list (the gateway's authentication sets them) |
| **Network policy** | `networkPolicy.enabled` (default on): API ingress only from the gateway namespace/pods and from **`networkPolicy.internalCallers`** — an explicit allow-list of in-cluster peers (`podSelector`/`namespaceSelector` matchLabels; defaults `iam-event-consumer`, `iam-delegation`, `iam-org-membership`, plus placeholder `rag-generation`/`ai` and `tender-service`/`workflow` entries to verify per environment; `[]` admits none), and from **`llmWorkersCaller`** (default on: pods labelled `app.kubernetes.io/name: llm-workers` in namespace `llm-workers`; the chart fails on an empty `podSelector` or `namespaceSelector`). Any admitted pod can claim `iam-system`, so list only real internal callers. `/metrics` only from the monitoring namespace. The reconciler pods get their own NetworkPolicy (`<fullname>-reconciler`: no ingress, same egress as the server) |
| **Autoscaling** | HPA 3–10 replicas on CPU (70 %) and memory (75 %). The RPS metric is opt-in — `autoscaling.targetRPSPerReplica` defaults to `0` (off); enable it only after prometheus-adapter serves `platform_http_requests_per_second` ([`deploy/monitoring/README.md`](deploy/monitoring/README.md)) — an HPA with an unavailable metric never scales down |
| **Prod guard** | In `prod`/`staging` the chart refuses to render without `env.GLUE_REGISTRY_NAME`, `env.RAG_SERVICE_URL` (the pod would crash-loop), `env.SQS_QUEUE_URL`, `env.DELEGATION_EVENTS_QUEUE_URL` (a blank one idles a consumer silently) and, when `signatureErasure.enabled`, `env.PROMETHEUS_PUSHGATEWAY_URL` |
| **Release deploy** | `release.yml` needs the `HELM_EXISTING_SECRET` repository/environment variable (the Secret name) and takes an optional `HELM_VALUES_FILE` (the environment's values file — `deploy/helm/values-{dev,staging,prod}.yaml`; staging and prod still need the render-required URLs filled in) |
| **Migrations / rollback** | Migrations run at pod start (today a single `000001_schema`, see *Database migrations*); once deployed, new ones must be **expand/contract**: old and new pods share the schema during a rollout, and after `helm rollback` the older image continues on the newer schema (logged as a warning) instead of crash-looping |

Startup failures are deliberate for misconfiguration — the panic or log line names the variable:

| Symptom | Cause | Fix |
|---|---|---|
| `startup aborted … SYSTEM_DATABASE_URL` (server) / `SYSTEM_DATABASE_URL is required outside dev` (CronJob) | No BYPASSRLS DSN outside `local`/`dev`/`test` — the fallback would silently RLS-filter every cross-tenant sweep to zero rows | Add `SYSTEM_DATABASE_URL` (a `BYPASSRLS` role) to the Secret |
| `startup aborted … MIGRATION_DATABASE_URL: required when PG_BOUNCER_MODE=true` | Migrations need a session-scoped advisory lock, which PgBouncer transaction pooling breaks — `DATABASE_URL` points at PgBouncer too | Set `MIGRATION_DATABASE_URL` to direct Postgres (port 5432) |
| `panic: DLQ preflight: queue … has no usable RedrivePolicy` | A configured inbound queue has no DLQ | Add a RedrivePolicy (`maxReceiveCount` > `SQS_MAX_RECEIVE_COUNT`), or leave its URL empty |
| `panic: init glue codec …` | An embedded event schema is not registered/`AVAILABLE` in `GLUE_REGISTRY_NAME` (lookup bounded to 20 s) | `make schema-verify`; see [`docs/runbook-schema-registry.md`](docs/runbook-schema-registry.md) |
| `startup aborted … must set sslmode=require, verify-ca or verify-full` / `PG_SSLMODE: must be require…` | A Postgres DSN without TLS in `prod`/`staging` | Add `sslmode=require` (or `verify-*`) to every DSN |
| `system database role … cannot bypass row-level security` / `… lacks UPDATE on users / rls_violation_log` | `SYSTEM_DATABASE_URL` points at a non-BYPASSRLS or read-only role | Use the BYPASSRLS migrator role (or a dedicated BYPASSRLS role with write grants) |
| `PROMETHEUS_PUSHGATEWAY_URL is required outside dev` (CronJob) | No Pushgateway configured for the reconciler | Set `env.PROMETHEUS_PUSHGATEWAY_URL` |
| `helm upgrade` fails: `env.<KEY> is required when env.APP_ENV=prod` | The prod render guard | Set it (`GLUE_REGISTRY_NAME`, `RAG_SERVICE_URL`, both queue URLs, `PROMETHEUS_PUSHGATEWAY_URL`) in the environment's values file |
| Release job: `Set the HELM_EXISTING_SECRET …` | The repository/environment variable is missing | Set `HELM_EXISTING_SECRET` (and optionally `HELM_VALUES_FILE`) |
| `startup aborted … VALKEY_URL: must use rediss://` | Plaintext Valkey in `staging`/`prod` | Use `rediss://` |

---

## Observability

Everything goes through the platform libraries and follows the Enterprise Platform Observability Standard — [`docs/observability/`](docs/observability/README.md) is the reference: how the identity (`domain="iam"`, `service="iam-user-profile"`, `environment`) is set, which library records which metric, the generated [metric inventory](docs/observability/metric-registry.md), renamed metric names, and a [runbook](docs/observability/runbooks.md) for every alert.

- **Metrics** on `METRICS_PORT` (9090) via `gincommon.MetricsHandler()`: gincommon (HTTP), platform-events (outbox, SNS/SQS, consumer lifecycle, DLQ, inbox duplicates), platform-pgcommon (`pool="default"` and `pool="system"`), and this service's registry-built Tier 2/3 collectors.
- **Scraping:** the ServiceMonitor sets `honorLabels: true` so the app's `service` label is not overwritten by prometheus-operator's target label; the CronJob is never scraped and pushes to `PROMETHEUS_PUSHGATEWAY_URL` at the end of each run.
- **RLS violations:** `iam_rls_violations_total` is exported every minute by claiming unexported `rls_violation_log` rows (`FOR UPDATE SKIP LOCKED`, stamped `exported_at`), so each row is counted exactly once across replicas and `sum()` over pods is the true count.
- **Alerts:** 19 rules, identical in `deploy/monitoring/app-alerts.yml` and the Helm PrometheusRule, each with a `runbook` annotation; `service=` selectors use `APP_NAME`, never the release name. Includes `IAMUserProfileQueueDepthHigh` (fires when `platform_queue_depth > 100` for 5 min; requires `SQS_QUEUE_DEPTH_INTERVAL` to be set — Helm default `60s`).
- **Traces:** `gincommon.InitTracingWithConfig` in both binaries; `db.query` spans via `gincommon.NewSpanTracer`; S3 operations (PresignPut/Get, ComputeHash, DeleteAllVersions) and Glue schema lookups emit their own spans under `iam-user-profile/s3` and `iam-user-profile/glue` instrumentation scopes; `OTEL_EXPORTER_OTLP_ENDPOINT=none` turns export off.
- **Cache metrics:** `iam_user_profile_cache_hits_total{operation}` and `iam_user_profile_cache_misses_total{operation}` track Valkey read outcomes per key prefix (user/llmctx/sig/llmprefs/notif).
- **CI:** `make metrics-lint` (also in `make ci` and Validate / Quality).

---

## Security

| Topic | Guidance |
|-------|---------|
| **Trust boundary** | `x-user-id`, `x-tenant-id`, and `x-tenant-roles` must be injected by a **trusted API gateway** after authentication. Never allow clients to set these headers directly. The shared Envoy Gateway enforces this — it removes client-supplied values and sets them from validated JWT claims (accepted infrastructure dependency; see *Infrastructure dependencies*). |
| **Row-Level Security** | Every PostgreSQL query runs with `app.user_id` and `app.tenant_id` GUCs set. RLS policies enforce tenant isolation at the database layer. A missing or mismatched GUC fails closed. |
| **Signature scope** | `object_key` must be exactly the presign-issued `<tenant_id>/<user_id>/signature` before any S3 operation — a user can never bind (and later trigger erasure of) another user's object. Server-side SHA-256 verification prevents object substitution attacks. |
| **Rate limiting** | `POST /users:batch` is rate-limited per caller (20 req/s, burst 5) — each unique `x-user-id` gets an independent in-process token bucket; idle buckets are evicted after 1 hour. Signature presign endpoint is rate-limited (10 req/min per caller) via a shared Valkey fixed-window counter; on a cache error it falls back to a per-replica in-memory counter, so a Valkey outage neither blocks uploads nor removes the limit. All rate-limited endpoints return `X-RateLimit-*` headers on every response. |
| **Input validation** | All write endpoints return all validation errors (not fail-fast) as structured 422 responses. Validation logs emit field and code only — no PII values are logged. |
| **PII / GDPR** | `DELETE /internal/users/:id` scrubs all PII fields (email, name, phone, credentials) with anonymous placeholders before soft-deleting. Signature keys are queued for async S3 deletion. |
| **Username normalisation** | Usernames are normalised to lowercase on ingest from the IdP. The service validator (`ValidateUsername`) enforces `[a-z0-9_-]{3,64}` after normalisation. |
| **Credentials** | Credential values are stored as a comma-separated list with a restricted character set (`[a-zA-Z0-9\-/(). ]`). Values containing `@`, `+`, or control characters are rejected at the API layer. |
| **Internal endpoints** | `/internal/*` routes require the `iam-system` role, but that role is just a header — the real control is the network: the gateway does not route `/api/v1/internal`, and the chart's NetworkPolicy admits direct pod traffic only from `networkPolicy.internalCallers` and `llmWorkersCaller`. Keep that allow-list to the actual internal callers. The `llm-system` principal is held to `GET /internal/users/:id/llm-context` by `llmSystemAllowedRoutes` (`403` elsewhere). |
| **Postgres TLS** | In `prod`/`staging` every Postgres DSN (`DATABASE_URL`, `MIGRATION_DATABASE_URL`, `SYSTEM_DATABASE_URL`) and `PG_SSLMODE` must require TLS (`require`/`verify-ca`/`verify-full`); otherwise startup aborts. |
| **Valkey TLS** | `VALKEY_URL` must use `rediss://` (TLS) scheme in `prod` and `staging` (`APP_ENV`) environments. The service fails to start if a plaintext URL is detected in those environments. |
| **Developer tools auth** | When `APP_ENV=prod`, `/swagger` and `/asyncapi` are served only with `DOCS_ENABLED=true`, and then require `Authorization: Bearer <DOCS_AUTH_TOKEN>` (constant-time compare); a wrong or missing token is a `401 UNAUTHORIZED` problem. Without a token they fail closed (`404 NOT_FOUND` problem, startup warning). |

---

## CI

GitHub Actions runs on push/PR to `main`. Jobs run in parallel where possible:

**`validate-test` job** (single job — every step below runs in sequence, so a race-detector failure, an e2e failure, or a coverage-gate failure all block everything downstream):
1. Race detector + coverage — unit + postgres + integration with `-race`, then merge coverage profiles
2. Coverage gate — combined statement coverage must be **≥ 95%**; uploads `coverage.out` as an artifact and emits a `pct` output consumed by the PR summary
3. E2E — `make test-e2e` (full-stack, real HTTP server + Postgres/floci testcontainers, no external dependency beyond Docker). Writes no coverage profile, so it doesn't feed the gate above; `TestE2E_EventPublishing_GlueEncoding` runs the real `GlueCodec` against floci's Glue Schema Registry
4. Architecture lint — `go-arch-lint` (binary cached) enforces Clean Architecture dependency rules
5. Swagger staleness check — `make swag` + assert `docs/swagger/` is up to date
6. Event schema sync — `schema-gov extract --check` verifies `internal/eventschema/*.json` matches `api/asyncapi.yaml`

**`validate-quality` job:**
7. Format — `gofmt`
8. Tidy drift — `go mod tidy` + diff check
9. Vet — `go vet ./...`
10. Lint — `golangci-lint` (with inline GHA annotations)
11. Observability standard — `check-metric-naming.sh` (collectors only from gincommon constructors, tier names/suffixes), `metrics-registry-lint.sh` (no Proposed Tier 1 metric in a live alert), `metricslint.sh` (platform-gincommon `metricslint` on a real scrape, metric references in `deploy/`/`docs/`, `docs/observability/metric-registry.md` drift) — locally `make metrics-lint`
12. Vulnerability scan — `govulncheck`
13. Module integrity — `go mod verify`

**Additional CI jobs:**
- `build-image` — lints the Dockerfile (Hadolint + `.dockerignore` check) as its first steps, then a Docker Buildx build cached to GHA + GHCR registry cache (fork-safe); `linux/amd64` only. A lint failure exits before the build starts — no separate lint job/job-minute.
- `changelog-check` — fails the PR if `CHANGELOG.md` is not updated when files under `internal/`, `api/`, `deploy/`, or `cmd/` change
- `trivy` — CVE scan (CRITICAL/HIGH/UNKNOWN); SARIF uploaded to Security tab; CycloneDX SBOM artifact retained 90 days
- `smoke` — smoke tests against the cached image
- `pr-summary` — posts or updates a single Markdown status table on every PR push, including live coverage % (read from `validate-test`'s `pct` output)

**Push to `main`** — `push` job: builds and pushes a `linux/amd64` image to GHCR, signs it with Cosign keyless signing (Sigstore OIDC), and self-verifies the signature.

**Release** (`v*` tags): validate → build → docker (CVE scan + SBOM + Cosign sign+verify) → **deploy-gate** (Helm upgrade + rollout verify + 2-min error-rate check; auto-rollback via `helm rollback` on failure) → GitHub Release with semver tags, `checksums.txt`, CycloneDX SBOM, and SLSA provenance. Schema registry jobs (`schema-registry.yml`) register event schemas to AWS Glue via `schema-gov register` and commit `docs/schema-changelog.md`. Operational procedures for the registry (drift, rollback, missing-schema recovery) are documented in [`docs/runbook-schema-registry.md`](docs/runbook-schema-registry.md). Metrics, alerts and their runbooks: [`docs/observability/`](docs/observability/README.md); `make metrics-lint` runs the observability-standard checks CI runs.

---

## Docker

### The published image ships two binaries

The `Dockerfile` builds and copies **two** entrypoints into the distroless final image:

| Binary | Path in image | Purpose |
|---|---|---|
| `iam-user-profile` | `/iam-user-profile` | HTTP server (`cmd/server`) — long-running, serves `/api/v1`, runs the background exporters |
| `reconciler` | `/reconciler` | Signature-erasure reconciler (`cmd/reconciler`) — one-shot, invoked by the `signature-erasure-cronjob.yaml` CronJob every 5 min |

The Helm CronJob template runs the same image with a `command: ["/reconciler"]` override, so a single image + tag drives both workloads. Local dev uses `go run ./cmd/reconciler` (or `make run` for the server).

### What the bundled `docker-compose.yml` starts

**Database roles (local = production).** The Postgres container's `POSTGRES_USER` is a bootstrap superuser used only by `scripts/init-db.sql`, which creates `user_profile_migrator` (runs migrations; BYPASSRLS system pool; owns the schema) and `user_profile_app` (the service's pool via PgBouncer; `NOSUPERUSER NOBYPASSRLS`, so every query is subject to the tenant RLS policies). `cmd/server` refuses to start if its app role bypasses RLS. Verify with `make rls-check`. A volume created before this split still has a superuser app role: run `make docker-reset` once (drops local data). The `psql` examples in this README connect as `user_profile_migrator`, which sees every tenant; as `user_profile_app` they return no rows unless `app.tenant_id` is set.

`make docker-up` starts the **infrastructure dependencies only** (`docker compose up -d postgres pgbouncer redis floci floci-ui`) — not the service itself. This is intentional: the service runs via `make run` or `go run` so you get fast rebuilds during development. The compose file also defines an `app` service (the image built from this repo, wired to the containers: PgBouncer, the BYPASSRLS `SYSTEM_DATABASE_URL` migrator role, both inbound queues, DLQ forwarding at the 4th delivery) for `docker compose up app`. No OTel collector runs in the stack, so `.env-example` and the `app` service set `OTEL_EXPORTER_OTLP_ENDPOINT=none` — trace and request IDs still work, nothing is exported.

| Container | Image | Port | Purpose |
|-----------|-------|------|---------|
| `postgres` | `postgres:19-alpine` | `5434 → 5432` | Primary store with RLS (direct connections: migrations, system pool) |
| `pgbouncer` | `edoburu/pgbouncer` | `5433 → 5432` | Connection pooler (transaction mode) — app connects here |
| `redis` | `valkey/valkey:9.2.1-alpine` | `6379` | Cache (Valkey is Redis-compatible) |
| `floci` | `floci/floci:2.6.0-compat` | `4566` | S3, SNS, SQS, Glue Schema Registry — real `GlueCodec` locally, no Pro tier needed; `FLOCI_INIT_HOOKS_TIMEOUT_SECONDS=180` so `init-floci.sh` can finish |
| `floci-ui` | `floci/floci-ui:0.10.0` | `4503 → 4500` | Web console for `floci` — http://localhost:4503 |

> **floci vs LocalStack:** floci is an open-source (MIT), always-free drop-in LocalStack replacement. Unlike LocalStack Community, it includes Glue Schema Registry in its free tier, so `GLUE_REGISTRY_NAME=iam-events` is the `.env-example` default and the service runs with the real `GlueCodec` wire format locally out of the box — no Pro licence or auth token needed. Set `GLUE_REGISTRY_NAME=""` to fall back to `NoopCodec` (plain JSON, no wire-format header) instead.

```bash
# Start all infrastructure containers
make docker-up        # docker compose up -d postgres pgbouncer redis floci floci-ui

# Stop and remove containers (data volumes preserved)
make docker-down

# Wipe volumes too (full reset — re-runs scripts/init-db.sql and init-floci.sh)
make docker-reset     # docker compose down -v
```

The floci init script (`scripts/init-floci.sh`) automatically creates the `user-profile-signatures` S3 bucket, the `iam.user.events` SNS topic, four fan-out SQS queues (`user-audit-q`, `user-authz-q`, `user-wf-q`, `delegation-cascade-q`) with SNS filter subscriptions, the two inbound queues (`tenant-lifecycle-user-profile-q`, `delegation-ended-user-profile-q`) — every queue with a `-dlq` RedrivePolicy — and the `iam-events` Glue registry + all 5 published schemas on first start.

---

### Building the service image

```bash
# Build
docker build -t iam-user-profile:local .

# Run against the local infra stack (docker-compose must already be up)
docker run --rm \
  --network host \
  --env-file .env \
  -e PG_HOST=localhost \
  -e VALKEY_URL=localhost:6379 \
  -e AWS_ENDPOINT_URL=http://localhost:4566 \
  iam-user-profile:local
```

The image is built with a two-stage Dockerfile: a Go builder stage compiles the binary, and the runtime stage is `gcr.io/distroless/static-debian12:nonroot` (no shell, no package manager, runs as non-root). The final image is under 20 MB.

---

### Integrating into another project's `docker-compose.yml`

If your service needs to call `iam-user-profile` during local development, add it as a service in your own `docker-compose.yml`. The service and its dependencies must share a Docker network.

#### Option A — Pull from GHCR (recommended for consumers)

Use the published image. No source checkout needed.

```yaml
# your-service/docker-compose.yml
services:

  # ── iam-user-profile and its dependencies ────────────────────────────────
  iam-postgres:
    image: postgres:19-alpine
    environment:
      # Bootstrap superuser for the init script only. The service refuses to
      # start if its app role is a superuser or BYPASSRLS (RLS would not apply).
      POSTGRES_USER:     postgres
      POSTGRES_PASSWORD: devpassword
      POSTGRES_DB:       user_profile
    volumes:
      - iam_postgres_data:/var/lib/postgresql
      # Copy of this repo's scripts/init-db.sql: creates user_profile_migrator
      # (migrations + BYPASSRLS system pool) and user_profile_app (RLS-bound).
      - ./iam-user-profile-init-db.sql:/docker-entrypoint-initdb.d/init-db.sql:ro
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U postgres -d user_profile"]
      interval: 5s
      timeout: 5s
      retries: 5

  iam-valkey:
    image: valkey/valkey:9.2.1-alpine
    healthcheck:
      test: ["CMD", "valkey-cli", "ping"]
      interval: 5s
      timeout: 5s
      retries: 5

  iam-floci:
    # Floci — open-source (MIT), always-free AWS emulator; drop-in
    # LocalStack replacement, Glue Schema Registry included for free.
    image: floci/floci:2.6.0-compat
    healthcheck:
      test: ["CMD", "aws", "--region", "ap-south-1", "s3", "ls"]
      interval: 5s
      timeout: 5s
      retries: 10

  iam-user-profile:
    image: ghcr.io/bcbp-solutions-fzc-llc/iam-user-profile:latest
    ports:
      - "8080:8080"          # expose only if you need to call it from the host
    environment:
      APP_ENV:          dev
      PG_HOST:          iam-postgres
      PG_PORT:          "5432"        # direct Postgres — no PgBouncer in this snippet
      PG_BOUNCER_MODE:  "false"       # "true" only behind PgBouncer, and then MIGRATION_DATABASE_URL is required
      PG_USER:          user_profile_app
      PG_PASSWORD:      devpassword
      PG_DBNAME:        user_profile
      PG_SSLMODE:       disable
      MIGRATION_DATABASE_URL: postgres://user_profile_migrator:devpassword@iam-postgres:5432/user_profile?sslmode=disable
      SYSTEM_DATABASE_URL:    postgres://user_profile_migrator:devpassword@iam-postgres:5432/user_profile?sslmode=disable
      VALKEY_URL:       iam-valkey:6379
      AWS_REGION:       ap-south-1
      AWS_ACCESS_KEY_ID:     test
      AWS_SECRET_ACCESS_KEY: test
      AWS_ENDPOINT_URL: http://iam-floci:4566
      S3_BUCKET:        user-profile-signatures
      SNS_TOPIC_ARN:    arn:aws:sns:ap-south-1:000000000000:iam.user.events
      OTEL_EXPORTER_OTLP_ENDPOINT: none   # no collector; keeps trace IDs, exports nothing
    depends_on:
      iam-postgres:
        condition: service_healthy
      iam-valkey:
        condition: service_healthy
      iam-floci:
        condition: service_healthy
    healthcheck:
      test: ["CMD-SHELL", "wget -qO- http://localhost:8080/healthz || exit 1"]
      interval: 10s
      timeout: 5s
      retries: 5
      start_period: 15s

  # ── your service ─────────────────────────────────────────────────────────
  your-service:
    build: .
    environment:
      IAM_USER_PROFILE_URL: http://iam-user-profile:8080
    depends_on:
      iam-user-profile:
        condition: service_healthy

volumes:
  iam_postgres_data:
```

#### Option B — Build from source (monorepo / side-by-side checkout)

Use this when you need to run against a local, unreleased version of the service.

```yaml
# your-service/docker-compose.yml
services:

  iam-user-profile:
    build:
      context: ../iam-user-profile   # path to the checked-out repo
      dockerfile: Dockerfile
    ports:
      - "8080:8080"
    environment:
      APP_ENV:    dev
      PG_HOST:    iam-postgres
      VALKEY_URL: iam-valkey:6379
      # ... (same env vars as Option A)
    depends_on:
      iam-postgres:
        condition: service_healthy
      iam-valkey:
        condition: service_healthy
    healthcheck:
      test: ["CMD-SHELL", "wget -qO- http://localhost:8080/healthz || exit 1"]
      interval: 10s
      timeout: 5s
      retries: 5
      start_period: 15s
```

#### Option C — Reuse the service's own `docker-compose.yml` (extend)

If the repos are side-by-side and you only need the infrastructure (not the service image), extend the existing compose file and add your service on top.

```yaml
# your-service/docker-compose.yml
include:
  - path: ../iam-user-profile/docker-compose.yml   # starts postgres, redis, floci, floci-ui

services:
  your-service:
    build: .
    environment:
      IAM_USER_PROFILE_URL: http://host.docker.internal:8080
      # iam-user-profile runs on the host via `make run` — not inside Docker
    # The service talks to host:8080; infra containers are reachable on localhost
```

This is the pattern used during active development of both services simultaneously.

---

### Networking reference

When services run in the same Docker Compose file (or the same network), use container names as hostnames:

| What you want to reach | Hostname inside Docker | Port |
|------------------------|------------------------|------|
| `iam-user-profile` API | `iam-user-profile` | `8080` |
| PostgreSQL (direct) | `iam-postgres` | `5432` |
| PgBouncer | `iam-pgbouncer` | `5432` |
| Valkey | `iam-valkey` | `6379` |
| floci | `iam-floci` | `4566` |

When calling from the **host machine** (e.g., `curl`, Go tests, your IDE):

| What you want to reach | Hostname | Port |
|------------------------|----------|------|
| `iam-user-profile` API | `localhost` | `8080` |
| PostgreSQL (direct — migrations, system pool) | `localhost` | `5434` |
| PgBouncer (app connections) | `localhost` | `5433` |
| Valkey | `localhost` | `6379` |
| floci | `localhost` | `4566` |
| floci-ui | `localhost` | `4503` |

---

### Health and readiness checks

| Endpoint | Returns | Use for |
|----------|---------|---------|
| `GET /healthz` | `200 {"status":"ok"}` | Liveness probe — no auth required |
| `GET /readyz` | `200 {"status":"ready"}` or `503` | Readiness probe — gates on the app database and the outbox runner; cache and system pool are reported (`degraded`) but do not fail it |

Use `readyz` in `depends_on.condition: service_healthy` so your service only starts once the database migrations have run and the pool is live.

```bash
# Manual readiness check
curl -s http://localhost:8080/readyz | jq .
```

---

### Calling the service from another container

All protected endpoints require gateway-injected identity headers. In a local Docker Compose setup, inject them manually:

```bash
# From host
curl http://localhost:8080/api/v1/users/a1b2c3d4-e5f6-7890-abcd-ef1234567890 \
  -H "x-user-id:   a1b2c3d4-e5f6-7890-abcd-ef1234567890" \
  -H "x-tenant-id: f0e1d2c3-b4a5-6789-0fed-cba987654321"

# From inside another container (use service name as hostname)
curl http://iam-user-profile:8080/api/v1/users/a1b2c3d4-e5f6-7890-abcd-ef1234567890 \
  -H "x-user-id:   a1b2c3d4-e5f6-7890-abcd-ef1234567890" \
  -H "x-tenant-id: f0e1d2c3-b4a5-6789-0fed-cba987654321"

# Internal endpoints also require the iam-system role
curl -X POST http://iam-user-profile:8080/api/v1/internal/users \
  -H "Content-Type: application/json" \
  -H "x-user-id:      00000000-0000-0000-0000-000000000001" \
  -H "x-tenant-id:    f0e1d2c3-b4a5-6789-0fed-cba987654321" \
  -H "x-tenant-roles: iam-system" \
  -d '{"user_id":"a1b2c3d4-e5f6-7890-abcd-ef1234567890","tenant_id":"f0e1d2c3-b4a5-6789-0fed-cba987654321","email":"alice@acmecorp.com","username":"alice_smith"}'
```

---

### Minimum required environment variables

The service will not start without these (outside `local`/`dev`/`test` it also requires `SNS_TOPIC_ARN`, `GLUE_REGISTRY_NAME`, `RAG_SERVICE_URL`, `SYSTEM_DATABASE_URL`, `SQS_QUEUE_URL` and `DELEGATION_EVENTS_QUEUE_URL`, plus TLS on Valkey and Postgres in `prod`/`staging`):

```bash
# PostgreSQL — at least one of DATABASE_URL or PG_HOST+PG_DBNAME+PG_USER+PG_PASSWORD
PG_HOST=localhost
PG_DBNAME=user_profile
PG_USER=user_profile_app
PG_PASSWORD=devpassword

# Valkey
VALKEY_URL=localhost:6379

# AWS (floci for local dev)
AWS_REGION=ap-south-1
AWS_ACCESS_KEY_ID=test
AWS_SECRET_ACCESS_KEY=test
AWS_ENDPOINT_URL=http://localhost:4566   # omit in production
S3_BUCKET=user-profile-signatures
```

Optional but required for event publishing:
```bash
SNS_TOPIC_ARN=arn:aws:sns:ap-south-1:000000000000:iam.user.events
```

If `SNS_TOPIC_ARN` is empty (dev only), a no-op publisher is wired — outbox rows are marked published without being sent anywhere. This is intentional for local development when you don't need downstream consumers.

---

## Out of scope

This service does **not** handle:

| Concern | Where it lives |
|---------|---------------|
| Authentication, JWT issuance, MFA | Keycloak |
| Tenant, department, role management | Keycloak + Org & Membership service |
| Delegation grants (who can act for whom) | Delegation service |
| Audit logs | Audit service |
| LLM inference, model routing | RAG & Generation service |
| Notification delivery | Notification service |
| Signature image rendering / approval workflow | Approver workflow service |
| Rate limiting beyond the presign endpoint | API gateway / service mesh |

---

## See also

Detailed reference docs live in `.claude/` — they are consumed by Claude Code when working in this repo:

| Document | Description |
|----------|-------------|
| [`.claude/database.md`](.claude/database.md) | PostgreSQL schema, RLS policies, pool config, migrations, triggers |
| [`.claude/api-and-events.md`](.claude/api-and-events.md) | Endpoint reference, cache keys, SNS event types and payloads |
| [`.claude/flows-and-concurrency.md`](.claude/flows-and-concurrency.md) | Provisioning flow, OOO sweep, GDPR erasure, optimistic locking |
| [`.claude/operations.md`](.claude/operations.md) | Observability, configuration, deployment, CI/CD |
| [`docs/observability/`](docs/observability/README.md) | Enterprise Platform Observability Standard as implemented here: metric inventory (generated), migration of renamed names, alert runbooks |
| [`.claude/development-guide.md`](.claude/development-guide.md) | Design decisions, extending the service, error codes, troubleshooting |

---

## License / ownership

BCBP Solutions FZC LLC — internal platform service. Not for external distribution.
