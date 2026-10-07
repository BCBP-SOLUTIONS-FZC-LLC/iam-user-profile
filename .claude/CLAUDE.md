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
make setup           # Copy .env-example → .env if missing + install .githooks/pre-commit (run once before anything else)
make tidy            # go mod tidy
make fmt             # go fmt ./...
make fmt-check       # Verify gofmt formatting without modifying files (mirrors CI)
make vet             # go vet ./... — default build + every test build tag (integration,e2e)
make lint            # golangci-lint (via go tool) — default build + every test build tag
make arch-lint       # go-arch-lint against .go-arch-lint.yml (same script CI runs)
make metrics-lint    # Observability standard: collector naming, ratification lint, platform-gincommon metricslint on a real scrape, inventory drift (same as CI)
make metrics-inventory # Regenerate docs/observability/metric-registry.md
make mod-verify      # go mod verify (check module download integrity)
make vuln-check      # govulncheck ./internal/... ./pkg/...
make test            # All tests (unit + postgres + integration, requires Docker)
make test-ci         # Unit + postgres + integration with -race + coverage (used in CI)
make test-unit       # Unit tests only (no Docker required)
make test-postgres   # Postgres + RLS integration tests (via testcontainers)
make test-e2e        # End-to-end tests (-tags=e2e; Postgres + floci testcontainers)
make test-smoke      # Build the image locally (needs GO_PRIVATE_TOKEN) + run .github/scripts/smoke-tests.sh
make race            # All tests with -race flag
make run             # Run server locally (sources .env, kills port 8080 first)
make build           # Compile both binaries to bin/ (iam-user-profile, iam-user-profile-reconciler — binary names; both run as service "iam-user-profile")
make cover           # Coverage HTML report (measures ./internal/... ./pkg/...)
make cover-func      # Coverage summary by function (terminal)
make ci              # tidy + fmt-check + vet + lint + arch-lint + metrics-lint + test-ci + build (full CI pipeline)
make swag            # Generate Swagger docs from handler annotations → docs/swagger/
make swag-check      # Fail if regenerating Swagger changes docs/swagger/ (CI staleness check)
make extract-schemas # Derive internal/eventschema/*.json from api/asyncapi.yaml (schema-gov extract, Docker)
make schema-validate # extract-schemas + schema-gov validate (8 passes, no AWS)
make schema-register # Register produced schemas to Glue (PascalCase staged copy; AWS or floci) — also schema-diff CURRENT=… PROPOSED=…, schema-prune [EXECUTE=true], schema-pull
make schema-verify   # Pre-deploy check: each produced schema definition registered + AVAILABLE (get-schema-by-definition, the pod's startup lookup)
make godoc           # Serve package docs locally via pkgsite (http://localhost:8080)
make install-hooks   # Copy .githooks/pre-commit into .git/hooks
make pin-base-images # Re-pin Dockerfile base-image digests (+ .docker-digests)
make docker-up       # Start PostgreSQL + PgBouncer + Valkey + floci (Docker required)
make docker-down     # Stop containers
make docker-reset    # Stop containers AND drop volumes (re-runs scripts/init-db.sql — needed once for pre-role-split volumes)
make rls-check       # Prove RLS is enforced on the local stack (app role not superuser; no cross-tenant read/write)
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
│   ├── asyncapi.yaml                  # AsyncAPI 3.0 spec — iam-user-events SNS channel (5 published events) + Glue schemas, plus the two consumed messages (TenantOffboarded, DelegationEnded); every message/operation tagged `published` or `consumed`
│   └── embed.go                       # `//go:embed asyncapi.yaml` → AsyncAPISpec []byte — GET /asyncapi(.yaml) serve this, not a disk read (the distroless final image never has the source tree)
├── cmd/
│   ├── server/
│   │   ├── main.go                    # composition root — bootstrap, pool/AWS/repo setup, route registration, graceful shutdown
│   │   ├── env_test.go                # validateRequiredEnv tests
│   │   ├── wiring.go                  # codec/publisher construction helpers factored out of main.go: buildGlueCodec (SNS-publish-time codec), buildSNSPublisher, noopPublisher
│   │   └── swagger_info.go            # swaggo metadata (@title, @version, security definitions)
│   └── reconciler/                    # signature-erasure reconciler (K8s CronJob entry point; LLD v10)
│       ├── main.go                    # scans users.signature_erasure_pending, deletes S3 versions, clears flag; refuses to run outside dev without SYSTEM_DATABASE_URL; pushes its metrics to PROMETHEUS_PUSHGATEWAY_URL (pushMetrics)
│       └── push_test.go               # Pushgateway push (PUT …/job/iam-user-profile-reconciler/cronjob/signature-erasure)
├── internal/
│   ├── core/
│   │   ├── domain/                    # entities, value objects, domain errors (no external deps)
│   │   │   ├── user.go                # User, UserStatus, UserID, TenantID
│   │   │   ├── availability.go        # Availability, AvailabilityStatus
│   │   │   ├── llm_preferences.go     # LLMPreferences
│   │   │   ├── notification_prefs.go  # NotificationPreference, UrgencyThreshold
│   │   │   ├── llm_context.go         # LLMContext (composed read model)
│   │   │   ├── events.go              # DomainEvent payload types
│   │   │   ├── signature.go           # SignatureObjectKey — the only accepted signature confirm key ({tenant}/{user}/signature)
│   │   │   └── errors.go              # ErrUserNotFound, ErrConflict, DomainError, NewError
│   │   ├── port/                      # interfaces required by the core
│   │   │   ├── user_repository.go     # Insert (ON CONFLICT DO NOTHING — stubs/new users), LockLive (per-user row lock inside RunInTx — every per-user write takes it), Upsert never writes status; incl. LLD v10: TouchLastIdpSync, ListSignatureErasurePending, ClearSignatureErasurePending, CountSignatureErasurePending, CountSignatureErasurePendingStale, PendingErasure type
│   │   │   ├── availability_repository.go # incl. LLD v10: ClearInboundDelegates
│   │   │   ├── preferences_repository.go
│   │   │   ├── cache.go               # Valkey interface — Fill / Refresh / Invalidate / Delete / RateLimitIncr + CacheObserver interface (CacheHit/CacheMiss) for hit/miss metrics wired by main.go
│   │   │   ├── object_store.go        # S3 signature put/presign
│   │   │   ├── event_publisher.go     # EventPublisher + WithEventPublisher/EventPublisherFromContext (tx-bound publisher in ctx)
│   │   │   ├── tx_runner.go           # TxRunner — runs fn inside a DB transaction, binds RLS GUC + tx-bound EventPublisher into ctx; also owns WithTx/TxFromContext (the pgx.Tx context accessor) so eventbus.Publisher can read the active tx without importing the postgres adapter package — go-arch-lint forbids one adapters_outbound member depending on another; postgres.WithTx/TxFromContext are thin re-exports for existing call sites
│   │   │   └── logger.go              # Logger{Debug,Info,Warn,Error(msg, fields)} — matches platform-gincommon's own Logger shape, satisfied directly by the gincommon-backed logger built in main.go; eventbus and consumer packages now take this type directly instead of each declaring their own duplicate local Logger interface
│   │   └── service/                   # use cases
│   │       ├── user_service.go
│   │       ├── availability_service.go
│   │       ├── preferences_service.go
│   │       ├── llm_context_service.go
│   │       ├── provisioning_service.go
│   │       ├── signature_erasure_service.go # LLD v10: scans pending flags, deletes S3 versions, clears flag (used by cmd/reconciler)
│   │       ├── validator.go           # ValidateDisplayName, ValidatePhone, ValidateTone, etc.
│   │       ├── helpers.go
│   │       └── logging.go             # contextLogger{Info,Warn} — enriches with trace_id/user_id/tenant_id from ctx; use Info for success, Warn for degraded paths
│   ├── eventschema/                   # JSON Schemas (draft-07), one per api/asyncapi.yaml message (published + consumed) — derived via `schema-gov extract`, CI-enforced (`schema-gov extract --check`, validate-test.yml)
│   │   ├── schemas.go                 # embeds the five *published*-event JSON files below + ByEventType map (event type → schema bytes); consumed by eventbus.ValidatingCodec and GlueCodec's startup resolve list. tenant_offboarded.json / delegation_ended.json are NOT embedded — schema-gov governance artifacts for the two *consumed* messages (the consumers validate required fields in code)
│   │   ├── user_provisioned.json
│   │   ├── user_updated.json
│   │   ├── user_status_changed.json   # UserStatusChanged (LLD rev 0.65) — byte-identical to iam-delegation's consumed copy
│   │   ├── user_availability_changed.json
│   │   ├── user_deleted.json
│   │   ├── delegation_ended.json      # consumed-message schema (DelegationEnded, owned by iam-delegation) — not go:embed'd
│   │   └── tenant_offboarded.json     # consumed-message schema, present for schema-gov parity only — not go:embed'd. Kept structurally in sync with iam-realm-provisioner's own TenantOffboardedPayload (the real owner) so `schema-gov register`'s next run treats it as an unchanged no-op against the shared `iam-events` Glue registry, not a competing definition — see api/asyncapi.yaml's TenantOffboardedPayload description for the additionalProperties:true rationale (schema-gov's Pass 5 open-schema guard forbids `false` platform-wide; iam-realm-provisioner's own asyncapi.yaml has drifted to `false`, which is their bug, not matched here)
│   ├── glueformat/                    # AWS Glue Schema Registry wire-format header (prepend/strip) behind the publish-side eventbus.GlueCodec; inbound consumers decode with platform-events' events.GlueDecodeCodec
│   │   └── glueformat.go
│   └── adapter/
│       ├── inbound/
│       │   ├── http/                  # Gin handlers, DTOs, middleware
│       │   │   ├── user_handler.go        # incl. POST /users:batch per-caller limiter (batchLimiterKey: user id, or iam-system + client IP)
│       │   │   ├── availability_handler.go # incl. internal PUT /internal/users/:id/availability + DELETE …/availability/delegate[?delegate_id=] (conditional clear)
│       │   │   ├── preferences_handler.go
│       │   │   ├── llm_context_handler.go
│       │   │   ├── signature_handler.go
│       │   │   ├── internal_handler.go    # /internal/users routes (provision, patch, delete) — provision: 400 tenant_mismatch, tenant-scoped Idempotency-Key with body fingerprint (422 idempotency_key_reuse)
│       │   │   ├── router.go              # NewRouter(RouterConfig) — registers every route (public, internal, health, swagger, asyncapi)
│       │   │   ├── asyncapi.go            # GET /asyncapi (rendered HTML, split into Published/Consumed sections) + GET /asyncapi.yaml (raw spec) — both serve api/embed.go's AsyncAPISpec []byte, not a disk read; parsed once via sync.Once
│       │   │   ├── swagger_initializer.go # /swagger/*any handler + swaggo entrypoint
│       │   │   ├── swagger_theme.go       # custom Swagger UI CSS
│       │   │   ├── enums.go               # HTTP-layer enum registrations for swaggo
│       │   │   ├── middleware.go          # GUCBridgeMiddleware, handleError, domainErrorStatus
│       │   │   ├── dto.go                 # ErrorResponse, ValidationError, request/response DTOs
│       │   │   ├── errors.go              # mustRC, unwrapDomainError
│       │   │   ├── validation.go          # respondValidationErrors, checkRateLimit, checkPresignRateLimit (Valkey window; per-replica localRateWindows fallback when Valkey errors)
│       │   │   ├── asyncapi_test.go       # AsyncAPI handler tests
│       │   │   └── ratelimit_test.go      # presign rate-limit tests (white-box, package http)
│       │   └── consumer/              # SQS consumers — TenantOffboarded → ScrubTenant (GAP-02); DelegationEnded → ClearDelegatePointer (Gap 7); dedup via platform-events inbox; consumer-lifecycle platform_* metrics are recorded by platform-events itself
│       │       ├── user_event_consumer.go # UserEventConsumer{Handle} — inbox-wrapped; dispatches TenantOffboarded; New(client, sqsEnv, log, dlq, ledger, scrubber) wires the SQS consumer from eventcfg.SQSConfigEnv
│       │       ├── delegation_event_consumer.go # DelegationEventConsumer{Handle} — inbox-wrapped; dispatches DelegationEnded; NewDelegationConsumer(client, sqsEnv, log, dlq, ledger, avail)
│       │       ├── guc.go             # withTenantGUC — binds the envelope tenant into pgcommon's GUCSet for RLS
│       │       ├── dedup_test.go / delegation_event_consumer_test.go / tenant_offboarded_test.go # white-box tests (inbox fake ledger, RequireDLQ via platform-events mock.DLQPublisher)
│       │       └── dedup.go           # withDedup (inbox.Handler + countingLedger → Tier 3 duplicate counter), ackUnknown, newSQSConsumer (events.GlueDecodeCodec + events.WithDLQForwarding), RequireDLQ (startup DLQ preflight), idleConsumer
│       └── outbound/
│           ├── eventbus/              # event publishing: validate → outbox.Enqueue; wire-format (Glue) encoding happens later, at SNS-publish time
│           │   ├── codec.go           # GlueCodec (18-byte header), NoopCodec — both implement platform-events' events.Codec directly, used via events.WithCodec at SNS-publish time
│           │   ├── validating_codec.go # ValidatingCodec (aka SchemaValidator) — validates payload against JSON Schema before it is enqueued, then delegates to inner (always NoopCodec at enqueue time); fail-closed on an unregistered event type
│           │   └── publisher.go       # Publisher (implements port.EventPublisher) — takes an events.Codec (the enqueue-time ValidatingCodec), not a bespoke Validator interface
│           ├── postgres/              # repository impls + migrations/
│           │   ├── user_repository.go
│           │   ├── availability_repository.go
│           │   ├── preferences_repository.go
│           │   ├── ~~outbox_publisher.go~~  # moved to test/fixtures/outbox_publisher.go (test-only, bypasses ValidatingCodec)
│           │   ├── db.go                  # DSNFromEnv, MigrationDSNFromEnv, SystemDSNFromEnv, TxRunner (implements port.TxRunner), withPool
│           │   ├── logger_adapter.go      # adapts port.Logger to pgmigrate.Runner's logging interface
│           │   ├── scan_helpers.go        # shared row-drain/scan helpers + per-row OOO sweep tx helpers (resetOneExpiredRow, activateOnePendingRow)
│           │   ├── maintenance.go         # MaintenanceSweeper (rls_violation_log prune + ClaimRLSViolations — exactly-once export across replicas via exported_at/SKIP LOCKED — + CountProvisionalStale for compliance gauge; processed_events is pruned by platform-events inbox.Store.Prune)
│           │   ├── migrate.go
│           │   └── migrations/            # 000001_schema.up.sql/.down.sql — the single consolidated migration (undeployed service: changes are folded in, not added)
│           ├── valkey/                # cache impl (go-redis/v9)
│           │   └── cache.go               # go-redis/v9; WithObserver(port.CacheObserver) for hit/miss metrics; PoolSize=20
│           ├── s3/                    # signature object store (aws-sdk-go-v2)
│           │   └── object_store.go
│           └── metrics/               # every collector built by platform-gincommon (registry NewShared*Vec for Tier 1/2, NewCounterVec/NewGauge for Tier 3)
│               ├── business.go            # Register / registerShared / registerServiceMetrics / prewarm, AddRLSViolations
│               └── standard_test.go       # TestStandard_LibrariesShareRegistryCollectors — production registration order, no library collector refused, obsregistry.Validate; METRICS_SCRAPE_OUT writes the scrape metricslint uses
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
│   ├── observability/                 # Enterprise Platform Observability Standard as implemented here (mirrors iam-org-membership)
│   │   ├── README.md                  # libraries, identity, tiers, who-counts-what, adding a metric, CI checks
│   │   ├── metric-registry.md         # GENERATED by `make metrics-inventory` — CI fails when stale
│   │   ├── migration.md               # renamed/removed metric names
│   │   └── runbooks.md                # one entry per alert (alerts' `runbook` annotation)
│   └── runbook-schema-registry.md     # operator runbook for Glue registry drift, rollback, IAM (LLD v10)
├── .github/scripts/                   # CI scripts — arch-lint.sh, check-swagger-stale.sh, coverage-gate.sh, smoke-tests.sh, stage-produced-event-schemas.sh (PascalCase produced-only copy for schema-register/prune/verify), release helpers; observability standard: check-metric-naming.sh, metrics-registry-lint.sh, metricslint.sh + metrics-inventory.py (make metrics-lint / metrics-inventory)
├── scripts/                           # local dev + build tooling (NO governance logic)
│   ├── init-db.sql                    # local dev DB setup: bootstrap superuser creates user_profile_migrator (migrations, BYPASSRLS) + user_profile_app (NOSUPERUSER NOBYPASSRLS), extensions, default privileges
│   ├── rls-check.sh                   # `make rls-check` — proves RLS is enforced on the local stack
│   ├── init-floci.sh                  # floci S3 bucket + SNS/SQS topology + Glue registry bootstrap
│   ├── patch-swagger-extensions.py    # post-processes docs/swagger during `make swag`
│   ├── merge_coverage.py              # merges per-suite coverage profiles for the CI gate
│   └── validate-metrics.sh            # legacy metric-naming check — not wired into make or CI (superseded by .github/scripts/check-metric-naming.sh)
├── deploy/
│   ├── helm/                          # Helm chart + values.yaml
│   │   └── templates/
│   │       ├── _helpers.tpl           # incl. iam-user-profile.metricsService (= APP_NAME) — the `service` label alert rules filter on, never the release fullname; validateProdValues (prod/staging render guard)
│   │       ├── deployment.yaml  service.yaml  serviceaccount.yaml  secret.yaml  pdb.yaml  NOTES.txt
│   │       ├── hpa.yaml               # CPU + memory; optional Pods RPS metric when autoscaling.targetRPSPerReplica > 0 (needs prometheus-adapter — no fallback, an unavailable metric blocks scale-down)
│   │       ├── networkpolicy.yaml     # gateway + Prometheus ingress, networkPolicy.internalCallers allow-list (never podSelector {}), egress incl. httpEgressPorts
│   │       ├── prometheusrule.yaml    # 18 alert rules (also in deploy/monitoring/app-alerts.yml)
│   │       ├── servicemonitor.yaml    # scrapes the metrics port; honorLabels keeps the app's `service` label
│   │       ├── httproute.yaml         # Gateway API HTTPRoute (ingress.type: HTTPRoute — Envoy Gateway); ingress.blockedPathPrefixes (/api/v1/internal) matched with no backend
│   │       ├── ingress.yaml           # classic Ingress alternative (ingress.type)
│   │       ├── securitypolicy.yaml    # Envoy Gateway SecurityPolicy (CORS only)
│   │       ├── backendtrafficpolicy.yaml # Envoy Gateway BackendTrafficPolicy (gateway-level rate limit — SecurityPolicy has no rateLimit)
│   │       └── signature-erasure-cronjob.yaml # K8s CronJob for cmd/reconciler (*/5 * * * *; own ServiceAccount signatureErasure.serviceAccount)
│   ├── monitoring/                    # README.md (files + enabling RPS autoscaling), app-alerts.yml (flat copy of the Helm PrometheusRule — same 18 rules, each with a `runbook` annotation), schema-registry-alerts.yml (4 rules), prometheus-adapter-rule.yaml (HPA RPS input)
│   └── iam/                           # reference IAM policies, one IRSA role per binary (v1.4): policy.json (API server — signature upload/read, KMS, SNS, consume-only on the two inbound queues, SendMessage on their DLQs only, Glue read) and reconciler-policy.json (CronJob — S3 version list/delete only); policy.tf.example creates both roles; README.md documents every permission
├── test/
│   ├── unit/                          # fast unit tests (mocks, no Docker)
│   ├── postgres/                      # RLS + DB integration (testcontainers)
│   ├── integration/                   # cross-layer tests
│   ├── e2e/                           # end-to-end (-tags=e2e)
│   ├── dbseed/                        # pool.go — pgcommon-backed Exec/QueryRow/Query helpers for test seed/assert SQL
│   └── fixtures/                      # shared test helpers — db.go (testcontainers DB), floci*.go, helpers.go, context.go, metrics.go (InitMetrics/TestObservabilityConfig: the one gincommon identity per test binary)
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
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon  v1.6.0
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2     v2.1.0
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2   v2.0.0
)
```

- `platform-gincommon` — HTTP middleware, logging (Zap), tracing (`InitTracingWithConfig`, `NewSpanTracer`), metrics (registry-shared `NewShared*Vec`, Tier 3 `NewCounterVec`/`NewGauge`, `MetricsHandler`)
- `platform-pgcommon` — PostgreSQL pool (`pgx/v5`), RLS GUC injection, migrations, error helpers
- `platform-events` — transactional outbox, SNS publisher, SQS consumers (TenantOffboarded → ScrubTenant, DelegationEnded → ClearDelegatePointer; other event types acked via `ackUnknown`), DLQ forwarding, `inbox` consumer dedup, `GlueDecodeCodec`

**Not a dependency:** `iam-keycloakclient` (User Profile never calls Keycloak Admin API).

### Dependency rules (enforced in CI via `go-arch-lint`)

- `core/domain` imports nothing outside itself
- `core/port` imports only `core/domain`
- `core/service` imports only `core/domain`, `core/port`, and `pkg/requestctx`
- `adapter/*` implements `core/port`; nothing in `core/` imports `adapter/`
- Finer-grained, within `adapter/`: `adapters_inbound` (`inbound/http`, `inbound/consumer`) and `adapters_outbound` (`outbound/postgres`, `outbound/valkey`, `outbound/eventbus`, `outbound/s3`) may never depend on each other — each adapter reaches shared logic only through `core/port` or a small no-internal-deps leaf package (`eventschema` and `glueformat` for outbound; `api_spec` — the `api/` embed — for inbound), never through another adapter's package directly. `adapters_inbound` no longer depends on `glueformat` (consumers decode with platform-events' `events.GlueDecodeCodec`). See `.go-arch-lint.yml`.

## Key Files to Know

- **`cmd/server/main.go`** — wiring, pool setup (`pool` + BYPASSRLS `sysPool` from `SYSTEM_DATABASE_URL`), middleware config (via `httpadapter.NewRouter`, incl. `RequireJSONContentType`), graceful shutdown (HTTP → outbox.Stop → cancelBg → SQS → cache close). Background workers: `runOOOSweep` (with inner-tick panic recovery so a single bad tick doesn't kill the loop), `runMaintenanceSweep`, `runRLSViolationExporter`, `runProvisionalStaleExporter`, `runSignatureErasurePendingExporter`. All 11 goroutines defer `goroutineRecover(name, log)` so panics log and exit cleanly without crashing the process. `outboxRunnerHealthy atomic.Bool` tracks outbox runner liveness — `/readyz` fails if the runner exits unexpectedly. Cache observer: `cacheObs{}` implements `port.CacheObserver` (wires `metrics.RecordCacheHit`/`RecordCacheMiss`); `var _ port.CacheObserver = cacheObs{}` enforces the interface at compile time. Also: `validateRequiredEnv` (panics on startup, naming the variable: `VALKEY_URL`, `S3_BUCKET`, a DB DSN; outside dev (`local`/`dev`/`test`) also `SNS_TOPIC_ARN`, `GLUE_REGISTRY_NAME`, `RAG_SERVICE_URL`, `SYSTEM_DATABASE_URL`, `SQS_QUEUE_URL`, `DELEGATION_EVENTS_QUEUE_URL`; `MIGRATION_DATABASE_URL` whenever `PG_BOUNCER_MODE=true`, even with `DATABASE_URL` set; in prod/staging a `rediss://` Valkey URL, `sslmode=require|verify-ca|verify-full` on `DATABASE_URL`/`MIGRATION_DATABASE_URL`/`SYSTEM_DATABASE_URL` (`dsnRequiresTLS`) and a TLS `PG_SSLMODE` — there is no `GLUE_REGISTRY_ARN`), `checkPoolRoles` (panics if the app role is superuser/`BYPASSRLS`, or — outside dev or whenever `SYSTEM_DATABASE_URL` is set — if the system role cannot bypass RLS or lacks UPDATE, `PoolRolePosture.CanWrite`), `startModelFetcher`, `mustInbox`. `PreferencesService.WithUserLock(userRepo)` wires the per-user `LockLive` into preference writes. Observability wiring: `gincommon.InitTracingWithConfig` (full identity) → `ObservabilityMiddlewares` → `metrics.Register` → `events.InitMetrics` → `pgmetrics.InitWithIdentity` → pools (`Tracer = gincommon.NewSpanTracer`); `/metrics` on `METRICS_PORT` is `gincommon.MetricsHandler()`. Consumers: one `inbox.Store` per `domain.ProcessedEventsConsumer` (pruned by `runMaintenanceSweep` via `Store.Prune`), an `events.NewSQSDLQPublisherWithClient` DLQ publisher passed to both consumers, and a `consumer.RequireDLQ` preflight per configured queue; the delegation consumer reuses `LoadSQS()` with only `QueueURL` overridden. Builds two distinct `events.Codec`s: `enqueueCodec` (`eventbus.NewValidatingCodec(events.NoopCodec{})`, schema-validation-only, passed to `eventbus.New` for the outbox `Publisher`) and `snsCodec` (`buildGlueCodec`, real Glue wire encoding, passed to `buildSNSPublisher` for the SNS-publish-time codec) — never confuse the two.
- **`cmd/server/wiring.go`** — `buildGlueCodec` (constructs `GlueCodec`, which resolves each schema's version ID **once at startup by definition** — `glue:GetSchemaByDefinition` with the embedded schema in `schema-gov register`'s exact compact form, must be `AVAILABLE`, no refresher, no per-event Glue call — or `events.NoopCodec{}` when `GLUE_REGISTRY_NAME` is empty) and `buildSNSPublisher` (wraps `events.NewSNSPublisher` with `events.WithCodec`, or a `noopPublisher` when `SNS_TOPIC_ARN` is empty) — factored out of `main.go` so the composition root stays readable.
- **`cmd/reconciler/main.go`** — signature-erasure CronJob: same identity as the server (`APP_NAME` default `iam-user-profile`; gincommon rejects Tier 3 names outside the service's own prefix), `InitTracingWithConfig` + a `reconciler.signature-erasure` span, exits outside dev (`isDevLikeEnv`) when `SYSTEM_DATABASE_URL` or `PROMETHEUS_PUSHGATEWAY_URL` is unset or the system role cannot bypass RLS / lacks UPDATE (`CanWrite`), and `pushMetrics` pushes the registry to `PROMETHEUS_PUSHGATEWAY_URL` (job `iam-user-profile-reconciler`, grouping `cronjob="signature-erasure"`) — a CronJob is never scraped.
- **`cmd/server/swagger_info.go`** — swaggo `@title`/`@version`/security definition annotations; entry point for `make swag`.
- **`internal/core/domain/*.go`** — entities, value objects, `DomainError`; no external deps. `domain.EventUser*` constants (`UserProvisioned`, `UserUpdated`, `UserStatusChanged`, `UserAvailabilityChanged`, `UserDeleted`) are PascalCase — matching the HLD's Event Catalog (§9.4) and every sibling IAM service — and used verbatim as both the envelope `type`/SNS `EventType` value and the Glue registry schema name. No translation layer (`domain.GlueSchemaName` was removed; migrated from dot-notation while this service was still undeployed — LLD rev 0.46).
- **`internal/core/service/validator.go`** — all field-level validation functions (`ValidateDisplayName` ≤200, `ValidateJobTitle`, `ValidatePhone`, `ValidateTimezone`, `ValidateLocale`, `ValidateLLMTone`, `ValidateCredentials`, `ValidateContextDocuments` ≤10×≤1000 chars, `ValidateTemplates` ≤20×≤500 chars, `ValidateAvailabilityStatus`, `ValidateNotificationChannel(s)`, `ValidateUrgencyThreshold`, `ValidateSignatureContentType`, `ValidateUserSource`, `ValidateUserStatus`, `ValidateNote`, `ValidateOOOWindow`).
- **`internal/core/service/*.go`** — use cases, event building. `PatchIdentity` (in `user_service.go`) returns `PatchIdentityResult{User *domain.User, Skipped bool}` — `Skipped=true` signals a stale-IdP-sync recency guard rejected the patch (see `flows-and-concurrency.md`), which handlers surface as `metrics.StaleIdpSyncSkipped` rather than a 4xx error.
- **`internal/core/service/signature_erasure_service.go`** — LLD v10 reconciler service: lists rows where `signature_erasure_pending=true`, deletes all S3 object versions for the user's signature key, clears the flag on success. Consumed by `cmd/reconciler/main.go` (CronJob); not wired into HTTP.
- **`internal/adapter/inbound/http/middleware.go`** — `GUCBridgeMiddleware` (bridges gincommon identity headers → typed `RequestContext` + pgcommon `GUCSet`); `handleError`/`domainErrorStatus`.
- **`internal/adapter/inbound/http/dto.go`** — `ErrorResponse`, `ValidationError`, all request/response DTOs.
- **`internal/adapter/inbound/http/errors.go`** — `mustRC` (extracts typed `RequestContext` or aborts with 401), `unwrapDomainError`.
- **`internal/adapter/inbound/http/validation.go`** — `respondValidationErrors` (422 `validation_failed` + `details[]`), `checkRateLimit`, `checkPresignRateLimit` (Valkey fixed window; on a Valkey error it falls back to a per-replica `localRateWindows` counter — it does not fail open).
- **`internal/adapter/inbound/http/user_handler.go`** — `POST /users:batch` is rate-limited per caller (20 rps, burst 5, per replica); `batchLimiterKey` keys by user ID, and `iam-system` callers (whose `UserID` is `uuid.Nil`) by client IP so internal services don't share one bucket.
- **`internal/adapter/inbound/http/internal_handler.go`** — internal-only routes: provision, patch, soft-delete. Provision rejects a body `tenant_id` ≠ `x-tenant-id` (400 `tenant_mismatch`); its `Idempotency-Key` cache/lock/fingerprint keys are tenant-scoped (`provision:idp:`/`provision:idemlock:`/`provision:idpfp:{tenant}:{key}`), and a key reused with a different body is 422 `idempotency_key_reuse`. The internal availability routes (`PUT /internal/users/:id/availability`, `DELETE …/availability/delegate[?delegate_id=]` — conditional clear) live in `availability_handler.go`.
- **Optimistic locking / CAS (production-readiness fixes).** `UserRepository.Update` writes every column from a snapshot read before the tx, so it always compare-and-swaps — on the caller's `expected_version`, else on the snapshot's `record_version`; 0 rows is re-checked in the same tx (live row → `version_conflict`, missing/soft-deleted → `user_not_found`). `service/helpers.go`'s `retryOnVersionConflict` re-reads and re-applies on an unpinned conflict (3 attempts; pinned = If-Match → 409); used by `UpdateUser`, `PatchIdentity`, signature confirm (`GetUserForSignatureUpdate`) and `ClearSignature`. `SoftDelete` is guarded by `deleted_at IS NULL`; `TouchLastIdpSync` is monotonic; `ClearSignatureErasurePending(tenant, user, erasedKey)` clears only a row still pending on the erased key. Signatures: `domain.SignatureObjectKey` is the only accepted confirm key; `UserService.CheckSignatureWritable`/`signatureWritable` → 409 `signature_erasure_pending`.
- **Consumers (`consumer/dedup.go` `rejectPermanent`).** A never-succeeding message is dead-lettered via `DLQPublisher.SendToDLQ` (reasons `invalid_tenant_id`, `consumed_schema_violation`, `tenant_id_mismatch`), not acked; `validateTenantOffboarded` checks the consumed contract and payload/envelope tenant equality; `DelegationEnded.delegate_id` makes `ClearDelegatePointer(…, endedDelegate)` conditional. Constructors take the `dlq` (nil in tests).
- **Events (`eventbus/publisher.go` `orderingKey`).** Every event is enqueued with `outbox.EnqueueOrdered`, key `user/<tenant>/<user>` — per-user publish order.
- **Ops in code.** `postgres/migrate.go` `RunMigrations` tolerates `ErrVersionNotInSource` when the recorded version is newer than every embedded migration (rollback; migrations must be expand/contract); `router.go` `readyz` reports cache/sysPool as `degraded` without failing; `cmd/server` `runMaintenancePass` loops `PrunePublished` until caught up (first pass 1–5 min after start), stops the two consumers in parallel, and bounds the startup Glue lookup to 20 s.
- **`internal/adapter/outbound/postgres/user_repository.go`** — `Insert` (`ON CONFLICT DO NOTHING`, reports whether it inserted — new users and lazy stubs, so only the inserter emits `UserProvisioned`); `LockLive(tenant, user, forUpdate)` (`FOR NO KEY UPDATE` / `FOR SHARE` on the live row, `ErrUserNotFound` if missing/soft-deleted — the first statement of every per-user write tx); `Upsert` never writes `status` (status moves only via `Update`/`SoftDelete`, which emit `UserStatusChanged`). `Upsert`/`Update` pre-serialize `Credentials` via `json.Marshal` before passing to pgx (required for PgBouncer simple-protocol mode). `Upsert` `ON CONFLICT` clause includes: `provisional=false` on enrichment, one-way `source` promotion (`local→federated`), overridden-field gate in the diff, `WHERE users.deleted_at IS NULL` (prevents resurrection). `FindByID` / `FindManyByIDs` **return** soft-deleted rows with scrubbed fields (`status='deleted'`, `email='deleted+<id>@invalid'`, `display_name='Deleted user'`, `phone/job_title/credentials` null/empty) — per LLD §5.4 line 1078, dashboards and audit views reference historical assignees, so omitting them would break those surfaces. Only rows that truly don't exist appear in `POST /users:batch`'s `missing[]`. `SoftDelete` scrubs `job_title = NULL` (the column is nullable). Implements the LLD v10 additions to `port.UserRepository`: `TouchLastIdpSync`, `ListSignatureErasurePending` / `ClearSignatureErasurePending` / `CountSignatureErasurePending` / `CountSignatureErasurePendingStale`, and `WithSysPool()` — the last five prefer the BYPASSRLS pool when it's wired.
- **`internal/adapter/outbound/postgres/availability_repository.go`** — implements `port.AvailabilityRepository.ClearInboundDelegates` (LLD v10): on soft-delete AND on status→disabled, clears every row where `delegate_id = $userID` so a deactivated user is never anyone's delegate.
- **`api/asyncapi.yaml`** — AsyncAPI 3.0 contract for `iam-user-events`: channel, all five outbound message types, Glue wire-format trait, per-event payload schemas, the downstream fan-out queues — plus, separately, the two events this service *consumes* (`TenantOffboarded` on `iam.tenant.events`, produced by the Realm Provisioner; `DelegationEnded` on `iam.delegation.events`, produced by iam-delegation). Every message and operation carries a `components.tags` entry, `published` or `consumed`, so the two directions are never ambiguous in the spec itself.
- **`api/embed.go`** — `//go:embed asyncapi.yaml` → `AsyncAPISpec []byte`. `GET /asyncapi`/`GET /asyncapi.yaml` serve this compiled-in value; they used to `os.ReadFile` the file at runtime, which 500'd in the real deployed pod because the Dockerfile's distroless final stage copies only the compiled binaries, never the source tree.
- **`internal/glueformat/glueformat.go`** — the AWS Glue Schema Registry wire-format header (`PrependHeader`/`StripHeader`, 18 bytes: `[0x03][0x00][16-byte schema version UUID]`) behind the publish-side `eventbus.GlueCodec`. Inbound consumers decode with platform-events' own `events.GlueDecodeCodec` (the local `DecodeCodec` was removed); `test/unit/glueformat` pins the `PrependHeader` → `GlueDecodeCodec` round trip.
- **`internal/adapter/outbound/eventbus/codec.go`** — `GlueCodec` (prepends the `glueformat` header, pre-fetches schema version IDs at startup keyed by the event type string directly — no `GlueSchemaName` translation, event type IS the Glue schema name) implements platform-events' `events.Codec` directly (no local `Codec` interface). The no-op case uses platform-events' own `events.NoopCodec` directly — this package does not define its own duplicate (removed; see CHANGELOG). Injected via `events.WithCodec` into the SNS publisher (`cmd/server/wiring.go`'s `buildSNSPublisher`) — used only at SNS-publish time, never at outbox-enqueue time.
- **`internal/adapter/outbound/eventbus/validating_codec.go`** — `ValidatingCodec` (type-aliased as `SchemaValidator` for the pre-existing name) validates the JSON payload against the registered JSON Schema, then delegates to `inner` (always `events.NoopCodec{}` at enqueue time — this is a schema check, not a wire-format encode). Returns an error for any unregistered event type (fail-closed). All 5 domain event types are registered via `eventschema.ByEventType`, compiled once at construction. `NewSchemaValidator()` is sugar for `NewValidatingCodec(events.NoopCodec{})` — the production enqueue-time constructor.
- **`internal/adapter/outbound/eventbus/publisher.go`** — `Publisher` implementing `port.EventPublisher`; takes an `events.Codec` (not a bespoke `Validator` interface — removed), calls `codec.Encode` purely to validate (the returned encoded bytes are discarded, `_, _, err := codec.Encode(...)`), marshals the *original* plain-JSON payload into the envelope, reads the active tx via `port.TxFromContext` (not `postgres.TxFromContext` — same go-arch-lint reason as `glueformat` above), and calls `outbox.Enqueue`. Always stores plain JSON — no wire-format encoding at this stage. **The codec passed to `eventbus.New` here must be the enqueue-time `ValidatingCodec`, never the real `GlueCodec`** — see `main.go`'s `enqueueCodec`/`snsCodec` split. `traceEnvelopeOpts(ctx)` is the single isolated function that reads the active OTel span (gincommon-installed) and returns `events.WithTraceID`/`events.WithCorrelationID` opts — the only place in the package that imports `otel/trace`.
- **`internal/adapter/outbound/metrics/business.go`** — Three-tier Prometheus metrics (Enterprise Platform Observability Standard), every collector built by platform-gincommon: Tier 1/2 from the Platform Observability Registry via `gincommon.NewSharedCounterVec` (`DuplicateMessages` = `platform_duplicate_messages_total`, `RLSViolations` = `iam_rls_violations_total` — record via `AddRLSViolations`, which maps unknown `violation_type`s to `other`), Tier 3 via `gincommon.NewCounterVec`/`NewGauge` (enforce the `iam_user_profile_` prefix): `UsersProvisioned`, `UsersDeleted`, `AvailabilityChanges`, `SignaturesUploaded`, `SignaturesDeleted`, `StaleIdpSyncSkipped`, `ProvisionalUsersStale`, `SignatureErasurePending`, `SignatureErasurePendingStale`, `SignatureErasureFailed`, `ProcessedEventsDuplicates` (authoritative until the Proposed Tier 1 name is ratified), `UnknownEventAcknowledged` (its `event_type` label is capped by `consumer/dedup.go`'s `unknownTypeLabel`: the first 20 well-formed types keep their name, the rest and malformed ones become `other`), `CacheHits{operation}` and `CacheMisses{operation}` (Valkey read outcomes labelled by key-prefix: user/llmctx/sig/llmprefs/notif — incremented via `port.CacheObserver` wired as `cacheObs{}` in `cmd/server/main.go`). `RecordCacheHit`/`RecordCacheMiss` are exported functions called by the observer. `Register()` is a no-op until gincommon's identity is set (call after `ObservabilityMiddlewares`, before `events.InitMetrics`). The consumer-lifecycle `platform_messages_*` counters are NOT registered here — platform-events' SQS consumer records them (`queue` = SQS queue name). Tests: one identity per binary via `fixtures.InitMetrics()`.
- **`internal/adapter/outbound/postgres/db.go`** — DSN assembly, pool config helpers, `TxRunner`, `withPool`, `wrapConnErr`. `isNoRows(err)` wraps `pgx.ErrNoRows` (pgcommon does not re-export it); `isDBUnavailable(err)` classifies availability failures entirely through pgcommon helpers (`IsConnectionException`, `IsInsufficientResources`, `IsOperatorIntervention`, `IsQueryCanceled` — statement timeout, `IsLockNotAvailable` — 55P03 lock timeout, `IsSystemError`, `IsPoolClosed`) → `ErrDependencyUnavailable` (503). `DSNFromEnv` is `pgcommon.ConfigFromEnv().DSN` verbatim: `PG_STATEMENT_TIMEOUT`/`PG_LOCK_TIMEOUT` are pgcommon's `Config.StatementTimeout`/`LockTimeout`, applied per transaction with `SET LOCAL` (holds behind PgBouncer) — there is no DSN-option statement timeout. `MigrationDSNFromEnv` is `pgcommon.MigrationDSNFromEnv` (no timeout on migrations). `SystemPoolConfig` copies `ConfigFromEnv`, forces `PGBouncerMode`, sets `PoolName = SystemPoolName` (`"system"`, so `platform_db_*` series don't collide with the app pool's `"default"`) and zeroes `MinConns` unless `PG_MIN_CONNS` is set. The pgx import is isolated to this package; no direct puddle import.
- **`test/fixtures/outbox_publisher.go`** — test-only `EventPublisher` impl that calls `outbox.Enqueue` directly **without** `ValidatingCodec` schema validation; moved out of the production `postgres/` package so production code cannot accidentally use it. Production wiring always uses `eventbusadapter.New("iam-user-profile", enqueueCodec)` with `ValidatingCodec`.
- **`internal/adapter/inbound/consumer/dedup.go`** — `withDedup` wraps a handler in platform-events' `inbox.Handler` (check → handle → record only on success; a non-UUID envelope id is returned as an error → retried, then forwarded to the DLQ by `events.WithDLQForwarding`) over a `countingLedger` that also bumps `ProcessedEventsDuplicates{consumer}`; `ackUnknown` (forward-compat for unwired types: logs, increments `UnknownEventAcknowledged{consumer, event_type}`, returns nil so the inbox records it); `newSQSConsumer` builds the platform-events SQS consumer with `events.GlueDecodeCodec` and `events.WithDLQForwarding(dlq)` — malformed messages and messages still failing at `SQS_MAX_RECEIVE_COUNT` (4, below the queues' RedrivePolicy 5) are forwarded to the DLQ (or an `idleConsumer` when `QueueURL` is empty). `RequireDLQ` is the startup preflight `main.go` runs per configured queue: no usable RedrivePolicy aborts startup, a transient resolution error is only logged. The `events.DLQPublisher` is `events.NewSQSDLQPublisherWithClient` over the shared SQS client. The `inbox.Store`s (one per `domain.ProcessedEventsConsumer`) are built in `main.go` and pruned by `runMaintenanceSweep` via `Store.Prune`.
- **`internal/adapter/inbound/consumer/user_event_consumer.go`** — `UserEventConsumer{scrubber, log, handle}`; `Handle(ctx, env)` runs the inbox-wrapped `dispatch`: `TenantOffboarded` → `handleTenantOffboarded` (`ProvisioningService.ScrubTenant`), anything else → `ackUnknown`. `New(client, sqsEnv, log, dlq events.DLQPublisher, ledger inbox.Ledger, scrubber)` builds the consumer from `eventcfg.SQSConfigEnv` (`config.LoadSQS()`); the delegation consumer reuses the same env with only `QueueURL` overridden.
- **`internal/adapter/outbound/valkey/cache.go`** — cache implementation (go-redis/v9). `Invalidate` writes a 60 s tombstone (`tombstoneTTL`) that `Get`/`MGet` treat as a miss; `Fill` is `SETNX`; `Refresh` replaces an entry unless tombstoned (atomic Lua — upgrading to a richer projection); `WithObserver(port.CacheObserver)` wires optional hit/miss metrics (call in `cmd/server/main.go` after `metrics.Register()`); `keyOp(key)` extracts the key-prefix label for the observer. Default `PoolSize=20` is explicit (go-redis would otherwise silently use undocumented defaults). Services must use `Fill` for read-through back-fill and `Invalidate` after commit, never `Set`/`Delete` (`Delete` is for corrupt entries and locks only), or a concurrent reader can re-cache pre-write data (LLD rev 0.63).
- **`pkg/requestctx/context.go`** — typed `RequestContext{UserID, TenantID uuid.UUID; Roles []string; ClientIP, UserAgent string}`, `HasRole()`, `IsAdmin()`.
- **`docs/swagger/`** — generated API spec (checked in); regenerate with `make swag`.
- **`test/postgres/rls_test.go`** — RLS policy enforcement tests (canonical fail-closed cases).
- **`test/fixtures/*.go`** — mock logger, mock cache, test DB bootstrap, floci containers, and `metrics.go` (`InitMetrics()` / `TestObservabilityConfig()`: service `iam-user-profile`, environment `test`, version `0.0.1` — gincommon accepts one identity per process, so every test that builds a router or registers metrics uses this one). Note: `db.go` uses `PGBouncerMode: false` (extended protocol) — tests pass binary JSONB encoding that would fail in production's `PGBouncerMode: true` (simple protocol).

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
- **`docs/observability/`** — Enterprise Platform Observability Standard reference (README, generated `metric-registry.md`, `migration.md`, `runbooks.md`). Adding a metric or alert: follow its "Adding a metric" steps, then `make metrics-inventory`; every alert lives in **both** `deploy/monitoring/app-alerts.yml` and the Helm `prometheusrule.yaml` with a `runbook` annotation.
