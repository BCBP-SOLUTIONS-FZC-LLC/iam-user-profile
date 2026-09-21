# CLAUDE.md

This file provides guidance to Claude Code when working with the **User Profile Service** (`iam-user-profile`), a Go microservice in the IAM subsystem.

## What This Repo Is

`iam-user-profile` is a **private Go service** (module: `github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile`, Go 1.26.6+) that owns the application-side user record — everything about a user that Keycloak does not own. It is designed to run as a containerized microservice (3–10 replicas, HPA on CPU/memory utilization with RPS as an optional third metric) but has not yet been deployed to any live environment (`v0.1.0` is the only Git tag pushed so far — see `VERSIONING.md`).

**Key responsibilities:**
- Display identity (name, job title, credentials, timezone, locale)
- Signature reference (S3 object key for approver signatures)
- Availability & OOO status with optional delegate pointer
- LLM preferences (model, writing tone, templates, context documents)
- Notification preferences (channel + urgency per event type)

**Does NOT own:** credentials, JWT issuance, MFA, tenant/department/roles (Keycloak), delegation grants (Delegation Service — `iam-delegation`), audit logs.

**Source of truth for:** `signature_key` (bare S3 object key used by Approver workflow); `GET /users/:id/llm-context` (consumed by RAG & Generation Service for personalized system prompts).

## Common Commands

```bash
make setup           # Copy .env-example → .env (run once before anything else)
make tidy            # go mod tidy
make fmt             # go fmt ./...
make fmt-check       # Verify gofmt formatting without modifying files (mirrors CI)
make vet             # go vet ./...
make lint            # golangci-lint (via go tool golangci-lint)
make mod-verify      # go mod verify (check module download integrity)
make vuln-check      # govulncheck ./internal/... ./pkg/...
make test            # All tests (unit + postgres + integration, requires Docker)
make test-ci         # Unit + postgres + integration with -race + coverage (used in CI)
make test-unit       # Unit tests only (no Docker required)
make test-postgres   # Postgres + RLS integration tests (via testcontainers)
make test-e2e        # End-to-end tests
make race            # All tests with -race flag
make run             # Run server locally (sources .env, kills port 8080 first)
make build           # Compile to bin/iam-user-profile
make cover           # Coverage HTML report (measures ./internal/... ./pkg/...)
make cover-func      # Coverage summary by function (terminal)
make ci              # tidy + vet + lint + test-ci + build (full CI pipeline)
make swag            # Generate Swagger docs from handler annotations → docs/swagger/
make schema-verify   # Pre-deploy check: verifies Glue registry schema names/versions match api/asyncapi.yaml (via schema-gov)
make godoc           # Serve package docs locally via pkgsite (http://localhost:8080)
make docker-up       # Start PostgreSQL + PgBouncer + Valkey + floci (SNS/SQS/Glue, Docker required)
make docker-down     # Stop containers
make clean           # Remove bin/ artefacts and coverage files
```

To run a single test:
```bash
go test ./test/unit/user_service/... -run TestUserUpdate -v
go test ./test/postgres/... -run TestRLSPolicyEnforcement -v
```

**Coverage note:** tests live under `test/` (separate package tree). Always use `-coverpkg=./internal/...,./pkg/...` when measuring; `make cover` handles this correctly.

**Testcontainers note:** Postgres and Valkey integration tests spin up real containers via `testcontainers-go`. Docker must be running. Pass `-short` to skip integration tests without Docker.

**Tool directive note:** `golangci-lint` and `swag` are declared as `tool` entries in `go.mod` and invoked via `go tool <name>`. They do not need to be installed separately.

## Architecture

Clean Architecture — dependencies point inward; outer layers never import inner layers.

```
iam-user-profile/
├── api/
│   ├── asyncapi.yaml                  # AsyncAPI 3.0 spec — iam-user-events SNS channel + Glue schemas, plus the one inbound TenantOffboarded subscription; every message/operation tagged `published` or `consumed`
│   └── embed.go                       # `//go:embed asyncapi.yaml` → AsyncAPISpec []byte — GET /asyncapi(.yaml) serve this, not a disk read (the distroless final image never has the source tree)
├── cmd/
│   ├── server/
│   │   ├── main.go                    # composition root — bootstrap, pool/AWS/repo setup, route registration, graceful shutdown
│   │   ├── wiring.go                  # codec/publisher construction helpers factored out of main.go: buildGlueCodec (SNS-publish-time codec), buildSNSPublisher, noopPublisher
│   │   └── swagger_info.go            # swaggo metadata (@title, @version, security definitions)
│   └── reconciler/                    # signature-erasure reconciler (K8s CronJob entry point; LLD v10)
│       └── main.go                    # scans users.signature_erasure_pending, deletes S3 versions, clears flag
├── internal/
│   ├── core/
│   │   ├── domain/                    # entities, value objects, domain errors (no external deps)
│   │   │   ├── user.go                # User, UserStatus, UserID, TenantID
│   │   │   ├── availability.go        # Availability, AvailabilityStatus
│   │   │   ├── llm_preferences.go     # LLMPreferences
│   │   │   ├── notification_prefs.go  # NotificationPreference, UrgencyThreshold
│   │   │   ├── llm_context.go         # LLMContext (composed read model)
│   │   │   ├── events.go              # DomainEvent payload types
│   │   │   └── errors.go              # ErrUserNotFound, ErrConflict, DomainError, NewError
│   │   ├── port/                      # interfaces required by the core
│   │   │   ├── user_repository.go     # incl. LLD v10: TouchLastIdpSync, ListSignatureErasurePending, ClearSignatureErasurePending, CountSignatureErasurePending, CountSignatureErasurePendingStale, PendingErasure type
│   │   │   ├── availability_repository.go # incl. LLD v10: ClearInboundDelegates
│   │   │   ├── preferences_repository.go
│   │   │   ├── cache.go               # Valkey interface
│   │   │   ├── object_store.go        # S3 signature put/presign
│   │   │   ├── event_publisher.go
│   │   │   ├── event_publisher_context.go
│   │   │   ├── processed_events.go    # ProcessedEventsStore{IsProcessed, MarkProcessed} — consumer dedup ledger (IDEMP-2/PE-1); replaced idempotency.go
│   │   │   ├── tx_runner.go           # TxRunner — runs fn inside a DB transaction, binds RLS GUC + tx-bound EventPublisher into ctx; also owns WithTx/TxFromContext (the pgx.Tx context accessor) so eventbus.Publisher can read the active tx without importing the postgres adapter package — go-arch-lint forbids one adapters_outbound member depending on another; postgres.WithTx/TxFromContext are thin re-exports for existing call sites
│   │   │   └── logger.go              # Logger{Debug,Info,Warn,Error(msg, fields)} — matches platform-gincommon's own Logger shape, satisfied directly by the gincommon-backed logger built in main.go; eventbus and consumer packages now take this type directly instead of each declaring their own duplicate local Logger interface
│   │   └── service/                   # use cases
│   │       ├── user_service.go
│   │       ├── availability_service.go    # SetAvailability, SweepExpiredOOO, ActivatePendingOOO (deferred-OOO flip when ooo_from arrives), ClearDelegatePointer (Gap 3B / Gap 7)
│   │       ├── preferences_service.go
│   │       ├── llm_context_service.go
│   │       ├── provisioning_service.go
│   │       ├── signature_erasure_service.go # LLD v10: scans pending flags, deletes S3 versions, clears flag (used by cmd/reconciler)
│   │       ├── validator.go           # ValidateDisplayName, ValidatePhone, ValidateTone, etc.
│   │       ├── helpers.go
│   │       └── logging.go
│   ├── eventschema/                   # JSON Schemas (draft-07), one per api/asyncapi.yaml message (published + consumed) — derived via `schema-gov extract`, CI-enforced (`schema-gov extract --check`, validate-test.yml)
│   │   ├── schemas.go                 # embeds the four *published*-event JSON files below + ByEventType map (event type → schema bytes); consumed by eventbus.ValidatingCodec. tenant_offboarded.json is NOT embedded here — it's a schema-gov governance artifact for the one *consumed* message (TenantOffboarded); this service never validates its own inbound payload against it
│   │   ├── user_provisioned.json
│   │   ├── user_updated.json
│   │   ├── user_availability_changed.json
│   │   ├── user_deleted.json
│   │   └── tenant_offboarded.json     # consumed-message schema, present for schema-gov parity only — not go:embed'd. Kept structurally in sync with iam-realm-provisioner's own TenantOffboardedPayload (the real owner) so `schema-gov register`'s next run treats it as an unchanged no-op against the shared `iam-events` Glue registry, not a competing definition — see api/asyncapi.yaml's TenantOffboardedPayload description for the additionalProperties:true rationale (schema-gov's Pass 5 open-schema guard forbids `false` platform-wide; iam-realm-provisioner's own asyncapi.yaml has drifted to `false`, which is their bug, not matched here)
│   ├── glueformat/                    # AWS Glue Schema Registry wire-format header (prepend/strip) — shared by eventbus.GlueCodec (encode) and consumer's DecodeCodec (decode) so adapters_inbound never imports adapters_outbound (go-arch-lint)
│   │   └── glueformat.go
│   └── adapter/
│       ├── inbound/
│       │   ├── http/                  # Gin handlers, DTOs, middleware
│       │   │   ├── user_handler.go
│       │   │   ├── availability_handler.go
│       │   │   ├── preferences_handler.go
│       │   │   ├── llm_context_handler.go
│       │   │   ├── signature_handler.go
│       │   │   ├── internal_handler.go    # /internal/users routes (provision, patch, delete, OOO)
│       │   │   ├── router.go              # SetupRouter — registers every route (public, internal, health, swagger, asyncapi)
│       │   │   ├── asyncapi.go            # GET /asyncapi (rendered HTML, split into Published/Consumed sections) + GET /asyncapi.yaml (raw spec) — both serve api/embed.go's AsyncAPISpec []byte, not a disk read; parsed once via sync.Once
│       │   │   ├── swagger_initializer.go # /swagger/*any handler + swaggo entrypoint
│       │   │   ├── swagger_theme.go       # custom Swagger UI CSS
│       │   │   ├── enums.go               # HTTP-layer enum registrations for swaggo
│       │   │   ├── middleware.go          # GUCBridgeMiddleware, handleError, domainErrorStatus
│       │   │   ├── dto.go                 # ErrorResponse, ValidationError, request/response DTOs
│       │   │   ├── errors.go              # mustRC, unwrapDomainError
│       │   │   ├── validation.go          # respondValidationErrors, checkRateLimit, checkPresignRateLimit
│       │   │   ├── asyncapi_test.go       # AsyncAPI handler tests
│       │   │   └── ratelimit_test.go      # presign rate-limit tests (white-box, package http)
│       │   └── consumer/              # SQS consumers — TenantOffboarded -> ScrubTenant (GAP-02); DelegationEnded -> ClearDelegatePointer (Gap 7 Option C); other event types acked via dedup.go's ackUnknown
│       │       ├── user_event_consumer.go      # UserEventConsumer{Handle} — dispatches by envelope type; New() wires the platform-events SQS consumer from eventcfg.SQSConfigEnv
│       │       ├── delegation_event_consumer.go # DelegationEventConsumer{avail, dedup, tx, log} — handles DelegationEnded from iam.delegation.events via delegation-events-user-profile-q; self-heals stale delegate_id when iam-delegation ends a delegation and the fire-and-forget HTTP clear fails (Gap 7 Option C)
│       │       ├── delegation_event_consumer_test.go # unit tests for DelegationEventConsumer
│       │       ├── guc.go             # GUC helpers shared across consumer package
│       │       └── dedup.go           # skipDuplicate/ackUnknown/markProcessedInTx — shared processed_events dedup helpers used by every consumer handler
│       └── outbound/
│           ├── eventbus/              # event publishing: validate → outbox.Enqueue; wire-format (Glue) encoding happens later, at SNS-publish time
│           │   ├── codec.go           # GlueCodec (18-byte header), NoopCodec — both implement platform-events' events.Codec directly, used via events.WithCodec at SNS-publish time
│           │   ├── validating_codec.go # ValidatingCodec (aka SchemaValidator) — validates payload against JSON Schema before it is enqueued, then delegates to inner (always NoopCodec at enqueue time); fail-closed on an unregistered event type
│           │   └── publisher.go       # Publisher (implements port.EventPublisher) — takes an events.Codec (the enqueue-time ValidatingCodec), not a bespoke Validator interface
│           ├── postgres/              # repository impls + migrations/
│           │   ├── user_repository.go
│           │   ├── availability_repository.go
│           │   ├── preferences_repository.go
│           │   ├── processed_events_repository.go # ProcessedEventsStore impl (SQS consumer dedup) — IsProcessed/MarkProcessed/MarkProcessedInTx only; periodic cleanup is MaintenanceSweeper's job, not this repository's
│           │   ├── outbox_publisher.go    # legacy EventPublisher impl (kept; superseded by eventbus/)
│           │   ├── db.go                  # DSNFromEnv, MigrationDSNFromEnv, SystemDSNFromEnv, TxRunner (implements port.TxRunner), withPool
│           │   ├── logger_adapter.go      # adapts Logger to pgmigrate.Runner's logging interface
│           │   ├── maintenance.go         # MaintenanceSweeper (housekeeping DELETEs + CountProvisionalStale for compliance gauge)
│           │   ├── migrate.go
│           │   └── migrations/            # 000001_schema.up.sql/.down.sql (consolidated base) + 000002_ooo_activation_sweep_index (forward-OOO-activation partial index)
│           ├── valkey/                # cache impl (go-redis/v9)
│           │   └── cache.go
│           ├── s3/                    # signature object store (aws-sdk-go-v2)
│           │   └── object_store.go
│           └── metrics/               # custom Prometheus counters/histograms (Enterprise Platform Observability Standard, adopted 2026-09-12)
│               └── business.go        # all service metrics named iam_user_profile_* (Tier 3); iam_rls_violations_total kept as Tier 2; environment const label on all metrics
├── pkg/
│   └── requestctx/
│       └── context.go                 # typed RequestContext{UserID, TenantID, Roles, ClientIP, UserAgent}, IsAdmin()
├── docs/
│   ├── swagger/                       # generated by `make swag` — checked in to repo
│   │   ├── docs.go
│   │   ├── swagger.json
│   │   └── swagger.yaml
│   ├── architecture/
│   │   ├── README.md                  # index of mermaid diagrams
│   │   └── mermaid/                   # .mmd source files (layer model, flows, etc.)
│   ├── lld/
│   │   └── iam-lld-user-profile.md    # Low-Level Design — the runtime contract in full, with a disciplined as-built-reconciliation revision log
│   └── runbook-schema-registry.md     # operator runbook for Glue registry drift, rollback, IAM (LLD v10)
├── scripts/                           # local dev + build tooling (NO governance logic)
│   ├── init-db.sql                    # local dev DB setup (roles, extensions)
│   ├── init-floci.sh                  # floci S3 bucket + SNS/SQS/Glue bootstrap
│   ├── patch-swagger-extensions.py    # post-processes docs/swagger during `make swag`
│   ├── validate-metrics.sh            # CI enforcement: verifies all custom metric names match iam_user_profile_* naming standard (`make metrics-check`)
│   └── merge_coverage.py              # merges per-suite coverage profiles for the CI gate
├── deploy/
│   ├── helm/                          # Helm chart + values.yaml
│   │   └── templates/
│   │       ├── httproute.yaml         # Gateway API HTTPRoute (ingress.type: HTTPRoute — Envoy Gateway)
│   │       ├── securitypolicy.yaml    # Envoy Gateway SecurityPolicy (CORS + gateway-level rate limit)
│   │       └── signature-erasure-cronjob.yaml # K8s CronJob for cmd/reconciler (every 5 min; LLD v10)
│   └── iam/                           # reference IAM policy — v1.1 SIDs (s3:ListBucketVersions, s3:DeleteObjectVersion) required by the reconciler
├── test/
│   ├── unit/                          # fast unit tests (mocks, no Docker)
│   ├── postgres/                      # RLS + DB integration (testcontainers)
│   ├── integration/                   # cross-layer tests
│   ├── e2e/                           # end-to-end
│   └── fixtures/                      # shared test helpers (floci.go, floci_snssqs.go — replaced localstack equivalents)
├── Dockerfile  docker-compose.yml  Makefile  go.mod  .golangci.yml
├── ARCHITECTURE.md                    # detailed architecture documentation (~900 lines)
├── README.md                          # onboarding + quick-start (~1300 lines)
├── VERSIONING.md                      # SemVer policy, runtime-contract scope, release process, compatibility matrix
├── CHANGELOG.md                       # per-version history (Keep a Changelog format)
└── CONTRIBUTING.md                    # dev setup, extension guides, testing/lint requirements, deployment
```

### Shared library dependencies

```go
require (
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon  v1.3.0
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events     v1.4.0
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon   v1.3.0
)
```

- `platform-gincommon` — HTTP middleware, logging (Zap), tracing (OTel OTLP)
- `platform-pgcommon` — PostgreSQL pool (`pgx/v5`), RLS GUC injection, migrations, error helpers
- `platform-events` — transactional outbox, SNS publisher, SQS consumer (TenantOffboarded dispatched to ScrubTenant; other event types no-op)

**Not a dependency:** `iam-keycloakclient` (User Profile never calls Keycloak Admin API).

### Dependency rules (enforced in CI via `go-arch-lint`)

- `core/domain` imports nothing outside itself
- `core/port` imports only `core/domain`
- `core/service` imports only `core/domain`, `core/port`, and `pkg/requestctx`
- `adapter/*` implements `core/port`; nothing in `core/` imports `adapter/`
- Finer-grained, within `adapter/`: `adapters_inbound` (`inbound/http`, `inbound/consumer`) and `adapters_outbound` (`outbound/postgres`, `outbound/valkey`, `outbound/eventbus`, `outbound/s3`) may never depend on each other — each adapter reaches shared logic only through `core/port` or a small no-internal-deps leaf package (`eventschema`, `apispec` — the `api/` embed — `glueformat`), never through another adapter's package directly. See `.go-arch-lint.yml`.

## Key Files to Know

- **`cmd/server/main.go`** — wiring, pool setup (`pool` + BYPASSRLS `sysPool` from `SYSTEM_DATABASE_URL`), middleware config (incl. `RequireJSONContentType`), graceful shutdown (HTTP → outbox.Stop → cancelBg → sqsConsumer.Stop() + delegationConsumer.Stop() → cache close). Background workers: `runOOOSweep` (runs both `ActivatePendingOOO` and `SweepExpiredOOO` on the same ticker — activation first, then expiry), `runMaintenanceSweep`, `runRLSViolationExporter`, `runProvisionalStaleExporter`, `runSignatureErasurePendingExporter`. Also: `validateRequiredEnv`, `startModelFetcher` (polls `RAG_SERVICE_URL/api/internal/models` every `RAG_MODELS_CACHE_TTL`; falls back to `FALLBACK_LLM_MODELS` env var or compiled-in default on failure). Builds two distinct `events.Codec`s: `enqueueCodec` (`eventbus.NewValidatingCodec(eventbus.NoopCodec{})`, schema-validation-only, passed to `eventbus.New` for the outbox `Publisher`) and `snsCodec` (`buildGlueCodec`, real Glue wire encoding, passed to `buildSNSPublisher` for the SNS-publish-time codec) — never confuse the two. Wires `delegationConsumer` from `consumer.NewDelegationConsumer(...)` (Gap 7 Option C, `DELEGATION_EVENTS_QUEUE_URL`). Starts a separate metrics server on `METRICS_PORT` (default 9090) so NetworkPolicy can allow the monitoring namespace access to `/metrics` without exposing the API port.
- **`cmd/server/wiring.go`** — `buildGlueCodec` (constructs `GlueCodec` pre-fetching schema version IDs at startup then refreshing every 5 min via `StartRefresher`, or `events.NoopCodec{}` when `GLUE_REGISTRY_NAME` is empty) and `buildSNSPublisher` (wraps `events.NewSNSPublisher` with `events.WithCodec`, or a `noopPublisher` when `SNS_TOPIC_ARN` is empty) — factored out of `main.go` so the composition root stays readable.
- **`cmd/server/swagger_info.go`** — swaggo `@title`/`@version`/security definition annotations; entry point for `make swag`.
- **`internal/core/domain/*.go`** — entities, value objects, `DomainError`; no external deps. `domain.EventUser*` constants (`UserProvisioned`, `UserUpdated`, `UserAvailabilityChanged`, `UserDeleted`) are PascalCase — matching the HLD's Event Catalog (§9.4) and every sibling IAM service — and used verbatim as both the envelope `type`/SNS `EventType` value and the Glue registry schema name. No translation layer (`domain.GlueSchemaName` was removed; migrated from dot-notation while this service was still undeployed — LLD rev 0.46).
- **`internal/core/service/validator.go`** — all field-level validation functions (`ValidateDisplayName` ≤200, `ValidateJobTitle`, `ValidatePhone`, `ValidateTimezone`, `ValidateLocale`, `ValidateLLMTone`, `ValidateCredentials`, `ValidateContextDocuments` ≤10×≤1000 chars, `ValidateTemplates` ≤20×≤500 chars, `ValidateAvailabilityStatus`, `ValidateNotificationChannel(s)`, `ValidateUrgencyThreshold`, `ValidateSignatureContentType`, `ValidateUserSource`, `ValidateUserStatus`, `ValidateNote`, `ValidateOOOWindow`).
- **`internal/core/service/*.go`** — use cases, event building. `PatchIdentity` (in `user_service.go`) returns `PatchIdentityResult{User *domain.User, Skipped bool}` — `Skipped=true` signals a stale-IdP-sync recency guard rejected the patch (see `flows-and-concurrency.md`), which handlers surface as `metrics.StaleIdpSyncSkipped` rather than a 4xx error.
- **`internal/core/service/signature_erasure_service.go`** — LLD v10 reconciler service: lists rows where `signature_erasure_pending=true`, deletes all S3 object versions for the user's signature key, clears the flag on success. Consumed by `cmd/reconciler/main.go` (CronJob); not wired into HTTP.
- **`internal/adapter/inbound/http/middleware.go`** — `GUCBridgeMiddleware` (bridges gincommon identity headers → typed `RequestContext` + pgcommon `GUCSet`); `handleError`/`domainErrorStatus`.
- **`internal/adapter/inbound/http/dto.go`** — `ErrorResponse`, `ValidationError`, all request/response DTOs.
- **`internal/adapter/inbound/http/errors.go`** — `mustRC` (extracts typed `RequestContext` or aborts with 401), `unwrapDomainError`.
- **`internal/adapter/inbound/http/validation.go`** — `respondValidationErrors`, `checkRateLimit`, `checkPresignRateLimit`.
- **`internal/adapter/inbound/http/internal_handler.go`** — internal-only routes: provision, patch, soft-delete, OOO delegation.
- **`internal/adapter/outbound/postgres/user_repository.go`** — `Upsert`/`Update` pre-serialize `Credentials` via `json.Marshal` before passing to pgx (required for PgBouncer simple-protocol mode). `Upsert` `ON CONFLICT` clause includes: `provisional=false` on enrichment, one-way `source` promotion (`local→federated`), overridden-field gate in the diff, `WHERE users.deleted_at IS NULL` (prevents resurrection). `FindByID` / `FindManyByIDs` **return** soft-deleted rows with scrubbed fields (`status='deleted'`, `email='deleted+<id>@invalid'`, `display_name='Deleted user'`, `phone/job_title/credentials` null/empty) — per LLD §5.4 line 1078, dashboards and audit views reference historical assignees, so omitting them would break those surfaces. Only rows that truly don't exist appear in `POST /users:batch`'s `missing[]`. `SoftDelete` scrubs `job_title = NULL` (the column is nullable). Implements the LLD v10 additions to `port.UserRepository`: `TouchLastIdpSync`, `ListSignatureErasurePending` / `ClearSignatureErasurePending` / `CountSignatureErasurePending` / `CountSignatureErasurePendingStale`, and `WithSysPool()` — the last five prefer the BYPASSRLS pool when it's wired.
- **`internal/adapter/outbound/postgres/availability_repository.go`** — implements `port.AvailabilityRepository.ClearInboundDelegates` (LLD v10): on soft-delete AND on status→disabled, clears every row where `delegate_id = $userID` so a deactivated user is never anyone's delegate.
- **`api/asyncapi.yaml`** — AsyncAPI 3.0 contract for `iam-user-events`: channel, all four outbound message types, Glue wire-format trait, per-event payload schemas — plus, separately, the one event this service *consumes* (`TenantOffboarded` on `iam.tenant.events`, produced by the Realm Provisioner). Every message and operation carries a `components.tags` entry, `published` or `consumed`, so the two directions are never ambiguous in the spec itself.
- **`api/embed.go`** — `//go:embed asyncapi.yaml` → `AsyncAPISpec []byte`. `GET /asyncapi`/`GET /asyncapi.yaml` serve this compiled-in value; they used to `os.ReadFile` the file at runtime, which 500'd in the real deployed pod because the Dockerfile's distroless final stage copies only the compiled binaries, never the source tree.
- **`internal/glueformat/glueformat.go`** — the AWS Glue Schema Registry wire-format header (`PrependHeader`/`StripHeader`, 18 bytes: `[0x03][0x00][16-byte schema version UUID]`) and `DecodeCodec` (decode-only, no Glue client needed — stripping the header is self-describing). Lives outside `eventbus` (an `adapters_outbound` component) so the inbound SQS consumer can decode Glue-encoded messages from other services without `adapters_inbound` importing `adapters_outbound` — go-arch-lint forbids that cross-component edge.
- **`internal/adapter/outbound/eventbus/codec.go`** — `GlueCodec` (prepends the `glueformat` header, pre-fetches schema version IDs at startup keyed by the event type string directly — no `GlueSchemaName` translation, event type IS the Glue schema name) and `NoopCodec` (dev/test) both implement platform-events' `events.Codec` directly (no local `Codec` interface). Injected via `events.WithCodec` into the SNS publisher (`cmd/server/wiring.go`'s `buildSNSPublisher`) — used only at SNS-publish time, never at outbox-enqueue time.
- **`internal/adapter/outbound/eventbus/validating_codec.go`** — `ValidatingCodec` (type-aliased as `SchemaValidator` for the pre-existing name) validates the JSON payload against the registered JSON Schema, then delegates to `inner` (always `NoopCodec{}` at enqueue time — this is a schema check, not a wire-format encode). Returns an error for any unregistered event type (fail-closed). All 4 domain event types are registered via `eventschema.ByEventType`, compiled once at construction. `NewSchemaValidator()` is sugar for `NewValidatingCodec(NoopCodec{})` — the production enqueue-time constructor.
- **`internal/adapter/outbound/eventbus/publisher.go`** — `Publisher` implementing `port.EventPublisher`; takes an `events.Codec` (not a bespoke `Validator` interface — removed), calls `codec.Encode` purely to validate (the returned encoded bytes are discarded, `_, _, err := codec.Encode(...)`), marshals the *original* plain-JSON payload into the envelope, reads the active tx via `port.TxFromContext` (not `postgres.TxFromContext` — same go-arch-lint reason as `glueformat` above), and calls `outbox.Enqueue`. Always stores plain JSON — no wire-format encoding at this stage. **The codec passed to `eventbus.New` here must be the enqueue-time `ValidatingCodec`, never the real `GlueCodec`** — see `main.go`'s `enqueueCodec`/`snsCodec` split.
- **`internal/adapter/outbound/postgres/outbox_publisher.go`** — legacy `EventPublisher` impl; superseded by `eventbus/publisher.go` (kept for reference).
- **`internal/adapter/inbound/consumer/dedup.go`** — `skipDuplicate` (pre-check against `port.ProcessedEventsStore.IsProcessed`, increments `ProcessedEventsDuplicates` on a hit), `ackUnknown` (forward-compat path for an event type with no wired handler: logs, increments `UnknownEventAcknowledged{consumer, event_type}`, marks processed — unconditionally, no dedup pre-check, since there's no business logic to duplicate), `markProcessedInTx` (runs `dedup.MarkProcessed` inside the caller's `port.TxRunner`). Shared by every inbound SQS consumer handler in this package.
- **`internal/adapter/inbound/consumer/user_event_consumer.go`** — `UserEventConsumer{scrubber, dedup, tx, log}` with a `Handle(ctx, env) error` method (implements `events.Handler` via the method value). Non-`TenantOffboarded` types go through `dedup.go`'s `ackUnknown`; `TenantOffboarded` goes through `skipDuplicate` → `handleTenantOffboarded` (dispatches to `ProvisioningService.ScrubTenant`) → `markProcessedInTx`. `New(client, sqsEnv, log, dedup, tx, scrubber)` builds the platform-events SQS consumer from `eventcfg.SQSConfigEnv` (queue URL/region/concurrency/visibility timeout all env-driven via `config.LoadSQS()`, not hardcoded) — an empty `QueueURL` returns an `idleConsumer`; decodes Glue-wire-format messages via `events.WithConsumerCodec(glueformat.DecodeCodec{})`, not `eventbus.GlueDecodeCodec` (moved to `internal/glueformat` — see above). See sibling `DelegationEventConsumer` in the same package for Gap 7 Option C.
- **`internal/adapter/inbound/consumer/delegation_event_consumer.go`** — `DelegationEventConsumer{avail, dedup, tx, log}` with a `Handle(ctx, env) error` method. Handles `DelegationEnded` events from `iam.delegation.events` (queue `delegation-events-user-profile-q`, env var `DELEGATION_EVENTS_QUEUE_URL`). On `DelegationEnded`: `skipDuplicate` → `handleDelegationEnded` (calls `AvailabilityService.ClearDelegatePointer`) → `markProcessedInTx`. Self-heals stale `delegate_id` when iam-delegation ends a delegation and the fire-and-forget HTTP clear (Gap 3B) fails. Uses `domain.ConsumerDelegationEvents = "delegation_events_consumer"` for the `processed_events` dedup partition. An empty `DELEGATION_EVENTS_QUEUE_URL` returns an `idleConsumer`.
- **`internal/adapter/outbound/metrics/business.go`** — all custom Prometheus counters/histograms. Enterprise Platform Observability Standard (adopted 2026-09-12): service-specific metrics are named `iam_user_profile_*` (Tier 3); `iam_rls_violations_total` is kept as Tier 2 (platform-wide cross-service metric). All metrics carry an `environment` const label sourced from `APP_ENV` (default `dev`). Exposed on a dedicated metrics server at `METRICS_PORT` (default 9090), separate from the API port, so NetworkPolicy can grant monitoring namespace access without exposing the API.
- **`internal/adapter/outbound/valkey/cache.go`** — cache implementation (go-redis/v9).
- **`pkg/requestctx/context.go`** — typed `RequestContext{UserID, TenantID uuid.UUID; Roles []string; ClientIP, UserAgent string}`, `HasRole()`, `IsAdmin()`.
- **`docs/swagger/`** — generated API spec (checked in); regenerate with `make swag`.
- **`test/postgres/rls_test.go`** — RLS policy enforcement tests (canonical fail-closed cases).
- **`test/fixtures/*.go`** — mock logger, mock cache, test DB bootstrap. Note: `db.go` uses `PGBouncerMode: false` (extended protocol) — tests pass binary JSONB encoding that would fail in production's `PGBouncerMode: true` (simple protocol).

## See Also

Detailed reference docs in `.claude/`:
- [Database Schema](database.md) — tables, RLS, pool config, migrations, triggers
- [API, Caching & Events](api-and-events.md) — endpoints, cache keys, event types
- [Request Flows & Concurrency](flows-and-concurrency.md) — provisioning, OOO, GDPR, optimistic locking
- [Operations](operations.md) — security, observability, configuration, CI/CD, schema governance (`platform-schemagov`/`schema-gov` CLI rules — read before touching `scripts/`, `.github/workflows/schema-registry.yml`, or any Glue/CloudWatch/event-schema-validation file)
- [Development Guide](development-guide.md) — design decisions, extending, workflow, troubleshooting, error codes

Supplementary docs in the repo root:
- **`README.md`** — onboarding, prerequisites, quick-start, local dev setup
- **`ARCHITECTURE.md`** — detailed architecture narrative with Mermaid diagrams
- **`VERSIONING.md`** — SemVer policy, runtime-contract scope, release process, compatibility matrix
- **`CHANGELOG.md`** — per-version history (Keep a Changelog format)
- **`CONTRIBUTING.md`** — dev setup, extension guides, testing/lint requirements, deployment pipeline
- **`docs/lld/iam-lld-user-profile.md`** — Low-Level Design; the runtime contract in full
