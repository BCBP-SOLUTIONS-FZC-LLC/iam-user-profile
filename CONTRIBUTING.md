# Contributing

This is an internal IAM microservice for the XpertPMS platform. This guide covers development setup, how to extend the service, test requirements, and the PR process.

## Prerequisites

- Go 1.26.11+ (matches `go.mod`)
- Docker (required for PostgreSQL + Valkey integration tests via `testcontainers-go`)
- `golangci-lint` and `swag` are managed as Go tools — no separate install needed
- `GOPRIVATE=github.com/BCBP-SOLUTIONS-FZC-LLC/*` (private module access)

## Development setup

```bash
git clone https://github.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile
cd iam-user-profile
make setup      # copies .env-example → .env and installs .githooks/pre-commit
make tidy       # go mod tidy
make docker-up  # start PostgreSQL + PgBouncer + Valkey + floci
make lint       # verify linter passes
make test       # run all tests (requires Docker)
make run        # start the server on :8080
```

To run only unit tests (no Docker required):

```bash
make test-unit
```

`make setup` installs `.githooks/pre-commit`, which runs `make tidy`, `fmt-check`, `lint`, and `swag-check` before every commit. Re-run `make install-hooks` any time `.githooks/pre-commit` changes.

## Project layout

```
cmd/server/          ← Composition root — wiring, pool setup, router registration
internal/
  core/domain/       ← Entities, value objects, domain errors (no external deps)
  core/port/         ← Interfaces required by the core (repository, cache, event publisher, …)
  core/service/      ← Use cases + pure input validators
  adapter/inbound/
    http/            ← Gin handlers, DTOs, middleware, dev tools (AsyncAPI viewer, Swagger theme)
    consumer/        ← SQS consumer (wired, empty subscription at MVP)
  adapter/outbound/
    postgres/        ← Repository implementations + golang-migrate SQL migrations
    valkey/          ← Cache adapter (go-redis/v9)
    eventbus/        ← SNS publisher + GlueCodec / NoopCodec
    s3/              ← Signature object store (aws-sdk-go-v2)
    metrics/         ← Custom Prometheus counters/histograms
pkg/requestctx/      ← Typed RequestContext (UserID, TenantID, Roles, ClientIP, UserAgent)
api/asyncapi.yaml    ← AsyncAPI 3.0 events contract (iam.user.events SNS topic)
docs/swagger/        ← Auto-generated OpenAPI spec (make swag)
test/                ← All tests live here, not beside production code
```

**Dependency rule:** `domain` ← `port` ← `service` ← `adapter` ← `cmd`. Nothing in `core/` may import `adapter/`. Enforced in CI by `go-arch-lint`.

For full layout details see [CLAUDE.md](.claude/CLAUDE.md) and [ARCHITECTURE.md](ARCHITECTURE.md).

## Extending the service

### Adding a new domain entity or value object

1. Add the type to `internal/core/domain/` — no external imports allowed.
2. Add a corresponding `New*` constructor and any `Validate*` helpers to `internal/core/service/validator.go`.
3. Add unit tests in `test/unit/domain/` and `test/unit/validator/`.

### Adding a new use case (service method)

1. Add the method signature to the relevant interface in `internal/core/port/` if it introduces a new repository or outbound capability.
2. Implement the method in `internal/core/service/`.
3. Add the handler in `internal/adapter/inbound/http/` — wire it in `cmd/server/main.go`.
4. Add unit tests in `test/unit/<service_name>/`; add integration coverage in `test/integration/` if it involves cross-layer behaviour.

### Adding a new HTTP endpoint

1. Add the Swaggo annotation comment above the handler function (see existing handlers for the pattern).
2. Register the route in `cmd/server/main.go` after writing the handler.
3. Run `make swag` and commit the updated `docs/swagger/` output.
4. Update the API overview table in `README.md`.

### Adding a new repository migration

1. Add `NNNN_description.up.sql` and `NNNN_description.down.sql` to `internal/adapter/outbound/postgres/migrations/`. **Numbering is monotonic** — `000001_schema` is the entire schema, a single consolidated file: this service has never been deployed, so changes are folded into it rather than added as new files. Once any environment has applied it, the next change becomes `000002` (expand/contract, see below). Never reuse a number and never re-order existing ones once any environment has applied them.
2. The embedded FS is recompiled on next build — no code changes needed.
3. Verify: `make docker-up && make run` (migrations run automatically at startup).
4. Add or update RLS policy tests in `test/postgres/rls_test.go` if the migration touches tenant-scoped tables.
5. If the migration adds a new column that repositories read, update `scanUser` (or the equivalent scan helper) — pgx will error on `Scan` count mismatch otherwise.
6. If the column is nullable and the domain struct field is a value type (e.g. `string`), scan through a pointer (`*string`) and copy into the struct only when non-nil — mirroring the `job_title` pattern in `000001_schema.up.sql`.
7. **New indexes on tenant tables MUST use `CREATE INDEX CONCURRENTLY`** (LLD §11 rolling-deploy safety). Plain `CREATE INDEX` takes an `AccessExclusiveLock` on the table and will stall writes on large tables. `CONCURRENTLY` requires the statement to run **outside a transaction**, so the migration must not be wrapped in `BEGIN/COMMIT` (golang-migrate handles this when the SQL file contains no explicit transaction). Note: `CONCURRENTLY` cannot be used inside `CREATE TABLE`; only for stand-alone `CREATE INDEX`.

### Adding a new domain event type

1. Add the payload struct to `internal/core/domain/events.go`.
2. Build the event in the relevant service method and pass it to `port.EventPublisher.Publish`.
3. Register the new Glue schema name in `internal/adapter/outbound/eventbus/codec.go` (`knownTypes`).
4. Add the message and payload schema to `api/asyncapi.yaml`. Run `make extract-schemas` to derive the JSON Schema file in `internal/eventschema/` and commit it alongside. Confirm the AsyncAPI viewer renders it correctly: `make run` then open `http://localhost:8080/asyncapi`.
5. Update the event table in `README.md § Subscribing to SNS events`.

### Adding a new environment variable

1. Add it to `.env-example` with an inline comment explaining purpose and accepted values.
2. Add a `validateRequiredEnv` entry in `cmd/server/main.go` if it is required at startup.
3. Update the Environment variables table in `README.md`.

## Testing requirements

| Layer | Location | Docker | Notes |
|-------|----------|--------|-------|
| Unit | `test/unit/` | No | Fully isolated; mock all dependencies |
| PostgreSQL / RLS | `test/postgres/` | Yes | Real Postgres via testcontainers; covers RLS policy enforcement |
| Integration | `test/integration/` | Yes | Cross-layer tests (handler → service → repository) |
| E2E | `test/e2e/` | Yes | Full request flows against a live stack |
| Smoke | `.github/scripts/smoke-tests.sh` (invoked by `make test-smoke`) | — | HTTP-level probes against a running `APP_URL`; not a Go test suite |

All unit tests must pass without Docker (`make test-unit`). PostgreSQL and integration tests spin up real containers automatically.

Run the race detector before submitting a PR (`make ci` does this automatically via `test-ci`):

```bash
make race
```

### Coverage gate

CI enforces a **single global statement-coverage gate of ≥ 95 %** on the merged
`coverage.out` (from the unit + postgres + integration suites). The gate lives in
`.github/scripts/coverage-gate.sh` and runs as part of the `validate-test` workflow.

```bash
make cover-func   # per-function summary in terminal
make cover        # HTML report
```

Coverage is measured over `./internal/...` and `./pkg/...` only (see `COVER_PKG_LIST` in
the Makefile). No per-package thresholds are configured — aim for meaningful coverage
where it matters (validators, RLS-guarded repositories, publisher paths) rather than
chasing 100 % on trivial code.

### Testcontainers note

Postgres and Valkey integration tests spin up real containers. Docker must be running. Pass `-short` to skip them without Docker:

```bash
go test -short ./...
```

### PgBouncer protocol note

`test/fixtures/db.go` uses `PGBouncerMode: false` (extended protocol). Tests therefore pass binary JSONB parameters that would be rejected in production's `PGBouncerMode: true` (simple protocol). When adding repository tests that write JSONB columns, pre-serialise the value via `json.Marshal` before passing to pgx — matching what the production repository implementations do.

## Linting

```bash
make lint
```

The lint config (`.golangci.yml`) enforces `unparam`, `revive`, and other rules. All exported symbols in `pkg/` must have godoc comments. Add a package doc comment to every new package.

## Documentation update checklist

When your change touches a public contract or internal data flow, update the following:

| What changed | Documents to update |
|---|---|
| New HTTP endpoint | README.md API overview table · `cmd/server/swagger_info.go` tag · run `make swag` |
| New domain event type | `api/asyncapi.yaml` · run `make extract-schemas` and commit `internal/eventschema/` · README.md event table · ARCHITECTURE.md if the flow diagram changes |
| New environment variable | `.env-example` (inline comment) · README.md Environment variables table · `.claude/CLAUDE.md` |
| New repository migration | `CHANGELOG.md` `[Unreleased]` with short schema change description |
| Changed request/write flow | `ARCHITECTURE.md` sequence diagram + `docs/architecture/mermaid/` source `.mmd` file |
| New or renamed package | `ARCHITECTURE.md` layer model + `docs/architecture/mermaid/layer-model.mmd` |
| New test layer or fixture | `test/fixtures/` godoc comment + `README.md § Testing` if the pattern is new |

## Cross-service contract notes

### Parsing error responses from this service

All error responses use `Content-Type: application/problem+json` with **camelCase** JSON keys (`errorCode`, `traceId`, `validationErrors`). Any service that calls this service's HTTP endpoints must use `platform-gincommon/v2`'s `FromResponse` to parse errors — never a hand-rolled struct with snake_case tags (`json:"code"`, `json:"trace_id"`), which silently receives empty strings on the camelCase wire format:

```go
import "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/problem"

if resp.StatusCode >= 400 {
    p, err := problem.FromResponse(resp)
    if err == nil {
        // Branch on p.ErrorCode ("VERSION_CONFLICT", "USER_NOT_FOUND", …)
        // Never branch on p.Title or p.Detail — human-readable and may change.
    }
}
```

On `409 VERSION_CONFLICT` from `PUT /internal/users/:id/availability`: re-`GET` the resource to obtain the current `record_version`, then retry the write once. On `503 DEPENDENCY_UNAVAILABLE`: apply exponential backoff before retrying.

### `phone` field visibility

`phone` is **omitted** (not `null`) from `GET /users/:id` and `POST /users:batch` responses when the caller is not the subject user and does not hold `tenant_admin` or `tenant_owner`. Frontend components that render colleague profiles must treat a missing `phone` key as a permission-gated response, not a data error.

### `delegate_user_id` field name

The delegate field uses the key `delegate_user_id` on **both** transport paths — HTTP response bodies (`GET /users/:id/availability`, `PUT /users/:id/availability`) and `UserAvailabilityChanged` SNS event payloads. The database column is `delegate_user_id` too (renamed from `delegate_id` by migration `000002`). `delegate_id` survives only as a deprecated alias on the `PUT …/availability` body and the `DELETE …/availability/delegate` query, and in iam-delegation's `DelegationEnded` payload, because iam-delegation still sends it.

## Branch naming

Feature branches follow one of these forms:

- `feat/<short-topic>` — new capability
- `fix/<short-topic>` — bug fix
- `docs/<short-topic>` — documentation-only change
- `chore/<short-topic>` — dependencies, tooling, CI, refactors with no behavioural change

Base new branches off the latest `main`. Long-running integration branches (e.g. `develop`)
are used only for coordinated multi-service work — check with the maintainers before
targeting anything other than `main`.

## Pull request checklist

- [ ] `make ci` passes locally — runs `tidy` + `fmt-check` + `vet` + `lint` + `arch-lint` + `test-ci` (which includes `-race`) + `build`, mirroring CI exactly
- [ ] **`make race` passes with zero data races detected** — CI blocks merging if any race is found
- [ ] New exported symbols have godoc comments
- [ ] New behaviour is covered by tests in the appropriate layer (`test/unit/`, `test/postgres/`, `test/integration/`)
- [ ] `make swag-check` passes (or `make swag` run and `docs/swagger/` committed) if any handler annotation changed
- [ ] `CHANGELOG.md` `[Unreleased]` section updated
- [ ] Documentation update checklist above reviewed — relevant docs updated
- [ ] No new cross-tenant data paths — RLS policy tests added or updated in `test/postgres/rls_test.go` if applicable

## Commit style

Use a short imperative subject line (≤ 72 chars). Reference the area:

```
fix(availability): return 409 instead of 500 on optimistic lock conflict
feat(llm-prefs): add writing_tone validation for conversational value
feat(asyncapi): add search highlighting to viewer
docs: update Environment variables table for OOO_SWEEP_INTERVAL_SECONDS
test(rls): add cross-tenant batch read isolation case
fix(eventbus): pre-serialise JSONB payload for PgBouncer simple protocol
```

## Deployment

This service is designed to run as a containerised microservice (3–10 replicas, HPA on CPU/memory utilization with RPS as an optional third metric) — not yet deployed to any live environment (see `VERSIONING.md`). Releases are handled via the CI/CD pipeline:

**On push to `main`:**
1. `validate-test` (race detector + single global ≥ 95 % coverage gate) and `validate-quality` (fmt/tidy/vet/lint/vuln/mod-verify) run in parallel.
2. Docker image is built (multi-platform, `linux/amd64` + `linux/arm64`) with layers cached in GHA + GHCR registry cache.
3. Trivy CVE scan and smoke tests (via `.github/scripts/smoke-tests.sh` against the built image) run in parallel, gated on `validate-test` + `build-image`.
4. On success the image is pushed to GHCR and signed with Cosign keyless signing.
5. The Helm chart in `deploy/helm/` is applied by the platform CD pipeline.

**On `v*` tag (release):** validate → build binary (`iam-user-profile_{version}_{os}_{arch}`) → docker (CVE scan + SBOM + Cosign sign) → GitHub Release with `checksums.txt`, CycloneDX SBOM, and SLSA provenance. Schema registry jobs register event schemas to AWS Glue via `schema-gov register`.

The image tag for push events is the Git SHA; release images are also tagged with semver (`vMAJOR.MINOR.PATCH`, `vMAJOR.MINOR`, `vMAJOR`, and `latest` for stable releases). Notify the platform team on Slack if a migration or breaking env-var change requires coordinated rollout.
