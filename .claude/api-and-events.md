# API Contract

**All routes under `/api/v1`** (breaking changes on `/api/v2`).

**Two route classes:**
- **Public routes** (`/api/v1/users/...`) — reached by browsers/services through Envoy gateway with JWT + identity headers.
- **Internal routes** (`/api/v1/internal/...`) — service-to-service calls on the mesh (mTLS + headers); gated by NetworkPolicy.

**Identity model:**
- Trusts `x-user-id`, `x-tenant-id`, `x-tenant-roles` headers (injected by gateway after JWT validation).
- No JWT parsing in this service.
- Identity always from headers; never from request body/path.

**Authorization per route:**
- **Public:** User can always read/write their own profile. Read another user's in-tenant profile is allowed. Write another user requires `tenant_admin`/`tenant_owner`.
- **Internal write endpoints:** Called with reserved system principal header `x-user-id: iam-system`. `GUCBridgeMiddleware` stores the string `"iam-system"` in `GUCSet.UserID` (used for RLS), while the typed `RequestContext.UserID` receives `uuid.Nil` (all zeros) because `uuid.Parse("iam-system")` fails silently.

**Hot endpoint:**
- `POST /api/v1/users/batch` — up to 200 UUIDs, returns ordered profile + availability. Uses POST (not GET) because URL would exceed practical safe limits (~7,400 chars). Served from Valkey cache. p99 SLO: 30 ms.

**Presign rate limit:** `POST /users/:id/signature` enforces a per-user fixed-window limit via a Valkey counter (key: `up:rl:presign:{tenant}:{user}`). Fails open on cache error — a Valkey outage does not block uploads.

**Key endpoints (18 total):**

| # | Method | Path | Purpose |
|---|--------|------|---------|
| 1 | `GET` | `/users/:id` | Full profile + availability (cache hit ~95%) |
| 2 | `POST` | `/users/batch` | **Hot path** — batch reads (max 200 ids) |
| 3 | `PATCH` | `/users/:id` | Update display fields + override flags |
| 4 | `GET` | `/users/:id/availability` | Availability/OOO detail |
| 5 | `PUT` | `/users/:id/availability` | Set OOO + delegate |
| 6 | `GET` | `/users/:id/llm-preferences` | LLM prefs |
| 7 | `PUT` | `/users/:id/llm-preferences` | Update LLM prefs |
| 8 | `GET` | `/users/:id/notification-preferences` | Notification prefs |
| 9 | `PUT` | `/users/:id/notification-preferences` | Replace full set |
| 10 | `POST` | `/users/:id/signature` | Request presigned S3 upload URL |
| 11 | `PUT` | `/users/:id/signature` | Confirm signature upload |
| 12 | `DELETE` | `/users/:id/signature` | Remove signature |
| 13 | `GET` | `/internal/users/:id/llm-context` | RAG & Generation Service personalised context |
| 14 | `GET` | `/internal/users/:id/signature` | Approver Service signature (presigned URL) |
| 15 | `POST` | `/internal/users` | Event Consumer — provision/JIT-create |
| 16 | `PATCH` | `/internal/users/:id` | Event Consumer — apply Keycloak-derived change |
| 17 | `DELETE` | `/internal/users/:id` | Event Consumer — soft-delete + PII scrub (GDPR) |
| 18 | `PUT` | `/internal/users/:id/availability` | Org & Membership — set OOO with delegation |

**Concurrency:** All mutable responses include `record_version` and `updated_at`. `PATCH`/`PUT` use optimistic locking via `record_version` (monotonic counter maintained by DB trigger). Version conflicts return `409`. Version is optional; omitting it is last-writer-wins.

# Caching

**Cache:** AWS ElastiCache Valkey via `go-redis/v9`.

**Key strategy:** Tenant-prefixed to prevent cross-tenant leakage.

| Key | Value | TTL | Invalidated by |
|-----|-------|-----|-----------------|
| `up:user:{tenant}:{user}` | Profile + availability projection | 300 s ± 30 s jitter | Local writes, inbound `user.updated` |
| `up:llmctx:{tenant}:{user}` | LLM context projection | 300 s | Local LLM pref/profile writes |
| `up:sig:{tenant}:{user}` | — (invalidation-only) | n/a | DEL on signature PUT/DELETE; never SET by current implementation |
| `up:llmprefs:{tenant}:{user}` | LLM preferences JSON | 300 s | Local LLM pref writes |
| `up:notif:{tenant}:{user}` | Notification prefs array | 300 s | Local notif pref writes |

**Batch read algorithm (endpoint 2):**
```
MGET all cache keys (single round-trip)
For misses: SELECT WHERE id = ANY(misses) (RLS scopes tenant)
Back-fill cache with jitter
Return hits + DB rows in request order
```

**Invalidation:** Best-effort DELETE after transaction commit; short TTL self-heals. Cache unavailability degrades latency, not availability.

# Events

**Publishing:**
- Single topic: `iam-user-events` (SNS).
- Transactional outbox — event written to `outbox_events` in **same transaction** as business row.
- Outbox runner polls every 500 ms, publishes with at-least-once delivery.
- Event ID is UUID v7 (idempotency key for consumers).

**Event types (dot-notation):**

| Type | Emitted when | Key consumers |
|------|--------------|----------------|
| `user.provisioned` | First-time user created (endpoint 15) | Audit |
| `user.updated` | Profile/preferences changed | Audit; AuthZ Enrichment (if email changed) |
| `user.availability.changed` | Availability/OOO set | Workflow Service (reassignment), AuthZ |
| `user.deleted` | Soft-delete + PII scrub (endpoint 17) | Audit, AuthZ, Workflow (safety-net) |

**Fan-out queues (local dev — `scripts/init-localstack.sh`):**

| Queue | DLQ | SNS filter (`EventType` MessageAttribute) |
|-------|-----|--------------------------|
| `user-audit-q` | `user-audit-q-dlq` | all event types (no filter) |
| `user-authz-q` | `user-authz-q-dlq` | `user.updated`, `user.availability.changed`, `user.deleted` |
| `user-wf-q` | `user-wf-q-dlq` | `user.availability.changed`, `user.deleted` |

In production each consuming service owns its queue; `init-localstack.sh` creates them so the full publish → fan-out pipeline works in local dev without running the consuming services.

**Consumption (at MVP):**
- **Primary provisioning path is HTTP** — Event Consumer calls endpoints 15/16 (not SQS subscription).
- **SQS consumer** is wired but empty subscription (forward-compatible for future events like `billing.events` locale/currency projections).
- Idempotency via `processed_events` table keyed on `(id, consumer)`.

# AsyncAPI Contract

**Spec:** `api/asyncapi.yaml` (AsyncAPI 3.0). Source of truth for channel binding, message schemas, and schema version metadata. CI gate: `asyncapi validate api/asyncapi.yaml` must pass on every PR.

**Envelope + data structure (CloudEvents-aligned field names as of platform-events v1.3.0):** Each SNS message body carries the platform `EventEnvelope` with fields `(id, type, source, specversion, dataschema, tenant_id, time, actor, data)`:
- `id` — RFC 4122 UUID v7, use as idempotency key in `processed_events(id, consumer)`
- `type` — dot-notation event type string (e.g. `user.provisioned`); also set as SNS `MessageAttribute` `EventType` for filter policies
- `time` — ISO 8601 UTC, when the event envelope was created (CloudEvents `time` field)
- `specversion` — always `"1"` (semantic version; CloudEvents `specversion` field; set by publisher unconditionally)
- `dataschema` — Glue schema version UUID; **absent in dev** (NoopCodec path, `GLUE_REGISTRY_NAME` unset; CloudEvents `dataschema` field)
- `actor` — UUID of the user/system that triggered the event; always present
- `data` — typed struct per event type (CloudEvents `data` field; see schemas below)
- `ip_address` / `user_agent` — available via platform-events `WithIPAddress`/`WithUserAgent`; **not set by this service** (GDPR)

# Glue Schema Registry Wire Format

**Registry:** `iam-events` (ap-south-1 in production, JSON data format). One schema per event type, named by dot-notation event type string (e.g. `user.provisioned`). Schema version 1 (initial). Local dev: `init-localstack.sh` also uses `iam-events` as the registry name, but Glue is only available in LocalStack Pro; the `NoopCodec` path is used when `GLUE_REGISTRY_NAME` is unset.

**Wire format (18-byte header prepended to JSON payload):**
```
byte 0     : 0x03  (header version)
byte 1     : 0x00  (no compression)
bytes 2-17 : schema version UUID (big-endian)
```

**Encoding flow (inside `pgcommon.RunInTx`, executed by `eventbus.Publisher.Enqueue`):**
```
json.Marshal(payload) → codec.Encode(ctx, eventType, rawJSON) → events.NewEnvelope(...) → insertEnvelope(ctx, tx, env)
```
`insertEnvelope` is a PgBouncer-safe private function in `eventbus/publisher.go`. It passes the envelope as `json.RawMessage` (not `[]byte`) to avoid pgx encoding it as bytea hex (`\x…`) in simple-protocol mode, which is invalid JSONB. The upstream `platform-events/outbox.Enqueue` has this bug and is not used.

**Codec selection at startup:**
- `GLUE_REGISTRY_NAME` set → `GlueCodec` (fetches latest schema version IDs from Glue at startup; fails fast if any lookup fails).
- `GLUE_REGISTRY_NAME` unset → `NoopCodec` (payload passes through unchanged; used in dev/test).

**Pod IAM role** must have on `GLUE_REGISTRY_ARN`:
- `glue:GetRegistry`, `glue:GetSchema`, `glue:GetSchemaVersion`, `glue:QuerySchemaVersionMetadata`
- Schema registration (`glue:CreateSchema`, `glue:RegisterSchemaVersion`) is CD pipeline only.

**Failure mode:** Schema version IDs are cached in memory after the first fetch. A cold-start failure (Glue unreachable) panics the process rather than silently dropping events. Alert on `outbox_dead_letters_total` for delivery failures after startup.

**Config vars:**
| Variable | Required in prod | Description |
|----------|------------------|-------------|
| `GLUE_REGISTRY_NAME` | Yes | Registry name (e.g. `iam-events`) |
| `GLUE_REGISTRY_ARN` | Yes | Full ARN for IAM policy scoping |
| `AWS_REGION` | Yes | `ap-south-1` for the Glue registry (prod and local dev) |
