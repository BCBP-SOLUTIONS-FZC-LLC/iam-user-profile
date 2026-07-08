# iam-user-profile

Application-side user record for the XpertPMS platform — everything about a user that Keycloak does not own.

**Repository:** `github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile`  
**Module:** Go 1.26.5+ · private module · deployed as a containerised microservice (3–10 replicas, HPA on RPS)

---

## Mental model

This service is the authoritative store for the **mutable, application-layer profile** that lives alongside Keycloak's immutable identity record.

| Layer | What it owns | What it does NOT own |
|-------|-------------|----------------------|
| **Identity display** | `display_name`, `job_title`, timezone, locale, phone, credentials | Email, username, roles, password — owned by Keycloak |
| **Availability** | Current status (`available` / `busy` / `ooo`), OOO window, delegate pointer | Delegation grants — owned by Org & Membership service |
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
| `POST` | `/users/batch` | Batch get up to 200 profiles |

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
| `signature_image_hash` | Exactly 64 lowercase hex characters (SHA-256) | `invalid_hash` |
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
│   │   └── service/                   # Use cases + pure input validators (ValidateEmail, ValidatePhone, …)
│   └── adapter/
│       ├── inbound/
│       │   ├── http/                  # Gin handlers, DTOs, middleware · AsyncAPIHandler · SwaggerThemeHandler · SwaggerInitializerHandler
│       │   └── consumer/              # SQS consumer (wired, empty subscription at MVP)
│       └── outbound/
│           ├── postgres/              # Repository implementations + golang-migrate migrations
│           ├── valkey/                # Cache (go-redis/v9)
│           ├── eventbus/              # SNS publisher + transactional outbox runner
│           └── s3/                    # Signature object store (aws-sdk-go-v2)
├── api/asyncapi.yaml                  # AsyncAPI 3.0 spec — iam-user-events SNS channel + Glue schemas
├── docs/swagger/                      # Auto-generated Swaggo output (checked in)
├── deploy/helm/                       # Helm chart; supports classic Ingress and Envoy Gateway HTTPRoute
└── test/
    ├── unit/                          # Fast unit tests — no Docker required
    ├── postgres/                      # RLS + DB integration (testcontainers-go)
    ├── integration/                   # Cross-layer tests
    ├── e2e/                           # End-to-end
    ├── smoke/                         # Live services
    └── fixtures/                      # Shared fakes (FakeAvailabilityRepo, MockCache, FakeTxRunner, …)
```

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
| **Primary store** | PostgreSQL 15+ | Row-Level Security on every table; GUC `app.user_id` / `app.tenant_id` set per transaction |
| **Cache** | Valkey (Redis-compatible) | User profiles cached 5 min ± 30 s jitter; invalidated on write |
| **Events** | AWS SNS + transactional outbox | `platform-events` — outbox runner polls every 500 ms |
| **Signature storage** | AWS S3 | Tenant-scoped prefix `<tenant_id>/`; presigned PUT URLs expire in 300 s |
| **Message queue** | AWS SQS | Consumer wired; empty subscription at MVP (forward-compat) |

### Shared library dependencies

| Library | Version | Purpose |
|---------|---------|---------|
| `platform-gincommon` | v1.2.0 | HTTP middleware, Zap logging, OTel tracing, Prometheus metrics |
| `platform-pgcommon` | v1.1.1 | pgx/v5 pool, RLS GUC injection, migrations, error helpers |
| `platform-events` | v1.3.0 | Transactional outbox, SNS publisher, SQS consumer |

---

## Integrating with other services

This section is for **platform service authors** who need to read user profile data, react to profile events, or call internal endpoints from another service in the mesh.

### 1. Prerequisites

Every caller must:

1. Run on the **internal service mesh** (mTLS + NetworkPolicy). Public internet cannot reach `/internal/*`.
2. Forward `x-user-id`, `x-tenant-id`, and `x-tenant-roles` headers — populated by your own middleware from the incoming request context.
3. Add `x-tenant-roles: iam-system` **only** on internal write calls (`POST /internal/users`, etc.). This role is reserved for the event consumer and Org & Membership service.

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

### 4. Batch reading profiles (hot path)

Use the batch endpoint when resolving lists of users (participant lists, assignee dropdowns, team views). Saves N-1 round trips.

```bash
POST /api/v1/users/batch
Content-Type: application/json
x-user-id:   <caller>
x-tenant-id: <tenant>

{ "ids": ["uuid1", "uuid2", "..."] }   # max 200 per request
```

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
  "tenant_id":           "...",
  "display_name":        "Alice Smith",
  "job_title":           "Staff Engineer",
  "timezone":            "America/New_York",
  "locale":              "en-US",
  "preferred_model":     "claude-opus-4-7",
  "writing_tone":        "technical",
  "templates":           ["Summarise in 3 bullets:", "Draft a reply:"],
  "context_documents":   ["s3://docs/glossary.pdf"],
  "availability_status": "available"
}
```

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
  "url":                  "https://s3.amazonaws.com/...?X-Amz-Signature=...",
  "signature_image_hash": "e3b0c44...",
  "expires_in_seconds":   300
}
```

- 404 means the user has not uploaded a signature yet — render a placeholder.
- URL expires in 300 s. Fetch a fresh URL per document render; do not cache the presigned URL.
- Verify the hash client-side if tamper detection is required for the approval record.

### 7. Org & Membership service — OOO with delegation

When a user sets OOO through Org & Membership (which manages the delegation grant), that service **drives the User Profile write** after its own pre-flight checks:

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
  "delegate_id":      "b2c3d4e5-...",
  "note":             "Annual leave",
  "expected_version": 3
}
```

**Call order is critical:**
1. Org & Membership validates delegate (active, same tenant).
2. Org & Membership calls `PUT /internal/users/:id/availability` — User Profile re-validates delegate as defence-in-depth.
3. **Only if step 2 succeeds** does Org & Membership commit its own delegation row and emit `DelegationStarted`.

This ordering guarantees no `DelegationStarted` event without a matching `user_availability` record.

### 8. Event Consumer (Keycloak provisioning)

The IAM event consumer calls these endpoints on Keycloak webhook events:

| Keycloak event | Endpoint | Notes |
|----------------|----------|-------|
| `user.created` | `POST /internal/users` | Idempotent — safe to replay |
| `user.updated` | `PATCH /internal/users/:id` | Only fields present in payload are updated; `_overridden` flags respected |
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
| `user.provisioned` | `user_id`, `email`, `username` | Seed user records in other services (Audit, AuthZ cache warmup) |
| `user.updated` | `user_id`, `changed_fields[]`, `email?` | Invalidate downstream caches; re-enrich AuthZ context if `email` is present in the data |
| `user.availability.changed` | `user_id`, `status`, `delegate_user_id?` | Trigger workflow reassignment; update routing tables |
| `user.deleted` | `user_id` | Hard-delete or anonymise references in your own tables |

**Envelope shape (SNS → SQS):**

```json
{
  "id":            "01926f3a-...",
  "type":           "user.availability.changed",
  "tenant_id":     "f0e1d2c3-...",
  "subject":       "a1b2c3d4-...",    // duplicates data.user_id — present for broker-level filtering
  "source":        "iam-user-profile",
  "time":          "2026-06-19T10:30:00Z",
  "specversion":   "1",
  "actor":          "a1b2c3d4-...",    // user_id of the actor who triggered the event
  "data": {
    "user_id":      "a1b2c3d4-...",
    "status":       "ooo",
    "delegate_user_id": "b2c3d4e5-..."
  }
}
```

`tenant_id` appears only at the top-level envelope — it is intentionally absent from `data`.

**Idempotency:** The `id` field is a UUID v7. Record `(id, consumer_name)` in a `processed_events` table and skip duplicates — the outbox uses at-least-once delivery.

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

**All other errors (400 / 403 / 404 / 409 / 500)** — single error, compatible with `gincommon.ErrorResponse`:

```json
{ "code": "version_conflict", "message": "record was modified by another writer" }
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
| `POST /users/batch` | 20 req/s sustained · burst 5 | Per caller (`x-user-id`) — in-process token bucket; `X-RateLimit-Limit` header reports **20** (sustained rate per replica); idle buckets evicted after 1 hour |
| `POST /users/:id/signature` | 10 req / window | Valkey fixed-window counter (keyed by `{tenant}:{user}`); fails open on cache error — a Valkey outage does not block signature uploads |
| All other endpoints | No hard limit | Subject to API gateway throttling |

A `429 Too Many Requests` response includes `X-RateLimit-Limit`, `X-RateLimit-Remaining`, and `X-RateLimit-Reset` headers. The caller should back off until the reset timestamp.

---

## Local development

### Prerequisites

- Go 1.26.5+
- Docker (for PostgreSQL, Valkey, and LocalStack)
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
| `make docker-up` | Start PostgreSQL + Valkey + LocalStack |
| `make docker-down` | Stop containers |
| `make clean` | Remove `bin/` artefacts |
| `make extract-schemas` | Derive `internal/eventschema/*.json` from `api/asyncapi.yaml` (runs Docker) |
| `make schema-pull` | Pull the `platform-schemagov` Docker image (`0.4`) |
| `make schema-validate` | Validate AsyncAPI + event schemas — 8 passes, no AWS credentials needed |
| `make schema-diff CURRENT=… PROPOSED=…` | Show compatibility diff between two schema files |
| `make schema-register` | Register event schemas to Glue (requires `GLUE_REGISTRY_NAME`) |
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

The AsyncAPI viewer shows an environment badge (`DEV` / `STAGING` / `PROD`) driven by the `ENV` environment variable (green / amber / red). Search, expand/collapse per schema, copy field names, and light/dark mode are all built in — no CDN dependencies, rendered server-side.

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
                               SNS topic: iam-user-events        (LocalStack)
                                      │
                               SNS fan-out to: user-audit-q, user-authz-q, user-wf-q   (LocalStack)
                                      │
                               your consumer / curl / LocalStack Desktop
```

The outbox insert is atomic with the business write — if the HTTP request succeeds (2xx) an event **will** appear in `outbox_events`. The runner delivers it to SNS within one poll interval (default 500 ms).

#### Step 1 — Start infrastructure

```bash
make docker-up
```

`docker-compose.yml` starts PostgreSQL, PgBouncer, Valkey, and LocalStack. The LocalStack init script (`scripts/init-localstack.sh`) automatically creates:

| Resource | Type | ARN / URL |
|----------|------|-----------|
| `iam-user-events` | SNS topic | `arn:aws:sns:ap-south-1:000000000000:iam-user-events` |
| `user-audit-q` | SQS queue (all events) | `http://localhost:4566/000000000000/user-audit-q` |
| `user-authz-q` | SQS queue (user.updated, user.availability.changed, user.deleted) | `http://localhost:4566/000000000000/user-authz-q` |
| `user-wf-q` | SQS queue (user.availability.changed, user.deleted) | `http://localhost:4566/000000000000/user-wf-q` |

The queue is subscribed to the topic with `RawMessageDelivery=true` — SQS bodies are plain JSON envelopes, not wrapped in an SNS notification object.

#### Step 2 — Verify SNS/SQS exist

Use `awslocal` inside the LocalStack container (no local AWS CLI install needed):

```bash
# List SNS topics
docker exec iam-user-profile-localstack-1 \
  awslocal sns list-topics --region ap-south-1

# List SQS queues
docker exec iam-user-profile-localstack-1 \
  awslocal sqs list-queues --region ap-south-1

# Check queue depth (does not consume messages)
docker exec iam-user-profile-localstack-1 \
  awslocal sqs get-queue-attributes \
    --queue-url http://localhost:4566/000000000000/user-audit-q \
    --attribute-names ApproximateNumberOfMessages ApproximateNumberOfMessagesNotVisible \
    --region ap-south-1
```

If the init script failed (check with `docker logs iam-user-profile-localstack-1 | grep ERROR`), create the resources manually:

```bash
# Create SNS topic
docker exec iam-user-profile-localstack-1 \
  awslocal sns create-topic --name iam-user-events --region ap-south-1

TOPIC_ARN=arn:aws:sns:ap-south-1:000000000000:iam-user-events

# Create user-audit-q (all events) and subscribe it
QUEUE_URL=$(docker exec iam-user-profile-localstack-1 \
  awslocal sqs create-queue --queue-name user-audit-q \
    --region ap-south-1 --query QueueUrl --output text)

QUEUE_ARN=$(docker exec iam-user-profile-localstack-1 \
  awslocal sqs get-queue-attributes \
    --queue-url "$QUEUE_URL" --attribute-names QueueArn \
    --query 'Attributes.QueueArn' --output text --region ap-south-1)

docker exec iam-user-profile-localstack-1 \
  awslocal sns subscribe \
    --topic-arn "$TOPIC_ARN" \
    --protocol sqs --notification-endpoint "$QUEUE_ARN" \
    --attributes '{"RawMessageDelivery":"true"}' --region ap-south-1
```

#### Step 3 — Start the service

```bash
make run
```

The server connects to Postgres through PgBouncer (port 5433, transaction pooling). `MIGRATION_DATABASE_URL` points migrations directly at Postgres (port 5432) to bypass PgBouncer's advisory-lock restrictions.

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

A `201` response means the user row and the `user.provisioned` outbox event were committed atomically. Expect the message in SQS within ~500 ms.

Other events you can trigger:

```bash
# user.updated — change display name or availability
curl -s -X PATCH http://localhost:8080/api/v1/users/$USER_ID \
  -H "Content-Type: application/json" \
  -H "x-user-id: $USER_ID" -H "x-tenant-id: $TENANT_ID" \
  -d '{"display_name":"Alice B. Smith"}' | jq .

# user.availability.changed
curl -s -X PUT http://localhost:8080/api/v1/users/$USER_ID/availability \
  -H "Content-Type: application/json" \
  -H "x-user-id: $USER_ID" -H "x-tenant-id: $TENANT_ID" \
  -d '{"status":"busy"}' | jq .

# user.deleted
curl -s -X DELETE http://localhost:8080/api/v1/internal/users/$USER_ID \
  -H "x-user-id: $USER_ID" -H "x-tenant-id: $TENANT_ID" \
  -H "x-tenant-roles: iam-system" | jq .
```

#### Step 5 — Read messages from SQS

```bash
# Receive up to 10 messages (makes them invisible for 30 s, does NOT delete them)
docker exec iam-user-profile-localstack-1 \
  awslocal sqs receive-message \
    --queue-url http://localhost:4566/000000000000/user-audit-q \
    --max-number-of-messages 10 \
    --region ap-south-1 | jq '.Messages[].Body | fromjson'
```

Example output for a `user.provisioned` event:

```json
{
  "id":             "019ee815-610d-73d8-87fa-ad523fe75a33",
  "type":           "user.provisioned",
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
RECEIPT=$(docker exec iam-user-profile-localstack-1 \
  awslocal sqs receive-message \
    --queue-url http://localhost:4566/000000000000/user-audit-q \
    --max-number-of-messages 1 --region ap-south-1 \
    --query 'Messages[0].ReceiptHandle' --output text)

docker exec iam-user-profile-localstack-1 \
  awslocal sqs delete-message \
    --queue-url http://localhost:4566/000000000000/user-audit-q \
    --receipt-handle "$RECEIPT" --region ap-south-1
```

#### Step 6 — Inspect the outbox in Postgres

The outbox table is the ground truth for what was enqueued and whether it was delivered:

```bash
# All events — published and pending
docker exec iam-user-profile-postgres-1 \
  psql -U user_profile_app -d user_profile -c \
  "SELECT id, event_type, attempts,
          published_at IS NOT NULL AS published,
          last_error
   FROM outbox_events
   ORDER BY created_at DESC LIMIT 20;"

# Events that failed and were moved to the dead-letter table
docker exec iam-user-profile-postgres-1 \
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

#### Step 7 — (Optional) LocalStack Desktop / web UI

If you have a LocalStack Pro licence, [LocalStack Desktop](https://app.localstack.cloud) provides a visual resource browser.

1. Set `LOCALSTACK_AUTH_TOKEN=<your-token>` in `.env` (never in `.env-example` — it is committed to git).
2. Open LocalStack Desktop → **Resource Browser** → set region **`ap-south-1`**.
3. Navigate to **SNS → Topics** or **SQS → Queues → `user-audit-q` → Send/receive messages → Poll for messages**.

Without a Pro licence use `docker exec ... awslocal` (Steps 2–5 above) — it works identically.

#### Troubleshooting events

| Symptom | Likely cause | Fix |
|---------|-------------|-----|
| SQS queue is empty after a successful write | SNS topic or SQS subscription was not created | Run Step 2 manual setup commands |
| `outbox_events` row has `last_error` containing `404 NotFound` | Topic ARN in `SNS_TOPIC_ARN` does not match the created topic | Verify topic exists; recreate with Step 2 commands |
| `outbox_events` is empty after a write | Event was published and the row was pruned, **or** the write did not go through | Re-check the HTTP response code; a `2xx` guarantees the outbox row was committed |
| Messages keep reappearing after `receive-message` | Normal — `receive-message` only hides messages (visibility timeout). Use `delete-message` to remove them permanently |
| `GLUE_REGISTRY_NAME` is set and inserts fail with `invalid input syntax for type json` | Glue-encoded bytes are not valid JSONB. **Always leave `GLUE_REGISTRY_NAME` empty in local dev.** Glue encoding happens at the outbox-runner layer, not at enqueue time |
| LocalStack logs `"Header host contains invalid value"` and SNS→SQS fan-out does not work | LocalStack 3.x defaults to virtual-hosted-style queue URLs (`sqs.ap-south-1.localhost.localstack.cloud:4566`); its own SNS delivery rejects them. Fixed by `LOCALSTACK_HOST=localhost` in `docker-compose.yml` (already set) — recreate containers with `make docker-down && make docker-up` if upgrading from an older compose file |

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
| `APP_PORT` | `8080` | `8080` | HTTP listen port |
| `DATABASE_URL` | `postgres://...` | — | Full DSN (overrides individual `PG_*` vars) |
| `PG_HOST` | `localhost` | — | PostgreSQL host |
| `PG_PORT` | `5433` | `5432` | PostgreSQL port; `5433` in local dev (PgBouncer) |
| `PG_USER` | `user_profile_app` | — | PostgreSQL user |
| `PG_PASSWORD` | `devpassword` | — | PostgreSQL password |
| `PG_DBNAME` | `user_profile` | — | Database name |
| `PG_SSLMODE` | `disable` / `require` | `require` | TLS mode; set `disable` for local dev |
| `PG_BOUNCER_MODE` | `true` / `false` | `false` (prod); `true` (local dev) | Enables simple-query protocol; required when pool routes through PgBouncer transaction pooling |
| `MIGRATION_DATABASE_URL` | `postgres://...@localhost:5432/...` | — | **Required.** Direct Postgres DSN for migrations (bypasses PgBouncer — advisory locks are session-scoped). Must point directly at Postgres (port 5432), not PgBouncer. |
| `PG_MAX_CONNS` | `10` | `10` | Pool max connections |
| `PG_MIN_CONNS` | `0` | `0` | Pool min idle connections |
| `PG_SLOW_QUERY_THRESHOLD` | `200ms` | `200ms` | Log queries slower than this |
| `VALKEY_URL` | `rediss://localhost:6379` | — | Valkey / Redis connection string. **Must use `rediss://` scheme in `production` and `staging`** — plaintext URL causes startup failure in those environments. |
| `SNS_TOPIC_ARN` | `arn:aws:sns:...` | — | SNS topic for `iam-user-events` |
| `SQS_QUEUE_URL` | `https://sqs...` | — | SQS queue URL (empty = consumer idle at MVP) |
| `AWS_REGION` | `ap-south-1` | `ap-south-1` | AWS region |
| `AWS_ACCESS_KEY_ID` | `localstack` | — | AWS credentials (use IAM role in production) |
| `AWS_SECRET_ACCESS_KEY` | `localstack` | — | AWS credentials |
| `AWS_ENDPOINT_URL` | `http://localhost:4566` | — | LocalStack endpoint (leave unset in production) |
| `GLUE_REGISTRY_NAME` | `iam-user-profile-registry` | — | AWS Glue Schema Registry name; omit in dev (falls back to `NoopCodec`) |
| `GLUE_REGISTRY_ARN` | `arn:aws:glue:...` | — | Glue registry ARN for IAM policy scoping (required in production) |
| `S3_BUCKET` | `user-profile-signatures` | — | S3 bucket for signature images |
| `S3_PRESIGN_EXPIRY_SECONDS` | `300` | `300` | Presigned URL TTL |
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
| `OUTBOX_CLAIM_LEASE_DURATION` | `30s` | (platform default) | How long the outbox runner leases a batch before another runner can claim it |
| `PROCESSED_EVENTS_TTL_DAYS` | `7` | `7` | Days to retain processed SQS event IDs in `processed_events` before pruning |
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
| **Rate limiting** | `POST /users/batch` is rate-limited per caller (20 req/s, burst 5) — each unique `x-user-id` gets an independent in-process token bucket; idle buckets are evicted after 1 hour. Signature presign endpoint is rate-limited (10 req/window per user) via a Valkey fixed-window counter; fails open on cache error so a Valkey outage does not block uploads. All rate-limited endpoints return `X-RateLimit-*` headers on every response. |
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
- `lint-dockerfile` — Hadolint best-practice check
- `build-image` — Docker Buildx build cached to GHA + GHCR registry cache (fork-safe); `linux/amd64` only on PRs, `linux/amd64` + `linux/arm64` on push/manual runs
- `changelog-check` — fails the PR if `CHANGELOG.md` is not updated when files under `internal/`, `api/`, `deploy/`, or `cmd/` change
- `trivy` — CVE scan (CRITICAL/HIGH/UNKNOWN); SARIF uploaded to Security tab; CycloneDX SBOM artifact retained 90 days
- `smoke` — smoke tests against the cached image
- `pr-summary` — posts or updates a single Markdown status table on every PR push, including live coverage % (read from `validate-test`'s `pct` output)

**Push to `main`** — `push` job: builds and pushes a multi-platform image (`linux/amd64` + `linux/arm64`) to GHCR, signs it with Cosign keyless signing (Sigstore OIDC), and self-verifies the signature.

**Release** (`v*` tags): validate → build → docker (CVE scan + SBOM + Cosign sign+verify) → **deploy-gate** (Helm upgrade + rollout verify + 2-min error-rate check; auto-rollback via `helm rollback` on failure) → GitHub Release with semver tags, `checksums.txt`, CycloneDX SBOM, and SLSA provenance. Schema registry jobs (`schema-registry.yml`) register event schemas to AWS Glue via `schema-gov register` and commit `docs/schema-changelog.md`.

---

## Docker

### What the bundled `docker-compose.yml` starts

`docker-compose.yml` in this repo starts the **infrastructure dependencies only** — not the service itself. This is intentional: the service runs via `make run` or `go run` so you get fast rebuilds during development.

| Container | Image | Port | Purpose |
|-----------|-------|------|---------|
| `postgres` | `postgres:17-alpine` | `5432` | Primary store with RLS (direct connections for migrations) |
| `pgbouncer` | `edoburu/pgbouncer` | `5433` | Connection pooler (transaction mode) — app connects here |
| `redis` | `valkey/valkey:8-alpine` | `6379` | Cache (Valkey is Redis-compatible) |
| `localstack` | `localstack/localstack:4.4.0` | `4566` | S3, SNS, SQS (community edition; Glue and KMS require Pro licence) |

> **LocalStack community vs Pro:** the default `docker-compose.yml` uses the community image which supports S3, SNS, and SQS. Glue Schema Registry and KMS are Pro-only. When `GLUE_REGISTRY_NAME` is unset (the default for local dev), the service starts with `NoopCodec` — events publish as plain JSON without the Glue wire-format header. A `docker-compose.override.yml` is included for community-mode overrides and is automatically applied by `make docker-up`.

```bash
# Start all infrastructure containers (community LocalStack by default)
make docker-up        # equivalent to: docker compose up -d

# Stop and remove containers (data volumes preserved)
make docker-down

# Wipe volumes too (full reset)
docker compose down -v
```

The LocalStack init script (`scripts/init-localstack.sh`) automatically creates the `user-profile-signatures` S3 bucket, the `iam-user-events` SNS topic, and three fan-out SQS queues (`user-audit-q`, `user-authz-q`, `user-wf-q`) with DLQs and SNS filter subscriptions on first start. The Glue registry setup in the same script is best-effort — it is skipped gracefully when the Pro licence does not include Glue, so SNS/SQS are always created regardless.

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

  iam-localstack:
    image: localstack/localstack:3
    environment:
      SERVICES: s3
      AWS_DEFAULT_REGION: ap-south-1
    healthcheck:
      test: ["CMD", "awslocal", "s3", "ls"]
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
      AWS_ACCESS_KEY_ID:     localstack
      AWS_SECRET_ACCESS_KEY: localstack
      AWS_ENDPOINT_URL: http://iam-localstack:4566
      S3_BUCKET:        user-profile-signatures
      SNS_TOPIC_ARN:    arn:aws:sns:ap-south-1:000000000000:iam-user-events
      OTEL_EXPORTER_OTLP_INSECURE: "true"
    depends_on:
      iam-postgres:
        condition: service_healthy
      iam-valkey:
        condition: service_healthy
      iam-localstack:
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
  - path: ../iam-user-profile/docker-compose.yml   # starts postgres, redis, localstack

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
| LocalStack | `iam-localstack` | `4566` |

When calling from the **host machine** (e.g., `curl`, Go tests, your IDE):

| What you want to reach | Hostname | Port |
|------------------------|----------|------|
| `iam-user-profile` API | `localhost` | `8080` |
| PostgreSQL (direct — migrations only) | `localhost` | `5432` |
| PgBouncer (app connections) | `localhost` | `5433` |
| Valkey | `localhost` | `6379` |
| LocalStack | `localhost` | `4566` |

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

# AWS (LocalStack for local dev)
AWS_REGION=ap-south-1
AWS_ACCESS_KEY_ID=localstack
AWS_SECRET_ACCESS_KEY=localstack
AWS_ENDPOINT_URL=http://localhost:4566   # omit in production
S3_BUCKET=user-profile-signatures
```

Optional but required for event publishing:
```bash
SNS_TOPIC_ARN=arn:aws:sns:ap-south-1:000000000000:iam-user-events
```

If `SNS_TOPIC_ARN` is empty, the outbox runner is a no-op — events accumulate in `outbox_events` but are not published. This is intentional for local development when you don't need downstream consumers.

---

## Out of scope

This service does **not** handle:

| Concern | Where it lives |
|---------|---------------|
| Authentication, JWT issuance, MFA | Keycloak |
| Tenant, department, role management | Keycloak + Org & Membership service |
| Delegation grants (who can act for whom) | Org & Membership service |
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
