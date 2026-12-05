# CLAUDE.md

This file provides guidance to Claude Code when working with the **User Profile Service** (`iam-user-profile`), a Go microservice in the IAM subsystem.

## What This Repo Is

`iam-user-profile` is a **private Go service** (module: `github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile`, Go 1.26.11+) that owns the application-side user record — everything about a user that Keycloak does not own. It is designed to run as a containerized microservice (3–10 replicas, HPA on CPU/memory utilization with RPS as an optional third metric) but has not yet been deployed to any live environment (`v0.1.0` is the only Git tag pushed so far — see `VERSIONING.md`).

**Key responsibilities:**
- Display identity (name, job title, credentials, timezone, locale)
- Signature reference (S3 object key for approver signatures)
- Availability & OOO status with optional delegate pointer
- LLM preferences (model, writing tone, templates, context documents)
- Notification preferences (channel + urgency per event type)

**Does NOT own:** credentials, JWT issuance, MFA, tenant/department/roles (Keycloak), delegation grants (Delegation Service — `iam-delegation`), audit logs.

**Source of truth for:** `signature_key` (bare S3 object key used by Approver workflow); `GET /internal/users/:id/llm-context` (consumed by RAG & Generation Service as `iam-system`, and by the llm-workers Temporal workers as the `llm-system` principal — the only route that principal may call, LLD rev 0.76).

## Common Commands

```bash
make setup           # Copy .env-example → .env if missing + install .githooks/pre-commit and pre-push (run once before anything else)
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
make install-hooks   # Copy .githooks/pre-commit and pre-push into .git/hooks
make trivy           # Build Docker image (linux/amd64) + Trivy CVE scan (CRITICAL/HIGH/UNKNOWN, ignore-unfixed); skip with SKIP_TRIVY=1 or --no-verify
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

## Claude Code configuration

`.claude/settings.json` wires two hooks on every `Edit|Write|MultiEdit`:

- **PreToolUse — `guard-invariants.sh`**: blocks nine classes of edit that CI would reject: `.env` edits, modifying a migration already on `origin/main`, session-level RLS GUC, direct `database/sql`/pgxpool construction, SQS/SNS SDK outside `cmd/server/main.go`, `outbox.Enqueue*` outside `eventbus/publisher.go`, `internal/core/*` importing adapters, `"additionalProperties": false` in `internal/eventschema/*.json`, and `DisallowUnknownFields`/`sonic.ConfigStrict` in consumer code.
- **PostToolUse — `gofmt.sh`**: runs `gofmt -w` on every edited `.go` file so `make fmt-check` never fails on Claude's edits.

`.claude/` also contains:
- `hooks/` — the shell scripts above (`guard-invariants.sh`, `gofmt.sh`)
- `skills/preflight/` — `/preflight` skill: runs `fmt-check → vet → lint → arch-lint → metrics-lint` in CI order, stops on first failure
- `agents/arch-reviewer.md` — checks Go file changes against `.go-arch-lint.yml` layer rules
- `agents/schema-auditor.md` — audits AsyncAPI/JSON schema changes for backward-compatibility and Glue registration impact

## Architecture

Clean Architecture — dependencies point inward; outer layers never import inner layers.

See [File Map](file-map.md) for the full annotated directory tree.

### Shared library dependencies

```go
require (
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2  v2.9.0
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2     v2.4.0
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2   v2.2.0
)
```

- `platform-gincommon/v2` — HTTP middleware, logging (Zap), tracing (`InitTracingWithConfig`, `NewSpanTracer` for DB query spans, `NewTracer` for S3/Glue instrumentation scopes), metrics (registry-shared `NewShared*Vec`, Tier 3 `NewCounterVec`/`NewGauge`, `MetricsHandler`), type aliases (`Tx`, `TxOptions`, `ErrNoRows`) so adapters import pgcommon not pgx, **RFC 9457 Problem Details** (`pkg/problem` — `MustType`, `NewError`, `New*Error`, `FromResponse`, `FieldError`; `pkg/gincommon` — `AbortWithProblem`, `BindingError`, `ShouldBindJSON`, `StrictShouldBindJSON`, `PropagateIdentityHeaders`), **span extraction without OTel import** (`SpanRefFromContext(ctx) → SpanRef{TraceID, SpanID}` — use instead of `trace.SpanFromContext`), **Pushgateway for CronJobs** (`PushMetrics(ctx, PushConfig)` — use instead of `prometheus/push`). Import path is `/v2`: `github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon` and `.../pkg/problem`.
- `platform-pgcommon/v2` — PostgreSQL pool (`pgx/v5` under the hood, exposed via type aliases in pgcommon), RLS GUC injection, migrations, error helpers (`IsUniqueViolation`, `IsQueryCanceled`, `IsLockNotAvailable`, `IsSystemError`, `IsPoolClosed`, `IsConnectError`, `IsUnavailable`, `IsInsufficientPrivilege`, `IsRLSViolation`), `MigrationDSNFromEnvStrict`, `ConfigFromEnvWith`. All postgres adapters use `pgcommon.Tx`/`pgcommon.TxOptions`/`pgcommon.ErrNoRows` — **no direct `jackc/pgx/v5` import** in any adapter or port file.
- `platform-events/v2` — transactional outbox (`outbox.Enqueue`, `outbox.EnqueueOrdered`, `outbox.Runner`), SNS publisher, SQS consumers (single-message `NewSQSConsumerWithClient`; batch `NewSQSBatchConsumer` + `inbox.Store.ProcessBatch`), `GlueDecodeCodec` (inbound decode) + `GlueCodec` (outbound encode), `QueueInspector.Stats/Health`, `WithPollObserver`, `SentTimestamp` on `SourceMessage`, DLQ forwarding, `inbox` consumer dedup (TenantOffboarded → ScrubTenant, DelegationEnded → ClearDelegatePointer; other event types acked via `ackUnknown`)

**Not a dependency:** `iam-keycloakclient` (User Profile never calls Keycloak Admin API).

### Dependency rules (enforced in CI via `go-arch-lint`)

- `core/domain` imports nothing outside itself
- `core/port` imports only `core/domain`
- `core/service` imports only `core/domain`, `core/port`, and `pkg/requestctx`
- `adapter/*` implements `core/port`; nothing in `core/` imports `adapter/`
- Finer-grained, within `adapter/`: `adapters_inbound` (`inbound/http`, `inbound/consumer`) and `adapters_outbound` (`outbound/postgres`, `outbound/valkey`, `outbound/eventbus`, `outbound/s3`) may never depend on each other — each adapter reaches shared logic only through `core/port` or a small no-internal-deps leaf package (`eventschema` and `glueformat` for outbound; `api_spec` — the `api/` embed — for inbound; `pkg/txcontext` for both — carries the active `pgcommon.Tx` in context so `eventbus.Publisher.Enqueue` can join the same transaction as the postgres write without importing the postgres package), never through another adapter's package directly. `adapters_inbound` no longer depends on `glueformat` (consumers decode with platform-events' `events.GlueDecodeCodec`). See `.go-arch-lint.yml`.

## Key Files to Know

See [Key Files](key-files.md) for per-file deep notes on wiring decisions, invariants, and non-obvious behavior.

## See Also

Detailed reference docs in `.claude/`:
- [File Map](file-map.md) — full annotated directory tree
- [Key Files](key-files.md) — per-file wiring notes and invariants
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
