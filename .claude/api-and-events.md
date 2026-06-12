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
- **Internal write endpoints:** Called with reserved system principal (`iam-system`, UUID `…00a1`) so the GUC bridge builds `GUCSet{UserID: system, TenantID: target}`.

**Hot endpoint:**
- `POST /api/v1/users:batch` — up to 200 UUIDs, returns ordered profile + availability. Uses POST (not GET) because URL would exceed practical safe limits (~7,400 chars). Served from Valkey cache. p99 SLO: 30 ms.

**Key endpoints (18 total):**

| # | Method | Path | Purpose |
|---|--------|------|---------|
| 1 | `GET` | `/users/:id` | Full profile + availability (cache hit ~95%) |
| 2 | `POST` | `/users:batch` | **Hot path** — batch reads (max 200 ids) |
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
| 14 | `GET` | `/internal/users/:id/signature` | Tender Service signature (presigned URL) |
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
| `up:user:{tenant}:{user}` | Profile + availability projection | 300 s ± 30 s jitter | Local writes, inbound `UserUpdated` |
| `up:llmctx:{tenant}:{user}` | LLM context projection | 300 s | Local LLM pref/profile writes |
| `up:sig:{tenant}:{user}` | Signature {object_key, hash} | 600 s | Signature PUT/DELETE |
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
- Single topic: `iam.user.events` (SNS).
- Transactional outbox — event written to `outbox_events` in **same transaction** as business row.
- Outbox runner polls every 500 ms, publishes with at-least-once delivery.
- Event ID is UUID v7 (idempotency key for consumers).

**Event types (PascalCase):**

| Type | Emitted when | Key consumers |
|------|--------------|----------------|
| `UserProvisioned` | First-time user created (endpoint 15) | Audit |
| `UserUpdated` | Profile/preferences changed | Audit; AuthZ Enrichment (if email changed) |
| `UserAvailabilityChanged` | Availability/OOO set | Workflow Service (reassignment), AuthZ |
| `UserDeleted` | Soft-delete + PII scrub (endpoint 17) | Audit, AuthZ, Workflow (safety-net) |

**Consumption (at MVP):**
- **Primary provisioning path is HTTP** — Event Consumer calls endpoints 15/16 (not SQS subscription).
- **SQS consumer** is wired but empty subscription (forward-compatible for future events like `billing.events` locale/currency projections).
- Idempotency via `processed_events` table keyed on `(event_id, consumer)`.
