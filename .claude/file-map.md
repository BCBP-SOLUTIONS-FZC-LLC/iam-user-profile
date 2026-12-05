# File Map

Complete directory layout with per-file annotations.

```
iam-user-profile/
├── api/
│   ├── asyncapi.yaml                  # AsyncAPI 3.0 spec — iam.user.events SNS channel (5 published events) + Glue schemas, plus the two consumed messages (TenantOffboarded, DelegationEnded); every message/operation tagged `published` or `consumed`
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
│   │   │   ├── tx_runner.go           # TxRunner interface — RunInTx(ctx, fn) only; no pgx import (core/port must not import vendor packages); tx is stored/retrieved via pkg/txcontext (pgcommon.Tx) so eventbus.Publisher can join the same transaction without port importing pgx or adapters importing each other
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
│       │   │   ├── availability_handler.go # incl. internal PUT /internal/users/:id/availability + DELETE …/availability/delegate[?delegate_user_id=] (conditional clear)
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
│           │   └── cache.go               # go-redis/v9; WithObserver(port.CacheObserver) for hit/miss metrics
│           ├── s3/                    # signature object store (aws-sdk-go-v2)
│           │   └── object_store.go
│           └── metrics/               # every collector built by platform-gincommon (registry NewShared*Vec for Tier 1/2, NewCounterVec/NewGauge for Tier 3)
│               ├── business.go            # Register / registerShared / registerServiceMetrics / prewarm, AddRLSViolations
│               └── standard_test.go       # TestStandard_LibrariesShareRegistryCollectors — production registration order, no library collector refused, obsregistry.Validate; METRICS_SCRAPE_OUT writes the scrape metricslint uses
├── pkg/
│   ├── requestctx/
│   │   ├── context.go                 # typed RequestContext{UserID, TenantID, Roles, ClientIP, UserAgent}, IsAdmin()
│   │   └── principals.go              # reserved principals: iam-system, llm-system (…00d1), notification-system (…00e1), IsLLMSystem()/IsNotificationSystem()
│   └── txcontext/
│       └── txcontext.go               # WithTx(ctx, pgcommon.Tx) + TxFromContext(ctx) — neutral context carrier for the active DB transaction; allows postgres adapter (writer) and eventbus adapter (enqueuer) to share the same pgcommon.Tx without importing each other (go-arch-lint: adapters_outbound members may not depend on each other)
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
│   ├── helm/                          # Helm chart + values.yaml, values-{dev,staging,prod}.yaml (per-env overrides)
│   │   └── templates/
│   │       ├── _helpers.tpl           # incl. iam-user-profile.metricsService (= APP_NAME) — the `service` label alert rules filter on, never the release fullname; validateProdValues (prod/staging render guard)
│   │       ├── deployment.yaml  service.yaml  serviceaccount.yaml  secret.yaml  pdb.yaml  NOTES.txt
│   │       ├── hpa.yaml               # CPU + memory; optional Pods RPS metric when autoscaling.targetRPSPerReplica > 0 (needs prometheus-adapter — no fallback, an unavailable metric blocks scale-down)
│   │       ├── networkpolicy.yaml     # gateway + Prometheus ingress, networkPolicy.internalCallers allow-list (never podSelector {}), llmWorkersCaller peer (fails on empty selector), egress incl. httpEgressPorts
│   │       ├── prometheusrule.yaml    # 18 alert rules (also in deploy/monitoring/app-alerts.yml)
│   │       ├── servicemonitor.yaml    # scrapes the metrics port; honorLabels keeps the app's `service` label
│   │       ├── httproute.yaml         # Gateway API HTTPRoute (ingress.type: HTTPRoute — Envoy Gateway); ingress.blockedPathPrefixes (/api/v1/internal) matched with no backend
│   │       ├── ingress.yaml           # classic Ingress alternative (ingress.type)
│   │       ├── securitypolicy.yaml    # Envoy Gateway SecurityPolicy (CORS only; mergeType StrategicMerge keeps the gateway's JWT + ext_authz — EG ≥ v1.8)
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
