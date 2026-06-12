# CLAUDE.md

This file provides guidance to Claude Code when working with the **User Profile Service** (`iam-user-profile`), a Go microservice in the IAM subsystem.

## What This Repo Is

`iam-user-profile` is a **private Go service** (module: `github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile`, Go 1.26.4+) that owns the application-side user record — everything about a user that Keycloak does not own. The service is deployed as a containerized microservice (3–10 replicas, HPA on RPS).

**Key responsibilities:**
- Display identity (name, job title, credentials, timezone, locale)
- Signature reference (S3 object key for approver signatures)
- Availability & OOO status with optional delegate pointer
- LLM preferences (model, writing tone, templates, context documents)
- Notification preferences (channel + urgency per event type)

**Does NOT own:** credentials, JWT issuance, MFA, tenant/department/roles (Keycloak), delegation grants (Org & Membership), audit logs.

**Source of truth for:** `signature_key` (bare S3 object key used by Approver workflow); `GET /users/:id/llm-context` (consumed by RAG & Generation Service for personalized system prompts).

## Common Commands

```bash
make setup           # Copy .env-example → .env (run once before anything else)
make tidy            # go mod tidy
make fmt             # go fmt ./...
make vet             # go vet ./...
make lint            # golangci-lint
make test            # All tests (unit + postgres integration)
make test-unit       # Unit tests only
make test-postgres   # Postgres + RLS integration tests (via testcontainers)
make test-e2e        # End-to-end tests
make test-smoke      # Smoke tests (requires live services)
make race            # All tests with -race flag
make build           # Compile to bin/iam-user-profile
make cover           # Coverage HTML report (measures ./internal/... ./pkg/...)
make cover-func      # Coverage summary by function (terminal)
make ci              # tidy + vet + lint + test-ci + build (full CI pipeline)
make docker-up       # Start PostgreSQL + Redis
make docker-down     # Stop containers
make clean           # Remove bin/ artefacts
```

To run a single test:
```bash
go test ./test/unit/user_service/... -run TestUserUpdate -v
go test ./test/postgres/... -run TestRLSPolicyEnforcement -v
```

**Coverage note:** tests live under `test/` (separate package tree). Always use `-coverpkg=./internal/...,./pkg/...` when measuring; `make cover` handles this correctly.

**Testcontainers note:** Postgres and Redis integration tests spin up real containers via `testcontainers-go`. Docker must be running. Pass `-short` to skip integration tests without Docker.

## Architecture

Clean Architecture — dependencies point inward; outer layers never import inner layers.

```
iam-user-profile/
├── cmd/
│   └── server/
│       └── main.go                    # composition root (wiring)
├── internal/
│   ├── core/
│   │   ├── domain/                    # entities, value objects, domain errors (no external deps)
│   │   │   ├── user.go                # User, UserStatus, UserID, TenantID
│   │   │   ├── availability.go        # Availability, AvailabilityStatus
│   │   │   ├── llm_preferences.go     # LLMPreferences
│   │   │   ├── notification_prefs.go  # NotificationPreference, UrgencyThreshold
│   │   │   ├── llm_context.go         # LLMContext (composed read model)
│   │   │   ├── events.go              # DomainEvent payload types
│   │   │   └── errors.go              # ErrUserNotFound, ErrConflict, ...
│   │   ├── port/                      # interfaces required by the core
│   │   │   ├── user_repository.go
│   │   │   ├── availability_repository.go
│   │   │   ├── preferences_repository.go
│   │   │   ├── cache.go               # Valkey interface
│   │   │   ├── object_store.go        # S3 signature put/presign
│   │   │   └── event_publisher.go
│   │   └── service/                   # use cases
│   │       ├── user_service.go
│   │       ├── availability_service.go
│   │       ├── preferences_service.go
│   │       ├── llm_context_service.go
│   │       └── provisioning_service.go
│   └── adapter/
│       ├── inbound/
│       │   ├── http/                  # Gin handlers, DTOs, route registration
│       │   │   ├── user_handler.go
│       │   │   ├── availability_handler.go
│       │   │   ├── preferences_handler.go
│       │   │   ├── llm_context_handler.go
│       │   │   ├── signature_handler.go
│       │   │   └── dto.go
│       │   └── consumer/              # SQS consumer (wired, empty subscription at MVP)
│       │       └── user_event_consumer.go
│       └── outbound/
│           ├── postgres/              # repository impls + migrations/
│           ├── valkey/                # cache impl (go-redis/v9)
│           ├── eventbus/              # SNS publisher + outbox runner
│           └── s3/                    # signature object store (aws-sdk-go-v2)
├── api/
│   └── openapi.yaml                   # OpenAPI 3 spec (source of truth for contracts)
├── deploy/helm/                       # Helm chart + values-{dev,staging,prod}.yaml
├── test/
│   ├── unit/                          # fast unit tests (mocks, no Docker)
│   ├── postgres/                      # RLS + DB integration (testcontainers)
│   ├── integration/                   # cross-layer tests
│   ├── e2e/                           # end-to-end
│   ├── smoke/                         # live services
│   └── fixtures/                      # shared test helpers
├── Dockerfile  docker-compose.yml  Makefile  go.mod  .golangci.yml
```

### Shared library dependencies

```go
require (
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon  v1.2.0
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events     v1.2.0
    github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon   v1.1.1
)
```

- `platform-gincommon` — HTTP middleware, logging (Zap), tracing (OTel OTLP)
- `platform-pgcommon` — PostgreSQL pool (`pgx/v5`), RLS GUC injection, migrations, error helpers
- `platform-events` — transactional outbox, SNS publisher, SQS consumer (forward-compat, empty subscription at MVP)

**Not a dependency:** `iam-keycloakclient` (User Profile never calls Keycloak Admin API).

### Dependency rules (enforced in CI via `go-arch-lint`)

- `core/domain` imports nothing outside itself
- `core/port` imports only `core/domain`
- `core/service` imports only `core/domain` and `core/port`
- `adapter/*` implements `core/port`; nothing in `core/` imports `adapter/`

## Key Files to Know

- **`cmd/server/main.go`** — wiring, pool setup, middleware config, graceful shutdown.
- **`internal/core/domain/*.go`** — entities, no business logic, no external deps.
- **`internal/core/service/*.go`** — use cases, validation, event building.
- **`internal/adapter/inbound/http/*.go`** — Gin handlers, DTOs, authorization checks.
- **`internal/adapter/outbound/postgres/*.go`** — repositories, `RunInTx` wrapping, migrations.
- **`internal/adapter/outbound/valkey/*.go`** — cache implementation.
- **`internal/adapter/outbound/eventbus/*.go`** — SNS publisher, outbox runner wiring.
- **`api/openapi.yaml`** — API contract (source of truth for request/response shapes).
- **`test/postgres/rls_test.go`** — RLS policy enforcement tests (canonical fail-closed cases).
- **`test/fixtures/*.go`** — mock logger, mock cache, test DB bootstrap.

## See Also

Detailed reference docs in `.claude/`:
- [Database Schema](database.md) — tables, RLS, pool config, migrations, triggers
- [API, Caching & Events](api-and-events.md) — endpoints, cache keys, event types
- [Request Flows & Concurrency](flows-and-concurrency.md) — provisioning, OOO, GDPR, optimistic locking
- [Operations](operations.md) — security, observability, configuration, CI/CD
- [Development Guide](development-guide.md) — design decisions, extending, workflow, troubleshooting, error codes
