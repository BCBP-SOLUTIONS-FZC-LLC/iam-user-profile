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
- `POST /api/v1/users:batch` — up to 200 UUIDs, returns ordered profile + availability. Uses POST (not GET) because URL would exceed practical safe limits (~7,400 chars). Served from Valkey cache. p99 SLO: 30 ms. Path uses `:batch` (colon action verb, LLD v10) — not `/users/batch`.

**Phone gating (LLD v10):** `phone` is only returned on cross-user reads when the caller is the target user (self), or holds `tenant_admin` / `tenant_owner`. All other callers see `phone` omitted from the response. Internal handlers (`/internal/users/...`) always include `phone`. Enforced via `canSeePhone(rc, targetID)` fed into the DTO mapper.

**Presign rate limit:** `POST /users/:id/signature` enforces a per-user fixed-window limit of 10 requests/minute via a Valkey counter (key: `up:rl:sig:{tenant}:{user}`). Fails open on cache error — a Valkey outage does not block uploads.

**Content-Type enforcement:** `RequireJSONContentType()` middleware runs on the `/api/v1` group. Any POST/PUT/PATCH with a non-empty body must declare `Content-Type: application/json` or the request is rejected with **415 `unsupported_media_type`** before the handler is invoked. GET/DELETE and empty-body requests bypass. Distinct from the 422 `invalid_content_type` returned by signature-body validation (LLD §17).

**Idempotency-Key (endpoint 15):** `POST /internal/users` accepts an optional `Idempotency-Key` header (max 128 chars). The first successful response is cached in Valkey for 24h; retries with the same key return the original response byte-for-byte without re-executing. Concurrent races are serialised via `SetNX` on `provision:lock:{key}`; the loser gets **409 `duplicate_request`** if the winner has not yet written the cached response, or the cached response otherwise.

**Key endpoints (18 total):**

| # | Method | Path | Purpose |
|---|--------|------|---------|
| 1 | `GET` | `/users/:id` | Full profile + availability (cache hit ~95%) |
| 2 | `POST` | `/users:batch` | **Hot path** — batch reads (max 200 ids); colon-verb path per LLD v10 |
| 3 | `PATCH` | `/users/:id` | Update display fields + override flags |
| 4 | `GET` | `/users/:id/availability` | Availability/OOO detail |
| 5 | `PUT` | `/users/:id/availability` | Set OOO + delegate |
| 6 | `GET` | `/users/:id/llm-preferences` | LLM prefs |
| 7 | `PUT` | `/users/:id/llm-preferences` | Update LLM prefs |
| 8 | `GET` | `/users/:id/notification-preferences` | Notification prefs — response is typed `NotifPrefsListResponse` |
| 9 | `PUT` | `/users/:id/notification-preferences` | Replace full set — empty `channels[]` per event type is **accepted as "muted"** (LLD §5.4(9), not 422) |
| 10 | `POST` | `/users/:id/signature` | Request presigned S3 upload URL |
| 11 | `PUT` | `/users/:id/signature` | Confirm signature upload |
| 12 | `DELETE` | `/users/:id/signature` | Remove signature (204 No Content) |
| 13 | `GET` | `/internal/users/:id/llm-context` | RAG & Generation Service personalised context — **never 404**: returns 200 with defaults if the user is missing/scrubbed (LLD contract) |
| 14 | `GET` | `/internal/users/:id/signature` | Approver Service signature (presigned URL) |
| 15 | `POST` | `/internal/users` | Event Consumer — provision/JIT-create. **Returns 200 OK** (LLD §8.8.15, not 201). Supports `Idempotency-Key`. |
| 16 | `PATCH` | `/internal/users/:id` | Event Consumer — apply Keycloak-derived change; accepts optional `event_time` (RFC 3339); recency guard compares against `last_idp_sync_at` and skips (no-op, 200) if the event is older. **Rejects `status="deleted"` with 422 `invalid_status_transition`** — deletion must use endpoint 17. |
| 17 | `DELETE` | `/internal/users/:id` | Event Consumer — soft-delete + PII scrub (GDPR). **Returns 200 OK** (LLD §8.8.17, not 204). Idempotent — repeated deletes for the same user id also return 200. |
| 18 | `PUT` | `/internal/users/:id/availability` | Delegation Service (`iam-delegation`) — set OOO with delegation |

**Error envelope shape (LLD §17):** Every 4xx/5xx response uses a hybrid `ErrorResponse` that carries both the LLD-mandated `gincommon.ErrorResponse` fields AND the legacy fields for client backwards compatibility:

```json
{
  "error":      "version_conflict",
  "status":     409,
  "trace_id":   "…",
  "request_id": "…",
  "code":       "version_conflict",
  "message":    "record_version mismatch",
  "details":    [ … ]
}
```

The `error` and `code` fields carry the same value; new clients should read `error`, older clients continue to read `code`. `details` is populated only for 422 validation failures.

**Concurrency:** All mutable responses include `record_version` and `updated_at`. `PATCH`/`PUT` use optimistic locking via `record_version` (monotonic counter maintained by DB trigger). Version conflicts return `409`. Version is optional; omitting it is last-writer-wins.

**LLD v10 payload renames & shape changes:**
- Signature confirm: request/response field `signature_image_hash` renamed to `sha256`.
- Signature presign response: `expires_in_seconds` renamed to `expires_in`.
- `PresignRequest.byte_size` is now **required** (used to bind `content-length-range` on the presigned PUT and passed through to `s3.ObjectStore.PresignPut`).
- `GET /internal/users/:id/signature` response now includes `user_id` and `updated_at` alongside the presigned URL.
- `GET /internal/users/:id/llm-context` response no longer includes `tenant_id` or `availability_status` (RAG & Generation Service only needs display + LLM prefs).

# Caching

**Cache:** AWS ElastiCache Valkey via `go-redis/v9`.

**Key strategy:** Tenant-prefixed to prevent cross-tenant leakage.

| Key | Value | TTL | Invalidated by |
|-----|-------|-----|-----------------|
| `up:user:{tenant}:{user}` | Profile + availability projection | 300 s ± 30 s jitter | Local writes, inbound `UserUpdated` |
| `up:llmctx:{tenant}:{user}` | LLM context projection | 300 s ± 30 s jitter | Local LLM pref/profile writes |
| `up:sig:{tenant}:{user}` | — (invalidation-only) | n/a | DEL on signature PUT/DELETE; never SET by current implementation |
| `up:llmprefs:{tenant}:{user}` | LLM preferences JSON | 300 s ± 30 s jitter | Local LLM pref writes |
| `up:notif:{tenant}:{user}` | Notification prefs array | 300 s ± 30 s jitter | Local notif pref writes |
| `up:rl:sig:{tenant}:{user}` | Presign rate-limit counter | 60 s (fixed window) | Auto-expiry |

Base TTL is set by `CACHE_TTL_SECONDS` (default 300); jitter is applied by `cacheTTL(CacheBaseTTL)` in `internal/core/service/helpers.go` on every Set to spread cache-storm risk after mass invalidations.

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
- Outbox runner polls every `OUTBOX_POLL_INTERVAL` (default 500 ms), publishes with at-least-once delivery.
- Event ID is UUID v7 (idempotency key for consumers).
- INSERT columns: `(id, event_type, payload, tenant_id, trace_id, created_at, scheduled_at)` — written by `platform-events/pkg/outbox.Enqueue`, called directly from `eventbus/publisher.go`'s `Publisher.Enqueue`. (There is no local `insertEnvelope` wrapper any more — platform-events v1.3.1 fixed `Enqueue`'s own JSONB/PgBouncer encoding bug upstream, so the local workaround this doc used to describe was removed; see the Glue Schema Registry section below for the version history.)

**Event types (PascalCase — matching the HLD's Event Catalog §9.4 and every sibling IAM service; migrated from dot-notation while this service was still undeployed, LLD rev 0.46):**

| Type | Emitted when | Key consumers |
|------|--------------|----------------|
| `UserProvisioned` | First-time user created (endpoint 15) | Audit |
| `UserUpdated` | Profile/preferences changed | Audit; AuthZ Enrichment (if email changed) |
| `UserStatusChanged` | Status field transitions (co-emitted with `UserUpdated`) | Delegation Service (`delegation-cascade-q`) |
| `UserAvailabilityChanged` | Availability/OOO set | Workflow Service (reassignment), AuthZ |
| `UserDeleted` | Soft-delete + PII scrub (endpoint 17) | Audit, AuthZ, Workflow (safety-net) |

**Fan-out queues (local dev — `scripts/init-floci.sh`):**

| Queue | DLQ | SNS filter (`EventType` MessageAttribute) |
|-------|-----|--------------------------|
| `user-audit-q` | `user-audit-q-dlq` | all event types (no filter) |
| `user-authz-q` | `user-authz-q-dlq` | `UserUpdated`, `UserAvailabilityChanged`, `UserDeleted` |
| `user-wf-q` | `user-wf-q-dlq` | `UserAvailabilityChanged`, `UserDeleted` |
| `delegation-cascade-q` | `delegation-cascade-q-dlq` | `UserStatusChanged` |

In production each consuming service owns its queue; `init-floci.sh` creates them so the full publish → fan-out pipeline works in local dev without running the consuming services.

**Consuming:**
- **Primary provisioning path is HTTP, not SQS** — Event Consumer calls endpoints 15/16 directly (LLD §7.1).
- **One live SQS subscription:** `TenantOffboarded` on `iam.tenant.events` (produced by the Realm Provisioner), received on `tenant-lifecycle-user-profile-q` (DLQ `-dlq`), dispatched to `ProvisioningService.ScrubTenant` by `internal/adapter/inbound/consumer/user_event_consumer.go`. Drives the tenant-wide GDPR PII scrub (LLD §8.7a) — every not-already-deleted `users` row for the tenant is scrubbed in the same terminal state as a per-user delete, by replaying the per-user `SoftDelete` — so it emits one `UserDeleted` per scrubbed user plus one `UserAvailabilityChanged` per still-live delegator the J1 sweep clears (≤ 2N events for an N-user tenant; downstream queues must size for the burst). All other event types on that consumer are a no-op. This is the service's only inbound event; a future `billing.events` locale/currency projection would add a second queue (`billing-user-profile-q`) the same way.
- Idempotency via `processed_events` table keyed on `(id, consumer)` — `consumer` is `domain.ProcessedEventsConsumer` (`internal/core/domain/events.go`), a typed string enum; the sole value today is `domain.ConsumerTenantLifecycle = "user_event_consumer"`. `port.ProcessedEventsStore{IsProcessed, MarkProcessed}` (`internal/core/port/processed_events.go`) is the multi-consumer-shaped dedup port — the column/key design already supports more than one consumer sharing the table, even though only one is wired today. Non-`TenantOffboarded` deliveries are acked (not error-retried) via `internal/adapter/inbound/consumer/dedup.go`'s `ackUnknown`, which marks processed unconditionally (no pre-check — there's no business logic to duplicate) and increments `iam_unknown_event_acknowledged_total{consumer, event_type}`.

# AsyncAPI Contract

**Spec:** `api/asyncapi.yaml` (AsyncAPI 3.0). Source of truth for channel binding, message schemas, and schema version metadata. CI gate: `asyncapi validate api/asyncapi.yaml` must pass on every PR. Every message/operation carries a `components.tags` entry — `published` (the four outbound `user.*` events) or `consumed` (`TenantOffboarded`, above) — so the direction is explicit rather than inferred; the `GET /asyncapi` viewer renders the two as separate sections. The spec is compiled into the binary via `//go:embed` (`api/embed.go`), not read from disk at runtime — the Dockerfile's distroless final stage never copies the source tree into the image, so a disk read would 404/500 in the deployed pod (this bit the service until it was fixed; see `internal/adapter/inbound/http/asyncapi.go`).

**Envelope + data structure (CloudEvents-aligned field names as of platform-events v1.3.0):** Each SNS message body carries the platform `EventEnvelope` with fields `(id, type, source, specversion, dataschema, tenant_id, subject, time, actor, trace_id, correlation_id, ip_address, user_agent, data)`:
- `id` — RFC 4122 UUID v7, use as idempotency key in `processed_events(id, consumer)`
- `type` — PascalCase event type string (e.g. `UserProvisioned`); also set as SNS `MessageAttribute` `EventType` for filter policies — same string, no translation
- `time` — ISO 8601 UTC, when the event envelope was created (CloudEvents `time` field)
- `specversion` — always `"1"` (semantic version; CloudEvents `specversion` field; set by publisher unconditionally)
- `dataschema` — Glue schema version UUID; **present in local dev too** now that `.env-example` defaults `GLUE_REGISTRY_NAME=iam-events` (floci provisions Glue for free via `scripts/init-floci.sh`); absent only on the `NoopCodec` path when `GLUE_REGISTRY_NAME` is left blank (CloudEvents `dataschema` field)
- `tenant_id` — RFC 4122 UUID; always present
- `subject` — the entity the event is about (usually the target `user_id`); set via `events.WithSubject`
- `actor` — UUID of the user/system that triggered the event; always present
- `trace_id` / `correlation_id` — OTel trace ID + span ID captured at enqueue time; empty when there is no active span (background workers, tests)
- `data` — typed struct per event type (CloudEvents `data` field; see schemas below)
- `ip_address` / `user_agent` — populated only for user-initiated events; empty for `iam-system` calls and background workers (LLD §7.3 rule)

# Glue Schema Registry Wire Format

**Registry:** `iam-events` (ap-south-1 in production, JSON data format). One schema per event type. **Schema names in the registry are PascalCase** — `UserProvisioned`, `UserUpdated`, `UserAvailabilityChanged`, `UserDeleted` — used verbatim as the domain event type constant, with no translation layer (`domain.GlueSchemaName` was removed; LLD rev 0.46). The source JSON schema filenames under `internal/eventschema/` remain snake_case (`user_provisioned.json`, etc.) and are the input to `schema-gov extract`/`register` — file naming is an independent convention from the wire-level event type. Schema version 1 (initial). Local dev: `scripts/init-floci.sh` also registers under `iam-events` — floci (unlike LocalStack Community, which gated Glue behind Pro) includes Glue Schema Registry in its free tier, so the real `GlueCodec` wire format runs locally by default; the `NoopCodec` path is used only when `GLUE_REGISTRY_NAME` is explicitly left blank.

**Wire format (18-byte header prepended to JSON payload):**
```
byte 0     : 0x03  (header version)
byte 1     : 0x00  (no compression)
bytes 2-17 : schema version UUID (big-endian)
```

**Encoding flow — validation at enqueue time, wire-format encoding at publish time:**
```
json.Marshal(payload) → enqueueCodec.Encode(ctx, eventType, rawJSON) [validates, discards the encoded bytes — inner is always NoopCodec] → events.NewEnvelope(...) → outbox.Enqueue(ctx, tx, env)   [eventbus.Publisher.Enqueue]
                                                                                                        ↓
                                                                                          outbox.Runner polls outbox_events
                                                                                                        ↓
                                                       events.WithCodec(snsCodec) → snsCodec.Encode(ctx, eventType, plainJSON) → SNS Publish   [platform-events SNS publisher]
```
`Publisher.Enqueue` (`internal/adapter/outbound/eventbus/publisher.go`) takes a plain `events.Codec` — there is no separate `Validator` interface. It calls `codec.Encode` purely to run schema validation and throws away the returned bytes (`_, _, err := p.codec.Encode(ctx, event.Type, raw)`); the *original* unencoded payload is what gets marshaled into the envelope. This only stays correct because the codec `Publisher` is constructed with is always the enqueue-time `ValidatingCodec` (→ `NoopCodec`), never the real `GlueCodec` — see below.
`outbox.Enqueue` (called directly — no local wrapper) takes the envelope's payload as `events.Envelope[json.RawMessage]`, so pgx never has a `[]byte` to mis-encode as bytea hex (`\x…`) under PgBouncer simple-protocol mode. This was a real bug upstream in `platform-events/pkg/outbox` before v1.3.1; this service used to work around it with a local `insertEnvelope` function, but that workaround was removed once the fix landed upstream — `outbox.Enqueue` is called as-is today. Because encoding now happens at SNS-publish time (platform-events v1.4.0's `events.WithCodec` hook), `outbox_events.payload` always contains plain, schema-validated JSON — never a Glue-encoded binary header — regardless of whether `GLUE_REGISTRY_NAME` is set.

**Codec selection at startup (`cmd/server/main.go` + `wiring.go`):** two independent `events.Codec` values are built, never to be swapped:
- `enqueueCodec := eventbus.NewValidatingCodec(events.NoopCodec{})` — schema-validation-only, passed to `eventbus.New("iam-user-profile", enqueueCodec)` for the outbox `Publisher`. Always the same regardless of `GLUE_REGISTRY_NAME`.
- `snsCodec := buildGlueCodec(ctx, glueClient, os.Getenv("GLUE_REGISTRY_NAME"), schemaNames)` — `GLUE_REGISTRY_NAME` set → real `GlueCodec` (resolves each schema's version ID once at startup **by definition** — `glue:GetSchemaByDefinition` with the embedded `eventschema.ByEventType` file in `schema-gov register`'s exact compact form, requiring `AVAILABLE`; fails fast if any definition isn't registered; fixed for the process lifetime — no refresher, never "latest"); unset → `events.NoopCodec{}` (payload passes through unchanged, empty schema ID). Passed to `buildSNSPublisher(snsCodec, log)` → `events.NewSNSPublisher(..., events.WithCodec(snsCodec))` — used only at SNS-publish time.
- Enqueue-time validation is independent of the Glue choice: `enqueueCodec` always validates the plain-JSON payload against its JSON Schema (`eventschema.ByEventType`) before the outbox INSERT, whether or not a Glue codec is configured for the SNS side.

**Pod IAM role** must have on `GLUE_REGISTRY_ARN`:
- `glue:GetRegistry`, `glue:GetSchema`, `glue:GetSchemaVersion`, `glue:GetSchemaByDefinition` (the startup lookup), `glue:QuerySchemaVersionMetadata`
- Schema registration (`glue:CreateSchema`, `glue:RegisterSchemaVersion`) is CD pipeline only.

**Failure mode:** Schema version IDs are cached in memory after the first fetch. A cold-start failure (Glue unreachable) panics the process rather than silently dropping events. Alert on `outbox_dead_letters_total` for delivery failures after startup.

**Resolved — Glue encoding now happens at SNS-publish time, not at outbox-enqueue time:** Prior to platform-events v1.4.0, `Publisher.Enqueue` called `codec.Encode` directly, producing `[18-byte header][JSON bytes]` that flowed into the envelope's `Data` field and broke `json.Marshal` when writing to the JSONB `outbox_events.payload` column under PgBouncer simple-protocol mode. `main.go` used to guard against this by panicking at startup if `GLUE_REGISTRY_NAME` was set alongside `PG_BOUNCER_MODE=true` (the default in Helm), forcing production onto `NoopCodec`. This refactor moves wire-format encoding to the SNS publisher via platform-events v1.4.0's `events.WithCodec` hook: `GlueCodec`/`NoopCodec` (`internal/adapter/outbound/eventbus/codec.go`) implement platform-events' own `events.Codec` interface directly — there is no local `Codec` interface anywhere in this repo (not in `core/port`, not elsewhere). The transactional outbox now always stores plain JSON (validated by `eventbus.ValidatingCodec`, `internal/adapter/outbound/eventbus/validating_codec.go` — type-aliased as `SchemaValidator` for the pre-existing name; `validator.go` and its standalone `Validator` interface were removed), and Glue encoding is applied transiently by the SNS publisher immediately before publish — never touching Postgres. `GLUE_REGISTRY_NAME` and `PG_BOUNCER_MODE=true` are now fully compatible; the startup panic has been removed.

**Config vars:**
| Variable | Required in prod | Description |
|----------|------------------|-------------|
| `GLUE_REGISTRY_NAME` | Safe to set in any environment, including with `PG_BOUNCER_MODE=true` — encoding happens at SNS-publish time, never touching the JSONB outbox. See `.env-example` | Registry name (e.g. `iam-events`) |
| `GLUE_REGISTRY_ARN` | Yes (for IAM scoping even when name is empty in prod-with-outbox-on-JSONB) | Full ARN — used by `schema-gov register` CD jobs |
| `AWS_REGION` | Yes | `ap-south-1` for the Glue registry (prod and local dev) |
