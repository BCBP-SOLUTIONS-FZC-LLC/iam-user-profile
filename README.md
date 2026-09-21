# iam-user-profile

Application-side user record for the XpertPMS platform — everything about a user that Keycloak does not own.

**Repository:** `github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile`  
**Module:** Go 1.26.6+ · private module · designed to run as a containerised microservice (3–10 replicas, HPA on CPU/memory utilization with RPS as an optional third metric) — not yet deployed to any live environment (`v0.1.0` is the only Git tag pushed so far; see [`VERSIONING.md`](VERSIONING.md))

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
Base path: `/api/v1` · Developer tools (non-production only): Swagger UI at `GET /swagger/*any` · AsyncAPI viewer at `GET /asyncapi`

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
| `PUT` | `/users/:id/availability` | Set status (`available` / `busy` / `ooo` with window) |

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
| `POST` | `/users/:id/signature` | Request presigned S3 PUT URL (rate-limited 10/burst) |
| `PUT` | `/users/:id/signature` | Confirm upload (server-side SHA-256 verification) |
| `DELETE` | `/users/:id/signature` | Soft-delete + async S3 cleanup |

### Internal (service-to-service only — requires `iam-system` role)

| Method | Path | Description |
|--------|------|-------------|
| `POST` | `/internal/users` | Provision / upsert profile (triggered by Keycloak) |
| `PATCH` | `/internal/users/:id` | Sync identity fields from Keycloak update event |
| `DELETE` | `/internal/users/:id` | Soft-delete + GDPR PII erasure |
| `GET` | `/internal/users/:id/llm-context` | Composed LLM context snapshot (consumed by RAG service) |
| `GET` | `/internal/users/:id/signature` | Presigned GET URL (consumed by Approver service) |
| `PUT` | `/internal/users/:id/availability` | Admin/system availability override |
| `DELETE` | `/internal/users/:id/availability/delegate` | Clear delegate pointer (Gap 3B — Delegation Service callback; idempotent, 204) |

---

## Input validation

All write endpoints collect **all** field errors before responding. Validation failures return **`422 Unprocessable Entity`** with a structured body:

```json
{
  "errors": [
    { "field": "phone", "code": "invalid_format", "message": "must be in E.164 format (+<digits>, e.g. +12125551234) or empty" },
    { "field": "timezone", "code": "invalid_timezone", "message": "must be a valid IANA timezone (e.g. America/New_York)" }
  ]
}
```

### Field rules

| Field | Rule | Error codes |
|-------|------|-------------|
| `display_name` | 1–255 chars, no control characters | `required` · `too_long` · `invalid_chars` |
| `email` | RFC 5322, lowercase only, max 254 chars, TLD ≥ 2 chars. IdP is source of truth — validated on ingest from the IdP but not user-mutable here. | `required` · `too_long` · `invalid_format` · `not_lowercase` · `invalid_tld` |
| `phone` | E.164 format (`+` followed by 7–15 digits, no spaces/dashes) or empty | `invalid_format` |
| `timezone` | Non-empty valid IANA timezone name (e.g. `America/New_York`) | `invalid_timezone` |
| `locale` | BCP-47 tag (e.g. `en-US`, `zh-Hans-CN`) or empty | `invalid_locale` |
| `username` | 3–64 chars, lowercase alphanumeric + `_` and `-` only (no spaces, no unicode). Immutable from IdP — normalised to lowercase on ingest. | `too_short` · `too_long` · `invalid_format` |
| `credentials.*` | Comma-separated list; each item 1–100 chars, `[a-zA-Z0-9\-/(). ]` only (e.g. `AWS-SAA, GCP-Associate`) | `invalid_item` · `item_too_long` · `invalid_chars` |
| `ooo_from` / `ooo_until` | Both required when `status=ooo`; `until` must be after `from`; window ≤ 180 days | `required` · `invalid_window` · `window_too_large` |
| `writing_tone` | One of `formal`, `casual`, `technical`, `conversational` or empty | `invalid_tone` |
| `sha256` | Exactly 64 lowercase hex characters (SHA-256); field on `ConfirmSignatureRequest` (previously `signature_image_hash`) | `invalid_hash` |
| `byte_size` | Integer, `1..1_048_576`; required on `PresignRequest` — server rejects mismatched uploads | `required` · `out_of_range` |
| `object_key` | Must start with `<tenant_id>/` prefix | `invalid_key` |
| `context_documents` | ≤ 10 items; each item ≤ 1000 characters; no null entries | `too_many_items` · `item_too_long` |
| `templates` | ≤ 20 items; each item ≤ 500 characters; no null entries | `too_many_items` · `item_too_long` |

Validation errors are logged at **WARN** level with `{field, code, user_id, tenant_id, trace_id}` — no PII values are logged.

---

## Architecture

Clean Architecture — dependencies point inward; outer layers never import inner layers.

```
iam-user-profile/
├── cmd/server/                        # Composition root: wiring, pool setup, middleware, graceful shutdown
├── internal/
│   ├── core/
│   │   ├── domain/                    # Entities, value objects, domain errors (no external deps)
│   │   ├── port/                      # Interfaces: UserRepository, Cache, ObjectStore, EventPublisher, …
│   │   └── service/                   # Use cases + pure input validators (ValidateDisplayName, ValidatePhone, …)
│   ├── eventschema/                   # Generated JSON Schemas (`make extract-schemas`) — read by schema-gov validate
│   └── adapter/
│       ├── inbound/
│       │   ├── http/                  # Gin handlers, DTOs, middleware; also serves /asyncapi and /swagger UI
│       │   └── consumer/              # SQS consumers — TenantOffboarded → ScrubTenant (tenant-wide GDPR scrub); DelegationEnded → ClearDelegatePointer (Gap 7 self-healing)
│       └── outbound/
│           ├── postgres/              # Repository implementations + golang-migrate migrations + MaintenanceSweeper
│           ├── valkey/                # Cache (go-redis/v9)
│           ├── eventbus/              # ValidatingCodec (aka SchemaValidator) → Publisher (transactional outbox, plain JSON); GlueCodec/NoopCodec used later, at SNS-publish time via events.WithCodec
│           ├── s3/                    # Signature object store (aws-sdk-go-v2)
│           └── metrics/               # Custom Prometheus counters (iam_user_profile_*, Tier 2/3 per Observability Standard)
├── pkg/requestctx/                    # Typed RequestContext{UserID, TenantID, Roles, ClientIP, UserAgent}
├── api/
│   ├── asyncapi.yaml                  # AsyncAPI 3.0 spec — iam-user-events SNS channel + Glue schemas, plus the one inbound TenantOffboarded subscription (tagged `published`/`consumed`)
│   └── embed.go                       # `//go:embed asyncapi.yaml` → AsyncAPISpec []byte, so GET /asyncapi(.yaml) work from the compiled binary alone — the Dockerfile's distroless stage never copies the source tree in
├── docs/
│   ├── swagger/                       # Auto-generated Swaggo output (checked in)
│   ├── architecture/                  # README + mermaid/*.mmd source diagrams
│   └── lld/                           # Low-Level Design — the runtime contract in full
├── deploy/helm/                       # Helm chart; supports classic Ingress and Envoy Gateway HTTPRoute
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
| `core/service` | `core/domain` + `core/port` |
| `adapter/*` | Implements `core/port`; nothing in `core/` imports `adapter/` |

### Storage and messaging

| Concern | Technology | Notes |
|---------|-----------|-------|
| **Primary store** | PostgreSQL 17 | Row-Level Security on every table; GUC `app.user_id` / `app.tenant_id` set per transaction |
| **Cache** | Valkey (Redis-compatible) | User profiles cached 5 min ± 30 s jitter; invalidated on write |
| **Events** | AWS SNS + transactional outbox | `platform-events` — outbox runner polls every 500 ms |
| **Signature storage** | AWS S3 | Tenant-scoped prefix `<tenant_id>/`; presigned PUT URLs expire in 300 s |
| **Message queue** | AWS SQS | Two active inbound subscriptions: `tenant-lifecycle-user-profile-q` (`TenantOffboarded` from the Realm Provisioner's `iam.tenant.events` → tenant-wide GDPR scrub) and `delegation-events-user-profile-q` (`DelegationEnded` from the Delegation Service → Gap 7 Option C self-healing via `ClearDelegatePointer`) |

### Shared library dependencies

| Library | Version | Purpose |
|---------|---------|---------|
| `platform-gincommon` | v1.3.0 | HTTP middleware, Zap logging, OTel tracing, Prometheus metrics |
| `platform-pgcommon` | v1.2.1 | pgx/v5 pool, RLS GUC injection, migrations, error helpers |
| `platform-events` | v1.4.0 | Transactional outbox, SNS publisher, SQS consumer |

---

## Integrating with other services

This section is for **platform service authors** who need to read user profile data, react to profile events, or call internal endpoints from another service in the mesh.

### 1. Prerequisites

Every caller must:

1. Run on the **internal service mesh** (mTLS + NetworkPolicy). Public internet cannot reach `/internal/*`.
2. Forward `x-user-id`, `x-tenant-id`, and `x-tenant-roles` headers — populated by your own middleware from the incoming request context.
3. Add `x-tenant-roles: iam-system` **only** on internal write calls (`POST /internal/users`, etc.). This role is reserved for the event consumer and the Delegation service.

### 2. HTTP client setup

Use `platform-gincommon`'s `PropagateHeaders` to forward trace context and identity headers on every outbound call. Without this, distributed traces break and the receiving service cannot enforce tenant isolation.

```go
import (
    "encoding/json"
    "fmt"
    "net/http"

    "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/pkg/gincommon"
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
    gincommon.PropagateHeaders(c, req)

    resp, err := http.DefaultClient.Do(req)
    if err != nil {
        return nil, err
    }
    defer resp.Body.Close()

    if resp.StatusCode != http.StatusOK {
        var errResp gincommon.ErrorResponse
        _ = json.NewDecoder(resp.Body).Decode(&errResp)
        return nil, fmt.Errorf("user-profile: %s (trace_id=%s)", errResp.Error, errResp.TraceID)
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
| `availability.delegate_id` | UUID? | Who to assign work to when OOO |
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
  "context_documents":   ["s3://docs/glossary.pdf"]
}
```

The field set is the exact contract from LLD §5.4 (13): `tenant_id` is intentionally omitted (the caller already scopes by `x-tenant-id`), and `availability_status` is no longer part of the LLM context — consumers who need it should call `GET /users/:id/availability` instead.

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
  "sha256":        "e3b0c44...",
  "updated_at":    "2026-06-19T10:30:00Z"
}
```

- 404 means the user has not uploaded a signature yet — render a placeholder.
- URL expires in 300 s (fixed server-side, no longer echoed in the response). Fetch a fresh URL per document render; do not cache the presigned URL.
- `updated_at` reflects the last confirm-upload timestamp — use it to invalidate any caller-side rendering cache.
- Verify `sha256` client-side if tamper detection is required for the approval record.

**Upload path fields (public `POST /users/:id/signature`):** the presign request now requires `byte_size` (integer, `1..1_048_576`) — the server rejects uploads that do not match this declared size, so the caller must know the byte length before requesting a URL. The presign response uses `expires_in` (seconds); the previous `expires_in_seconds` and `max_file_size_bytes` fields have been removed. On the confirm call (`PUT /users/:id/signature`), the SHA-256 hash field is `sha256` (previously `signature_image_hash`).

### 7. Delegation service — OOO with delegation

When a user sets OOO through the Delegation service (which manages the delegation grant), that service **drives the User Profile write** after its own pre-flight checks:

```bash
PUT /api/v1/internal/users/:id/availability
x-user-id:      <system UUID>
x-tenant-id:    <tenant UUID>
x-tenant-roles: iam-system
Content-Type:   application/json

{
  "status":      "ooo",
  "ooo_from":    "2026-07-01T00:00:00Z",
  "ooo_until":   "2026-07-14T23:59:59Z",
  "delegate_id": "b2c3d4e5-...",
  "note":        "Annual leave"
}
```

> **Note on `expected_version`:** System callers such as the Delegation Service omit this field — they have no prior `GET` to obtain a version number and rely on last-writer-wins semantics, which is safe for system-driven writes. Pass `expected_version` only when you have read the current version from a preceding `GET /users/:id/availability` response.

**Call order is critical:**
1. The Delegation service validates delegate (active, same tenant).
2. The Delegation service calls `PUT /internal/users/:id/availability` — User Profile re-validates delegate as defence-in-depth.
3. **Only if step 2 succeeds** does the Delegation service commit its own delegation row and emit `DelegationStarted`.

This ordering guarantees no `DelegationStarted` event without a matching `user_availability` record.

### 8. Event Consumer (Keycloak provisioning)

The IAM event consumer calls these endpoints on Keycloak webhook events:

| Keycloak event | Endpoint | Notes |
|----------------|----------|-------|
| `user.created` | `POST /internal/users` | Idempotent — safe to replay |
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

User Profile publishes to **`iam-user-events`** via a transactional outbox. Subscribe via SQS filter policy on `EventType` MessageAttribute.

`tenant_id` is in the **envelope**, not the data. Read it from `envelope.tenant_id` — it is never duplicated inside the `data` object.

| Event type | Data fields | When to consume |
|------------|---------------|-----------------|
| `UserProvisioned` | `user_id`, `email`, `username` | Seed user records in other services (Audit, AuthZ cache warmup) |
| `UserUpdated` | `user_id`, `changed_fields[]`, `email?`, `status?` | Invalidate downstream caches; re-enrich AuthZ context if `email` present; `status?` is included only when `"status"` appears in `changed_fields` — value is `active` \| `disabled` \| `deleted`; consumers that react to user-disable events (e.g. Delegation Service) must read this field |
| `UserAvailabilityChanged` | `user_id`, `status`, `delegate_user_id?` | Trigger workflow reassignment; update routing tables |
| `UserDeleted` | `user_id` | Hard-delete or anonymise references in your own tables |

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

> This section covers the direction you'll integrate with most: subscribing to what this service publishes. For completeness, this service also has exactly one *inbound* subscription of its own — `TenantOffboarded` on `iam.tenant.events` (produced by the Realm Provisioner, drives the tenant-wide GDPR scrub). It isn't something other services call or publish to, so it's not covered here; see `api/asyncapi.yaml` (tagged `consumed`) or the `GET /asyncapi` viewer's "Consumed Messages" section if you need its schema.

### 10. Handling errors

**Validation errors (422)** — field-level array, returned for input problems:

```json
{
  "errors": [
    { "field": "phone",    "code": "invalid_format", "message": "must be in E.164 format..." },
    { "field": "timezone", "code": "invalid_timezone", "message": "must be a valid IANA timezone..." }
  ]
}
```

**All other errors (400 / 403 / 404 / 409 / 415 / 500)** — hybrid `ErrorResponse` shape carrying both the LLD §17 fields (`error`, `status`, `trace_id`, `request_id`) required by `gincommon.ErrorResponse` AND the legacy fields (`code`, `message`, `details`) for backwards compatibility. `error` and `code` carry the same value:

```json
{
  "error":      "version_conflict",
  "status":     409,
  "trace_id":   "a3f1b2c8d4e5f60718293a4b5c6d7e8f",
  "request_id": "01H8XYZ...",
  "code":       "version_conflict",
  "message":    "record was modified by another writer"
}
```

```go
// Parsing errors in a Go consumer
if resp.StatusCode == http.StatusUnprocessableEntity {
    var body struct {
        Errors []struct {
            Field   string `json:"field"`
            Code    string `json:"code"`
            Message string `json:"message"`
        } `json:"errors"`
    }
    _ = json.NewDecoder(resp.Body).Decode(&body)
    for _, e := range body.Errors {
        log.Warn("user-profile validation error",
            map[string]any{"field": e.Field, "code": e.Code})
    }
} else if resp.StatusCode >= 400 {
    var errResp gincommon.ErrorResponse
    _ = json.NewDecoder(resp.Body).Decode(&errResp)
    // errResp.TraceID links to the distributed trace in Tempo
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

Omit `expected_version` for last-writer-wins semantics (acceptable for low-contention fields like notification preferences).

### 12. Rate limits

| Endpoint | Limit | Scope |
|----------|-------|-------|
| `POST /users:batch` | 20 req/s sustained · burst 5 | Per caller (`x-user-id`) — in-process token bucket; `X-RateLimit-Limit` header reports **20** (sustained rate per replica); idle buckets evicted after 1 hour |
| `POST /users/:id/signature` | 10 req/min per user | Valkey fixed-window counter, key `up:rl:sig:{tenant}:{user}`; fails open on cache error — a Valkey outage does not block signature uploads |
| All other endpoints | No hard limit | Subject to API gateway throttling |

A `429 Too Many Requests` response includes `X-RateLimit-Limit`, `X-RateLimit-Remaining`, and `X-RateLimit-Reset` headers. The caller should back off until the reset timestamp.

### 13. Background reconcilers you may observe

Two background workers run independently of the HTTP path and are worth knowing about when integrating:

- **Signature-erasure reconciler (CronJob, every 5 min):** when a user is soft-deleted or has their signature scrubbed, the row is marked `signature_erasure_pending = true`. The CronJob scans up to `SIGNATURE_ERASURE_RECONCILE_BATCH` such rows per tick, deletes **all S3 versions and delete markers** for the object key (fully purging versioned history for GDPR compliance), and clears the flag on success. Failures leave the flag set so the next tick retries — the operation is idempotent.
- **Inbound-delegate sweep (inline on write):** on soft-delete of a user **and** on any status transition to `disabled`, the service scans for other users whose availability record names the affected user as their delegate. For each such delegator it emits `UserAvailabilityChanged` (with `delegate_user_id` cleared) and evicts their Valkey profile and LLM-context cache entries. Downstream services that route work by delegate must react to these events — otherwise they may keep sending work to a deactivated user.

---

## Local development

### Prerequisites

- Go 1.26.6+
- Docker (for PostgreSQL, Valkey, and floci)
- `GOPRIVATE=github.com/BCBP-SOLUTIONS-FZC-LLC/*` (private modules)

### Setup

```bash
make setup    # copies .env-example → .env and installs .githooks/pre-commit (run once before anything else)
make tidy     # go mod tidy
make docker-up  # start PostgreSQL + Valkey via docker-compose
```

### Common commands

| Command | Description |
|---------|-------------|
| `make setup` | Copy `.env-example` → `.env` and install `.githooks/pre-commit` |
| `make tidy` | `go mod tidy` |
| `make fmt` | `go fmt ./...` |
| `make fmt-check` | Verify formatting without modifying files (mirrors CI) |
| `make vet` | `go vet ./...` |
| `make lint` | `golangci-lint run` |
| `make mod-verify` | `go mod verify` — check module download integrity |
| `make vuln-check` | `govulncheck ./internal/... ./pkg/...` |
| `make build` | Compile to `bin/iam-user-profile` |
| `make test` | All tests (unit + postgres + integration, requires Docker) |
| `make test-ci` | Unit + postgres + integration with `-race` + coverage (CI) |
| `make test-unit` | Unit tests only — no Docker |
| `make test-postgres` | PostgreSQL + RLS integration (testcontainers-go, Docker required) |
| `make test-e2e` | End-to-end tests |
| `make test-smoke` | Smoke tests (requires live services) |
| `make race` | All tests with `-race` flag |
| `make cover` | Coverage HTML report (`./internal/...`, `./pkg/...`) |
| `make cover-func` | Per-function coverage summary (terminal) |
| `make swag` | Regenerate Swagger docs from handler annotations → `docs/swagger/` |
| `make swag-check` | Fail if regenerating Swagger docs would change `docs/swagger/` |
| `make install-hooks` | Install local git hooks (`.githooks/` → `.git/hooks/`); also run by `make setup` |
| `make ci` | `tidy` + `vet` + `lint` + `test-ci` + `build` (full pipeline) |
| `make docker-up` | Start PostgreSQL + PgBouncer + Valkey + floci (SNS/SQS/Glue, always free) + floci-ui web console |
| `make docker-down` | Stop containers |
| `make clean` | Remove `bin/` artefacts |
| `make extract-schemas` | Derive `internal/eventschema/*.json` from `api/asyncapi.yaml` (runs Docker) |
| `make schema-pull` | Pull the `platform-schemagov` Docker image (`0.4`) |
| `make schema-validate` | Validate AsyncAPI + event schemas — 8 passes, no AWS credentials needed |
| `make schema-diff CURRENT=… PROPOSED=…` | Show compatibility diff between two schema files |
| `make schema-register` | Register event schemas to Glue (requires `GLUE_REGISTRY_NAME`) |
| `make schema-verify` | Pre-deploy check that every expected PascalCase Glue schema exists in the target registry |
| `make schema-prune` | Dry-run: list orphaned Glue schemas; add `EXECUTE=true` to delete |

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

Two API documentation viewers are available when `APP_ENV` is not `production`. Both use the BCBP Solutions brand theme (gradient, Poppins font, dark/light mode toggle).

| Tool | URL | Description |
|------|-----|-------------|
| **Swagger UI** | `http://localhost:8080/swagger/index.html` | Interactive REST API explorer — try-it-out, model schemas, authentication headers |
| **AsyncAPI viewer** | `http://localhost:8080/asyncapi` | Event contract browser — SNS message types, payload schemas, Glue wire-format docs, deep-linking to individual fields via `#schema-X.fieldName` |

The AsyncAPI viewer shows an environment badge (`DEV` / `STAGING` / `PROD`) driven by the `ENV` environment variable (green / amber / red). Search, expand/collapse per schema, copy field names, and light/dark mode are all built in — no CDN dependencies, rendered server-side. Messages render in two separate sections — **Published Messages** (this service is the producer — `SEND` badge) and **Consumed Messages** (this service is the subscriber — `RECEIVE` badge) — driven by the `published`/`consumed` tags in `api/asyncapi.yaml`.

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
                               SNS topic: iam-user-events        (floci)
                                      │
                               SNS fan-out to: user-audit-q, user-authz-q, user-wf-q   (floci)
                                      │
                               your consumer / curl / floci-ui (http://localhost:4500)
```

The outbox insert is atomic with the business write — if the HTTP request succeeds (2xx) an event **will** appear in `outbox_events`. The runner delivers it to SNS within one poll interval (default 500 ms).

#### Step 1 — Start infrastructure

```bash
make docker-up
```

`docker-compose.yml` starts PostgreSQL, PgBouncer, Valkey, and floci. The floci init script (`scripts/init-floci.sh`) automatically creates:

| Resource | Type | ARN / URL |
|----------|------|-----------|
| `iam-user-events` | SNS topic | `arn:aws:sns:ap-south-1:000000000000:iam-user-events` |
| `user-audit-q` | SQS queue (all events) | `http://floci:4566/000000000000/user-audit-q` |
| `user-authz-q` | SQS queue (UserUpdated, UserAvailabilityChanged, UserDeleted) | `http://floci:4566/000000000000/user-authz-q` |
| `user-wf-q` | SQS queue (UserAvailabilityChanged, UserDeleted) | `http://floci:4566/000000000000/user-wf-q` |
| `tenant-lifecycle-user-profile-q` | SQS queue — **inbound**, this service's own consumer (`SQS_QUEUE_URL`) | `http://floci:4566/000000000000/tenant-lifecycle-user-profile-q` |
| `delegation-events-user-profile-q` | SQS queue — **inbound**, `DelegationEventConsumer` (`DELEGATION_EVENTS_QUEUE_URL`) | `http://floci:4566/000000000000/delegation-events-user-profile-q` |

The outbound queues (`user-audit-q`, `user-authz-q`, `user-wf-q`) are subscribed to the topic with `RawMessageDelivery=true` — SQS bodies are plain JSON envelopes, not wrapped in an SNS notification object.

The two inbound queues (`tenant-lifecycle-user-profile-q`, `delegation-events-user-profile-q`) are different from the three above: they are not fan-out subscribers to `iam-user-events` — they are queues *this service* consumes from. There is no local SNS topic or subscription for either, since there is no local producer for their respective upstream topics (`iam.tenant.events` and `iam.delegation.events`); see Step 4a below to exercise them directly.

#### Step 2 — Verify SNS/SQS exist

Use the standard `aws` CLI via `docker compose exec floci` (no local AWS CLI install needed):

```bash
# List SNS topics
docker compose exec floci aws --region ap-south-1 \
  aws --region ap-south-1 sns list-topics --region ap-south-1

# List SQS queues
docker compose exec floci aws --region ap-south-1 \
  aws --region ap-south-1 sqs list-queues --region ap-south-1

# Check queue depth (does not consume messages)
docker compose exec floci aws --region ap-south-1 \
  aws --region ap-south-1 sqs get-queue-attributes \
    --queue-url http://floci:4566/000000000000/user-audit-q \
    --attribute-names ApproximateNumberOfMessages ApproximateNumberOfMessagesNotVisible \
    --region ap-south-1
```

If the init script failed (check with `docker compose logs floci | grep ERROR`), create the resources manually:

```bash
# Create SNS topic
docker compose exec floci aws --region ap-south-1 \
  aws --region ap-south-1 sns create-topic --name iam-user-events --region ap-south-1

TOPIC_ARN=arn:aws:sns:ap-south-1:000000000000:iam-user-events

# Create user-audit-q (all events) and subscribe it
QUEUE_URL=$(docker compose exec floci aws --region ap-south-1 \
  aws --region ap-south-1 sqs create-queue --queue-name user-audit-q \
    --region ap-south-1 --query QueueUrl --output text)

QUEUE_ARN=$(docker compose exec floci aws --region ap-south-1 \
  aws --region ap-south-1 sqs get-queue-attributes \
    --queue-url "$QUEUE_URL" --attribute-names QueueArn \
    --query 'Attributes.QueueArn' --output text --region ap-south-1)

docker compose exec floci aws --region ap-south-1 \
  aws --region ap-south-1 sns subscribe \
    --topic-arn "$TOPIC_ARN" \
    --protocol sqs --notification-endpoint "$QUEUE_ARN" \
    --attributes '{"RawMessageDelivery":"true"}' --region ap-south-1
```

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

# UserDeleted
curl -s -X DELETE http://localhost:8080/api/v1/internal/users/$USER_ID \
  -H "x-user-id: $USER_ID" -H "x-tenant-id: $TENANT_ID" \
  -H "x-tenant-roles: iam-system" | jq .
```

#### Step 4a — Trigger the inbound path (`TenantOffboarded`)

Everything above is the *outbound* direction (this service publishing). This service also **consumes** exactly one event — `TenantOffboarded` — on the `tenant-lifecycle-user-profile-q` queue created in Step 1. There's no local SNS topic for it (no local producer), so exercise the consumer by sending directly to the queue:

```bash
docker compose exec floci aws --region ap-south-1 \
  aws --region ap-south-1 sqs send-message \
    --queue-url http://floci:4566/000000000000/tenant-lifecycle-user-profile-q \
    --message-body "{\"id\":\"$(python3 -c 'import uuid; print(uuid.uuid4())')\",\"type\":\"TenantOffboarded\",\"source\":\"iam-realm-provisioner\",\"specversion\":\"1\",\"tenant_id\":\"$TENANT_ID\",\"time\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\",\"data\":{\"tenant_id\":\"$TENANT_ID\"}}" \
    --region ap-south-1
```

The service's SQS consumer picks this up, dedups on `id` against `processed_events`, and scrubs every not-already-deleted `users` row for `tenant_id` to the same PII-erased state as a per-user GDPR delete (LLD §8.7a) — no per-user `UserDeleted` event is emitted for this path. Confirm with:

```bash
docker compose exec postgres \
  psql -U user_profile_app -d user_profile -c \
  "SELECT id, status, display_name, email FROM users WHERE tenant_id = '$TENANT_ID';"
```

#### Step 5 — Read messages from SQS

```bash
# Receive up to 10 messages (makes them invisible for 30 s, does NOT delete them)
docker compose exec floci aws --region ap-south-1 \
  aws --region ap-south-1 sqs receive-message \
    --queue-url http://floci:4566/000000000000/user-audit-q \
    --max-number-of-messages 10 \
    --region ap-south-1 | jq '.Messages[].Body | fromjson'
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
RECEIPT=$(docker compose exec floci aws --region ap-south-1 \
  aws --region ap-south-1 sqs receive-message \
    --queue-url http://floci:4566/000000000000/user-audit-q \
    --max-number-of-messages 1 --region ap-south-1 \
    --query 'Messages[0].ReceiptHandle' --output text)

docker compose exec floci aws --region ap-south-1 \
  aws --region ap-south-1 sqs delete-message \
    --queue-url http://floci:4566/000000000000/user-audit-q \
    --receipt-handle "$RECEIPT" --region ap-south-1
```

#### Step 6 — Inspect the outbox in Postgres

The outbox table is the ground truth for what was enqueued and whether it was delivered:

```bash
# All events — published and pending
docker compose exec postgres \
  psql -U user_profile_app -d user_profile -c \
  "SELECT id, event_type, attempts,
          published_at IS NOT NULL AS published,
          last_error
   FROM outbox_events
   ORDER BY created_at DESC LIMIT 20;"

# Events that failed and were moved to the dead-letter table
docker compose exec postgres \
  psql -U user_profile_app -d user_profile -c \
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

#### Step 7 — (Optional) floci-ui web console

`make docker-up` also starts **floci-ui** at **http://localhost:4500** — a faster way to confirm an event landed on the right queue than shelling into the CLI:

1. Open **http://localhost:4500** → sidebar → **Integration → SQS**. You'll see all queues `init-floci.sh` provisioned (`user-audit-q`, `user-authz-q`, `user-wf-q`, `tenant-lifecycle-user-profile-q`, `delegation-events-user-profile-q`).
2. Trigger an event (exercise a real endpoint or publish directly — see Step 4 above).
3. Refresh the SQS list. The **Messages** count should increase on queues whose filter policy matches.

Note: floci-ui shows queue metadata and message counts; use the CLI (Steps 2–5 above) to read message payloads.

#### Troubleshooting events

| Symptom | Likely cause | Fix |
|---------|-------------|-----|
| SQS queue is empty after a successful write | SNS topic or SQS subscription was not created | Run Step 2 manual setup commands |
| `outbox_events` row has `last_error` containing `404 NotFound` | Topic ARN in `SNS_TOPIC_ARN` does not match the created topic | Verify topic exists; recreate with Step 2 commands |
| `outbox_events` is empty after a write | Event was published and the row was pruned, **or** the write did not go through | Re-check the HTTP response code; a `2xx` guarantees the outbox row was committed |
| Messages keep reappearing after `receive-message` | Normal — `receive-message` only hides messages (visibility timeout). Use `delete-message` to remove them permanently |
| `NewGlueCodec` fails at startup with `prefetch glue schema ... EntityNotFoundException` | The Glue registry does not have the expected schema registered (common when `GLUE_REGISTRY_NAME` is set but `init-floci.sh` did not complete) | Run `docker compose logs floci | grep ERROR`, or `make schema-verify` to confirm the four expected schemas exist. `GLUE_REGISTRY_NAME=iam-events` is set by default in `.env-example` — floci always has Glue |

---

## Testing

- Tests live under **`test/`** (separate package tree from `internal/`).
- Always use `-coverpkg=./internal/...,./pkg/...` when measuring coverage; `make cover` handles this correctly.
- **Testcontainers:** PostgreSQL and Valkey integration tests spin up real containers. Docker must be running. Pass `-short` to skip integration tests without Docker.
- **`test/fixtures/`** provides shared fakes: `FakeAvailabilityRepo`, `MockCache`, `FailingMockCache`, `FakeTxRunner`, `MockContextEventPublisher`, `NewUser`, `NewRequestContext`.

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
| `APP_NAME` | `iam-user-profile` | `iam-user-profile` | Prometheus label, OTel service name |
| `APP_ENV` | `dev` / `prod` | `dev` | Zap log format; OTLP insecure default; controls whether dev tools (`/swagger`, `/asyncapi`) are served |
| `ENV` | `dev` / `staging` / `prod` | (empty → `DEV`) | AsyncAPI viewer environment badge colour: green (`DEV`) / amber (`STAGING`) / red (`PROD`) |
| `APP_PORT` | `8080` | `8080` | HTTP listen port (API) |
| `METRICS_PORT` | `9090` | `9090` | `/metrics` listen port — a separate `http.Server` from `APP_PORT`, so a NetworkPolicy can grant Prometheus scrape access without also granting API access |
| `DATABASE_URL` | `postgres://...` | — | Full DSN (overrides individual `PG_*` vars) |
| `PG_HOST` | `localhost` | — | PostgreSQL host |
| `PG_PORT` | `5433` | `5432` | PostgreSQL port; `5433` in local dev (PgBouncer) |
| `PG_USER` | `user_profile_app` | — | PostgreSQL user |
| `PG_PASSWORD` | `devpassword` | — | PostgreSQL password |
| `PG_DBNAME` | `user_profile` | — | Database name |
| `PG_SSLMODE` | `disable` / `require` | `require` | TLS mode; set `disable` for local dev |
| `PG_BOUNCER_MODE` | `true` / `false` | `false` (prod); `true` (local dev) | Enables simple-query protocol; required when pool routes through PgBouncer transaction pooling |
| `MIGRATION_DATABASE_URL` | `postgres://...@localhost:5434/...` | — | **Required.** Direct Postgres DSN for migrations (bypasses PgBouncer — advisory locks are session-scoped). In local dev use host port `5434` (docker-compose maps `5434:5432`); in deployed environments use the in-cluster Postgres service on port `5432`. Must NOT point at PgBouncer. |
| `SYSTEM_DATABASE_URL` | `postgres://user_profile_migrator:...@postgres:5432/user_profile?sslmode=require` | — | **LLD §4.4** BYPASSRLS pool DSN. Used by the erasure reconciler, the OOO expiry sweep, and the compliance-metric exporters (`runProvisionalStaleExporter`, `runSignatureErasurePendingExporter`, `runRLSViolationExporter`). Must target a role with `BYPASSRLS` — either `user_profile_migrator` or the `admin_readonly` role (provisioned in `internal/adapter/outbound/postgres/migrations/000001_schema.up.sql`). Falls back to `DATABASE_URL` in dev with a startup warning; cross-tenant queries then return 0 rows under RLS. |
| `PG_MAX_CONNS` | `10` | `10` | Pool max connections |
| `PG_MIN_CONNS` | `0` | `0` | Pool min idle connections |
| `PG_SLOW_QUERY_THRESHOLD` | `200ms` | `200ms` | Log queries slower than this |
| `VALKEY_URL` | `rediss://localhost:6379` | — | Valkey / Redis connection string. **Must use `rediss://` scheme in `production` and `staging`** — plaintext URL causes startup failure in those environments. |
| `SNS_TOPIC_ARN` | `arn:aws:sns:...` | — | SNS topic for `iam-user-events` |
| `SQS_QUEUE_URL` | `https://sqs...` | — | SQS queue URL for `tenant-lifecycle-user-profile-q` (`TenantOffboarded` consumer; empty = consumer idle) |
| `DELEGATION_EVENTS_QUEUE_URL` | `https://sqs...` | — | SQS queue URL for `delegation-events-user-profile-q` (`DelegationEnded` consumer — Gap 7 Option C; empty = consumer idle) |
| `SQS_CONCURRENCY` | `2` | `2` | Concurrent message handler goroutines |
| `SQS_MAX_MESSAGES` | `10` | `10` | Messages per `ReceiveMessage` poll |
| `SQS_WAIT_SECONDS` | `20` | `20` | Long-poll wait time |
| `SQS_VISIBILITY_TIMEOUT` | `30s` | `30s` | Message visibility timeout while a handler runs |
| `AWS_REGION` | `ap-south-1` | `ap-south-1` | AWS region |
| `AWS_ACCESS_KEY_ID | `test` | — | AWS credentials (use IRSA in production — reference IAM policy, Terraform snippet, and setup guide live under [`deploy/iam/`](deploy/iam/)) |
| `AWS_SECRET_ACCESS_KEY` | `test` | — | AWS credentials |
| `AWS_ENDPOINT_URL` | `http://localhost:4566` | — | floci endpoint (leave unset in production) |
| `GLUE_REGISTRY_NAME` | `iam-user-profile-registry` | — | AWS Glue Schema Registry name; omit in dev (falls back to `NoopCodec`) |
| `GLUE_REGISTRY_ARN` | `arn:aws:glue:...` | — | Glue registry ARN for IAM policy scoping (required in production) |
| `S3_BUCKET` | `user-profile-signatures` | — | S3 bucket for signature images |
| `S3_PRESIGN_EXPIRY_SECONDS` | `300` | `300` | Presigned URL TTL |
| `S3_REPLICA_BUCKET` | `user-profile-signatures-replica` | — | **LLD §8.7 K2.** Cross-region CRR replica bucket name. When set, `ObjectStore.DeleteAllVersions` sweeps BOTH primary and replica during GDPR erasure (S3 does not replicate version-specific deletes). Leave empty for single-region deployments. |
| `S3_REPLICA_REGION` | `eu-west-1` | — | Region of the replica bucket. If the replica is in the same region as the primary, leave empty. |
| `OTEL_SERVICE_NAME` | `iam-user-profile` | `APP_NAME` | OTel `service.name` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `localhost:4317` | `localhost:4317` | OTLP/gRPC collector |
| `OTEL_EXPORTER_OTLP_INSECURE` | `true` | `true` in dev | Plaintext OTLP (set `false` in production) |
| `OUTBOX_POLL_INTERVAL` | `500ms` | `500ms` | Transactional outbox poll frequency |
| `OUTBOX_BATCH_SIZE` | `50` | `50` | Events per outbox batch |
| `OUTBOX_MAX_ATTEMPTS` | `5` | `5` | Max outbox retry attempts before dead-letter |
| `OUTBOX_DRAIN_TIMEOUT` | `30s` | `30s` | Time to wait for in-flight outbox publishes to complete during graceful shutdown |
| `OUTBOX_PUBLISH_CONCURRENCY` | `4` | `1` | Number of concurrent SNS publish goroutines in the outbox runner |
| `OUTBOX_PUBLISH_TIMEOUT` | `10s` | (platform default) | Per-message publish timeout for SNS calls |
| `OUTBOX_STARTUP_JITTER` | `2s` | `0` | Random delay before the first outbox poll cycle (prevents thundering herd on deployment) |
| `OUTBOX_CLAIM_LEASE_DURATION` | `10m` | `10m` | How long the outbox runner leases a batch before another runner can claim it |
| `SIGNATURE_ERASURE_RECONCILE_BATCH` | `100` | `100` | Max user rows processed per signature-erasure reconcile tick |
| `PROCESSED_EVENTS_TTL_DAYS` | `8` | `8` | Days to retain processed SQS event IDs in `processed_events` before pruning (PE-1: strictly > 7-day SQS lifetime) |
| `CACHE_TTL_SECONDS` | `300` | `300` | Base TTL in seconds for Valkey cache entries (actual TTL = base ± 30 s jitter) |
| `OOO_SWEEP_INTERVAL_SECONDS` | `60` | `60` | Interval for expiring OOO windows |
| `RAG_SERVICE_URL` | `http://localhost:8081` | — | RAG & Generation service (LLM model allow-list) |
| `RAG_MODELS_CACHE_TTL` | `5m` | `5m` | Cache TTL for allowed model list |
| `FALLBACK_LLM_MODELS` | `claude-sonnet-4-6,claude-haiku-4-5` | (built-in list) | Comma-separated override for the LLM model allow-list; used when RAG service is unavailable or returns no models |
| `DOCS_AUTH_TOKEN` | `<random-secret>` | — | Bearer token required to access `/swagger` and `/asyncapi` in production (`APP_ENV=production`). If unset in production, developer tools are served unauthenticated (startup warning logged). |
| `DOCS_ENABLED` | `true` / `false` | — | When `APP_ENV=production`, opt-in to serving `/swagger` and `/asyncapi` (requires `DOCS_AUTH_TOKEN` to be safe) |

---

## Security

| Topic | Guidance |
|-------|---------|
| **Trust boundary** | `x-user-id`, `x-tenant-id`, and `x-tenant-roles` must be injected by a **trusted API gateway** after authentication. Never allow clients to set these headers directly. |
| **Row-Level Security** | Every PostgreSQL query runs with `app.user_id` and `app.tenant_id` GUCs set. RLS policies enforce tenant isolation at the database layer. A missing or mismatched GUC fails closed. |
| **Signature tenant scope** | `object_key` is validated to start with `<tenant_id>/` before any S3 operation. Server-side SHA-256 verification prevents object substitution attacks. |
| **Rate limiting** | `POST /users:batch` is rate-limited per caller (20 req/s, burst 5) — each unique `x-user-id` gets an independent in-process token bucket; idle buckets are evicted after 1 hour. Signature presign endpoint is rate-limited (10 req/window per user) via a Valkey fixed-window counter; fails open on cache error so a Valkey outage does not block uploads. All rate-limited endpoints return `X-RateLimit-*` headers on every response. |
| **Input validation** | All write endpoints return all validation errors (not fail-fast) as structured 422 responses. Validation logs emit field and code only — no PII values are logged. |
| **PII / GDPR** | `DELETE /internal/users/:id` scrubs all PII fields (email, name, phone, credentials) with anonymous placeholders before soft-deleting. Signature keys are queued for async S3 deletion. |
| **Username normalisation** | Usernames are normalised to lowercase on ingest from the IdP. The service validator (`ValidateUsername`) enforces `[a-z0-9_-]{3,64}` after normalisation. |
| **Credentials** | Credential values are stored as a comma-separated list with a restricted character set (`[a-zA-Z0-9\-/(). ]`). Values containing `@`, `+`, or control characters are rejected at the API layer. |
| **Internal endpoints** | `/internal/*` routes require the `iam-system` role. Enforce this at the API gateway; never expose internal routes to the public internet. |
| **Valkey TLS** | `VALKEY_URL` must use `rediss://` (TLS) scheme in `production` and `staging` environments. The service fails to start if a plaintext URL is detected in those environments. |
| **Developer tools auth** | When `APP_ENV=production`, `/swagger` and `/asyncapi` routes require `Authorization: Bearer <DOCS_AUTH_TOKEN>`. If `DOCS_AUTH_TOKEN` is not set, a startup warning is logged and the routes are unauthenticated. Disable `DOCS_ENABLED` in production to eliminate the routes entirely. |

---

## CI

GitHub Actions runs on push/PR to `main`. Jobs run in parallel where possible:

**`validate-test` job** (single job — every step below runs in sequence, so a race-detector failure or a coverage-gate failure both block everything downstream):
1. Race detector + coverage — unit + postgres + integration with `-race`, then merge coverage profiles
2. Coverage gate — combined statement coverage must be **≥ 95%**; uploads `coverage.out` as an artifact and emits a `pct` output consumed by the PR summary
3. Architecture lint — `go-arch-lint` (binary cached) enforces Clean Architecture dependency rules
4. Swagger staleness check — `make swag` + assert `docs/swagger/` is up to date
5. Event schema sync — `schema-gov extract --check` verifies `internal/eventschema/*.json` matches `api/asyncapi.yaml`

**`validate-quality` job:**
6. Format — `gofmt`
7. Tidy drift — `go mod tidy` + diff check
8. Vet — `go vet ./...`
9. Lint — `golangci-lint` (with inline GHA annotations)
10. Vulnerability scan — `govulncheck`
11. Module integrity — `go mod verify`

**Additional CI jobs:**
- `build-image` — lints the Dockerfile (Hadolint + `.dockerignore` check) as its first steps, then a Docker Buildx build cached to GHA + GHCR registry cache (fork-safe); `linux/amd64` only. A lint failure exits before the build starts — no separate lint job/job-minute.
- `changelog-check` — fails the PR if `CHANGELOG.md` is not updated when files under `internal/`, `api/`, `deploy/`, or `cmd/` change
- `trivy` — CVE scan (CRITICAL/HIGH/UNKNOWN); SARIF uploaded to Security tab; CycloneDX SBOM artifact retained 90 days
- `smoke` — smoke tests against the cached image
- `pr-summary` — posts or updates a single Markdown status table on every PR push, including live coverage % (read from `validate-test`'s `pct` output)

**Push to `main`** — `push` job: builds and pushes a `linux/amd64` image to GHCR, signs it with Cosign keyless signing (Sigstore OIDC), and self-verifies the signature.

**Release** (`v*` tags): validate → build → docker (CVE scan + SBOM + Cosign sign+verify) → **deploy-gate** (Helm upgrade + rollout verify + 2-min error-rate check; auto-rollback via `helm rollback` on failure) → GitHub Release with semver tags, `checksums.txt`, CycloneDX SBOM, and SLSA provenance. Schema registry jobs (`schema-registry.yml`) register event schemas to AWS Glue via `schema-gov register` and commit `docs/schema-changelog.md`. Operational procedures for the registry (drift, rollback, missing-schema recovery) are documented in [`docs/runbook-schema-registry.md`](docs/runbook-schema-registry.md).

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

`docker-compose.yml` in this repo starts the **infrastructure dependencies only** — not the service itself. This is intentional: the service runs via `make run` or `go run` so you get fast rebuilds during development.

| Container | Image | Port | Purpose |
|-----------|-------|------|---------|
| `postgres` | `postgres:17-alpine` | `5432` | Primary store with RLS (direct connections for migrations) |
| `pgbouncer` | `edoburu/pgbouncer` | `5433` | Connection pooler (transaction mode) — app connects here |
| `redis` | `valkey/valkey:8-alpine` | `6379` | Cache (Valkey is Redis-compatible) |
| `floci` | `floci/floci:2.1.0-compat` | `4566` | SNS, SQS, S3, Glue Schema Registry (all free, no Pro licence) |
| `floci-ui` | `floci/floci-ui:0.5.0` | `4500` | Web console — http://localhost:4500 |

> **Glue Schema Registry is included free in floci.** `GLUE_REGISTRY_NAME=iam-events` is set by default in `.env-example` and `init-floci.sh` registers all four event schemas on startup — GlueCodec wire format runs locally with no licence token.

```bash
# Start all infrastructure containers (PostgreSQL + PgBouncer + Valkey + floci + floci-ui)
make docker-up        # equivalent to: docker compose up -d postgres pgbouncer redis floci floci-ui

# Stop and remove containers (data volumes preserved)
make docker-down

# Wipe volumes too (full reset)
docker compose down -v
```

The floci init script (`scripts/init-floci.sh`) automatically creates the `user-profile-signatures` S3 bucket, the `iam-user-events` SNS topic, all fan-out SQS queues (`user-audit-q`, `user-authz-q`, `user-wf-q`, `tenant-lifecycle-user-profile-q`, `delegation-events-user-profile-q`) with DLQs and SNS filter subscriptions, and the `iam-events` Glue registry with all four event schemas — no Pro licence needed.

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
    image: postgres:17-alpine
    environment:
      POSTGRES_USER:     user_profile_app
      POSTGRES_PASSWORD: devpassword
      POSTGRES_DB:       user_profile
    volumes:
      - iam_postgres_data:/var/lib/postgresql/data
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U user_profile_app -d user_profile"]
      interval: 5s
      timeout: 5s
      retries: 5

  iam-valkey:
    image: valkey/valkey:8-alpine
    healthcheck:
      test: ["CMD", "valkey-cli", "ping"]
      interval: 5s
      timeout: 5s
      retries: 5

  iam-floci:
    image: floci/floci:2.1.0-compat
    environment:
      FLOCI_DEFAULT_REGION: ap-south-1
      FLOCI_DEFAULT_ACCOUNT_ID: "000000000000"
      FLOCI_HOSTNAME: iam-floci
    healthcheck:
      test: ["CMD", "aws", "--endpoint-url=http://localhost:4566", "--region", "ap-south-1", "s3", "ls"]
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
      PG_PORT:          "5433"
      PG_BOUNCER_MODE:  "true"
      PG_USER:          user_profile_app
      PG_PASSWORD:      devpassword
      PG_DBNAME:        user_profile
      PG_SSLMODE:       disable
      VALKEY_URL:       iam-valkey:6379
      AWS_REGION:       ap-south-1
      AWS_ACCESS_KEY_ID:     test
      AWS_SECRET_ACCESS_KEY: test
      AWS_ENDPOINT_URL: http://iam-floci:4566
      S3_BUCKET:        user-profile-signatures
      SNS_TOPIC_ARN:    arn:aws:sns:ap-south-1:000000000000:iam-user-events
      OTEL_EXPORTER_OTLP_INSECURE: "true"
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
  - path: ../iam-user-profile/docker-compose.yml   # starts postgres, redis, floci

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
| PostgreSQL (direct — migrations only) | `localhost` | `5432` |
| PgBouncer (app connections) | `localhost` | `5433` |
| Valkey | `localhost` | `6379` |
| floci | `localhost` | `4566` |

---

### Health and readiness checks

| Endpoint | Returns | Use for |
|----------|---------|---------|
| `GET /healthz` | `200 {"status":"ok"}` | Liveness probe — no auth required |
| `GET /readyz` | `200 {"status":"ready"}` or `503` | Readiness probe — checks DB + cache connectivity |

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

The service will not start without these:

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
SNS_TOPIC_ARN=arn:aws:sns:ap-south-1:000000000000:iam-user-events
```

If `SNS_TOPIC_ARN` is empty, the outbox runner is a no-op — events accumulate in `outbox_events` but are not published. This is intentional for local development when you don't need downstream consumers.

---

## Cross-service dependencies

Most read endpoints (`GET /users/:id`, `POST /users:batch`, `GET /internal/users/:id/llm-context`, availability and preferences reads) have **no** synchronous cross-service dependency — served from Postgres + Valkey only. Signature operations are the exception (see table below).

### Outbound sync dependencies (this service calls)

| Operation | Sync dependency | Posture | On failure |
|---|---|---|---|
| LLM preference write — model name validation | RAG & Generation Service (`RAG_SERVICE_URL`) — `startModelFetcher` polls in the background on a 5-minute TTL; **not** a per-request call | fail-open | Falls back to `FALLBACK_LLM_MODELS` built-in allow-list; preference write succeeds with cached or built-in model list |
| Signature presign (`POST /users/:id/signature`) | AWS S3 — presigned PUT URL generation | fail-closed | `503`; no presigned URL returned, upload cannot proceed |
| Signature confirm (`PUT /users/:id/signature`) | AWS S3 — `GetObject` streamed for server-side SHA-256 verification | fail-closed | `503`; upload not confirmed, `signature_key` not written to the user row |
| Signature GET (`GET /internal/users/:id/signature`) | AWS S3 — presigned GET URL generation | fail-closed | `503`; Approver workflow service cannot render the signature |
| Signature erasure (`DELETE /users/:id/signature`, CronJob reconciler) | AWS S3 — `DeleteAllVersions` across primary bucket (+ `S3_REPLICA_BUCKET` when set) | fail-open + durable retry | Sets / leaves `signature_erasure_pending = true`; CronJob reconciler retries every 5 min until S3 confirms full version deletion |

### Services that depend on this service (inbound callers)

| Caller | Endpoint(s) | Call posture | On this service being down |
|---|---|---|---|
| IAM Event Consumer (Keycloak `user.created`) | `POST /internal/users` | Sync HTTP, `iam-system` role | Caller retries; provisioning is idempotent — safe to replay at-least-once |
| IAM Event Consumer (Keycloak `user.updated`) | `PATCH /internal/users/:id` | Sync HTTP, `iam-system` role | Caller retries; `event_time` recency guard prevents stale overwrites on recovery |
| IAM Event Consumer (Keycloak `user.deleted`) | `DELETE /internal/users/:id` | Sync HTTP, `iam-system` role | Caller retries; GDPR scrub is delayed but not lost |
| Delegation Service — Create immediate (DLG-2) | `PUT /internal/users/:id/availability` (DEL-6) — delegate OOO check + set pointer; **call order is critical**: User Profile succeeds before Delegation commits its row or emits `DelegationStarted` | Sync HTTP, `iam-system` role | **fail-closed** — `503 user_profile_unavailable`; no delegation written |
| Delegation Service — Create future-dated (DLG-2, `scheduled`) | `PUT /internal/users/:id/availability` (DEL-6) — **not called at create time**; deferred until the `delegation-activation` CronJob promotes the row once `starts_at` is reached | — | — |
| Delegation Service — Cancel (DLG-3) | `PUT /internal/users/:id/availability` (DEL-6) — clear delegate pointer | Sync HTTP, `iam-system` role | fail-open — cancel commits; pointer-clear omitted |
| Delegation Service — Reassign end-leg (DLG-5) | `PUT /internal/users/:id/availability` (DEL-6) — clear old delegate's pointer | Sync HTTP, `iam-system` role | fail-open — end-leg commits; pointer-clear omitted |
| Delegation Service — Reassign create-leg (DLG-5) | `PUT /internal/users/:id/availability` (DEL-6) — membership check + set new delegate's pointer | Sync HTTP, `iam-system` role | **fail-closed** — `503`; full reassign rolled back |
| Delegation Service — `delegation-activation` CronJob | `PUT /internal/users/:id/availability` (DEL-6) — flip `scheduled` → `active` once `starts_at` reached | Sync HTTP, `iam-system` role | **fail-closed** — row stays `scheduled`; retried at next `*/5` run |
| Delegation Service — `delegation-expiry` CronJob | `PUT /internal/users/:id/availability` (DEL-6) — clear pointer on expiry | Sync HTTP, `iam-system` role | self-retrying — row stays `active`; retried at next `*/5` run |
| RAG & Generation Service (per generation request) | `GET /internal/users/:id/llm-context` | Sync HTTP, `iam-system` role; served from Valkey projection key (TTL 300 s) | RAG service should degrade to a generic system prompt; Valkey cache buffers brief outages |
| Approver Workflow Service (document render) | `GET /internal/users/:id/signature` | Sync HTTP, `iam-system` role | Approver renders a placeholder; `404` is a valid "no signature uploaded yet" signal — not an error |
| Any service or UI resolving user display | `GET /api/v1/users/:id`, `POST /api/v1/users:batch` | Sync HTTP; gateway-scoped roles | Callers handle `404` as "no profile yet" (default display name, assume available); batch returns `missing[]` for unknown IDs rather than `404` |

### Async consumers of this service's events

Services that subscribe to `iam-user-events` via SQS filter policy — not a sync dependency, but break if events stop publishing:

| Subscriber queue | Events consumed | Consumer |
|---|---|---|
| `user-audit-q` | All four event types (catch-all, no filter) | Audit Log Service |
| `user-authz-q` | `UserUpdated`, `UserAvailabilityChanged`, `UserDeleted` | AuthZ Enrichment (cache invalidation) |
| `user-wf-q` | `UserAvailabilityChanged`, `UserDeleted` | Workflow / Delegation Service (reassignment triggers) |

This service also **consumes** two events itself:
- `TenantOffboarded` from `iam.tenant.events` (produced by Realm Provisioner), delivered via `tenant-lifecycle-user-profile-q` and driving the tenant-wide GDPR scrub (`ScrubTenant`).
- `DelegationEnded` from `iam.delegation.events` (produced by the Delegation Service), delivered via `delegation-events-user-profile-q` and driving the Gap 7 Option C self-healing: `DelegationEventConsumer` calls `AvailabilityService.ClearDelegatePointer` to clear stale `delegate_id` pointers when a delegation ends.

Neither queue is a sync dependency — at-least-once SQS delivery retries until each operation commits.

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
| [`.claude/development-guide.md`](.claude/development-guide.md) | Design decisions, extending the service, error codes, troubleshooting |

---

## License / ownership

BCBP Solutions FZC LLC — internal platform service. Not for external distribution.
