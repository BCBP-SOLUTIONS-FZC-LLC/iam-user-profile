# -----------------------------
# CONFIG
# -----------------------------
-include .env

APP_NAME      ?= iam-user-profile
APP_ENV       ?= dev
GO            ?= go
BUILD_VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

# Private modules — resolved via SSH (git@github.com:) using the global URL rewrite.
# No tokens needed; requires an SSH key registered with github.com/BCBP-SOLUTIONS-FZC-LLC.
export GOPRIVATE  ?= github.com/BCBP-SOLUTIONS-FZC-LLC/*
export GONOSUMDB  ?= github.com/BCBP-SOLUTIONS-FZC-LLC/*

export APP_NAME APP_ENV BUILD_VERSION

# Test package groups (explicit to handle per-group build tags cleanly)
TEST_UNIT_PKGS     := ./test/unit/...
TEST_POSTGRES_PKGS := ./test/postgres/...
TEST_INT_PKGS      := ./test/integration/...
TEST_E2E_PKGS      := ./test/e2e/...

# White-box (package-internal) tests that need no Docker.
# Included in unit runs and coverage but kept separate so they build cleanly.
# White-box tests next to the code. All of ./internal and ./cmd: a hand-kept
# list had silently left out the consumer, metrics and both cmd packages, so
# their tests (consumer DLQ/dedup, Pushgateway push, startup env checks)
# never ran in CI.
TEST_INTERNAL_PKGS := ./internal/... ./cmd/...

# Source packages measured for coverage (excludes test helpers and cmd).
# Uses tr+sed instead of paste -sd, because macOS BSD paste rejects combined flags.
COVER_PKG_LIST := $(shell $(GO) list ./internal/... ./pkg/... | tr '\n' ',' | sed 's/,$$//')

# Every build tag a test file here declares (integration: test/integration + test/postgres, e2e: test/e2e). vet and lint run a
# second pass with all of them — CI's quality gate calls `make vet` /
# `make lint`, so without it the tagged test files were never checked.
ALL_TEST_TAGS := integration,e2e

# -----------------------------
# SETUP
# -----------------------------

.PHONY: setup
setup:
	@test -f .env || cp .env-example .env
	@mkdir -p .git/hooks
	@cp .githooks/pre-commit .git/hooks/pre-commit
	@chmod +x .git/hooks/pre-commit
	@cp .githooks/pre-push .git/hooks/pre-push
	@chmod +x .git/hooks/pre-push
	@echo "Environment ready (.env)"

.PHONY: help
help:
	@echo "Available commands:"
	@echo "  make setup           - copy .env-example to .env if missing; install .githooks/pre-commit"
	@echo "  make tidy            - go mod tidy"
	@echo "  make fmt             - go fmt ./..."
	@echo "  make vet             - go vet (default build + every test build tag)"
	@echo "  make lint            - run golangci-lint (default build + every test build tag)"
	@echo "  make arch-lint       - run go-arch-lint against .go-arch-lint.yml"
	@echo "  make metrics-lint    - observability standard: collector naming, ratification, metricslint on a real scrape"
	@echo "  make metrics-inventory - regenerate docs/observability/metric-registry.md"
	@echo "  make test            - unit + postgres + integration tests (requires Docker)"
	@echo "  make test-ci         - test with race detector + coverage (used in CI)"
	@echo "  make test-unit       - unit tests only (no Docker required)"
	@echo "  make test-postgres   - Postgres + RLS integration tests (requires Docker)"
	@echo "  make test-e2e        - end-to-end tests (requires Docker)"
	@echo "  make test-smoke      - smoke tests against a running APP_URL (via .github/scripts/smoke-tests.sh)"
	@echo "  make race            - all tests with -race flag"
	@echo "  make run             - run the server locally (go run)"
	@echo "  make build           - compile both binaries (server + reconciler) to bin/"
	@echo "  make cover           - coverage profile + open HTML report"
	@echo "  make cover-func      - coverage summary by function"
	@echo "  make ci              - tidy + fmt-check + vet + lint + arch-lint + metrics-lint + test-ci + build"
	@echo "  make docker-up       - start local infra with floci (S3/SNS/SQS/Glue, no token needed)"
	@echo "  make docker-down     - stop local containers"
	@echo "  make docker-reset    - stop local containers and drop their volumes (re-runs scripts/init-db.sql)"
	@echo "  make rls-check       - prove row-level security is enforced on the local stack"
	@echo "  make fmt-check       - verify gofmt formatting (no changes applied)"
	@echo "  make mod-verify      - go mod verify (check module download integrity)"
	@echo "  make vuln-check      - govulncheck on internal and pkg packages"
	@echo "  make extract-schemas  - derive internal/eventschema/*.json from api/asyncapi.yaml"
	@echo "  make swag             - generate Swagger docs from annotations (output: docs/swagger/)"
	@echo "  make swag-check       - fail if Swagger regeneration changes docs/swagger/"
	@echo "  make install-hooks    - install local git hooks (.githooks → .git/hooks)"
	@echo "  make trivy            - build the Docker image and Trivy-scan it (CRITICAL/HIGH/UNKNOWN, fixed only); run by .githooks/pre-push"
	@echo "  make godoc            - serve docs locally via pkgsite (http://localhost:8080)"
	@echo "  make clean            - remove build artefacts"
	@echo "  make pin-base-images  - fetch SHA digests and pin Dockerfile base images"
	@echo ""
	@echo "Schema governance (platform-schemagov 0.4):"
	@echo "  make schema-pull      - pull the schema-gov Docker image"
	@echo "  make schema-validate  - validate AsyncAPI + event schemas — 8 passes (no AWS required)"
	@echo "  make schema-diff      - diff two schema files: CURRENT=<path> PROPOSED=<path>"
	@echo "  make schema-register  - register event schemas to Glue (requires AWS/floci)"
	@echo "  make schema-verify    - pre-deploy check: each produced schema definition registered + AVAILABLE (requires AWS)"
	@echo "  make schema-prune     - dry-run: list orphaned Glue schemas (requires AWS)"

# -----------------------------
# GO BASICS
# -----------------------------


.PHONY: tidy
tidy:
	$(GO) mod tidy

.PHONY: fmt
fmt:
	$(GO) fmt ./...

.PHONY: vet
vet:
	$(GO) vet ./...
	$(GO) vet -tags=$(ALL_TEST_TAGS) ./...

# -----------------------------
# LINT
# -----------------------------

.PHONY: lint
lint:
	@echo "Running linter..."
	$(GO) tool golangci-lint run ./...
	$(GO) tool golangci-lint run --build-tags=$(ALL_TEST_TAGS) ./...

# arch-lint: enforce .go-arch-lint.yml component boundaries — the same script
# CI runs (validate-test.yml).
.PHONY: arch-lint
arch-lint:
	bash .github/scripts/arch-lint.sh

# metrics-lint: the Enterprise Platform Observability Standard checks CI runs
# (docs/observability/README.md): collectors built only with gincommon's
# constructors and named per tier, no Proposed Tier 1 candidate queried by a
# live alert, and platform-gincommon's metricslint over a real /metrics scrape
# (plus metric-name references in deploy/ and docs/, and inventory drift).
.PHONY: metrics-lint
metrics-lint:
	bash .github/scripts/check-metric-naming.sh
	bash .github/scripts/metrics-registry-lint.sh
	bash .github/scripts/metricslint.sh

# metrics-inventory: regenerate docs/observability/metric-registry.md from the
# pinned registry and a real scrape (metrics-lint fails when it is stale).
.PHONY: metrics-inventory
metrics-inventory:
	METRICS_INVENTORY_WRITE=1 bash .github/scripts/metricslint.sh

# -----------------------------
# TESTS
# -----------------------------

# ── Private per-suite targets (run in parallel by test-ci / test) ────────────
# Each writes its own coverage profile so profiles can be merged afterward.

.PHONY: _test-unit
_test-unit: | .coverage
	$(GO) test $(TEST_UNIT_PKGS) $(TEST_INTERNAL_PKGS) \
	  -race -count=1 -timeout 120s \
	  -coverpkg=$(COVER_PKG_LIST) \
	  -coverprofile=.coverage/unit.out

.PHONY: _test-postgres
_test-postgres: | .coverage
	$(GO) test $(TEST_POSTGRES_PKGS) \
	  -tags=integration -race -count=1 -timeout 300s \
	  -coverpkg=$(COVER_PKG_LIST) \
	  -coverprofile=.coverage/postgres.out

.PHONY: _test-integration
_test-integration: | .coverage
	$(GO) test $(TEST_INT_PKGS) \
	  -tags=integration -race -count=1 -timeout 300s \
	  -coverpkg=$(COVER_PKG_LIST) \
	  -coverprofile=.coverage/integration.out

# Merge the three per-suite profiles into a single coverage.out.
# Takes the MAX count per block so any suite covering a block is reflected.
.PHONY: _merge-coverage
_merge-coverage:
	@python3 scripts/merge_coverage.py \
	  .coverage/unit.out .coverage/postgres.out .coverage/integration.out \
	  > coverage.out
	@echo "==> coverage.out merged from all suites (max-count strategy)"

# ── test: parallel run (verbose, no coverage) ─────────────────────────────────
# Runs all three suites concurrently; wall-clock time ≈ slowest suite (~60 s).
.PHONY: test
test:
	$(MAKE) -j3 _test-unit-plain _test-postgres-plain _test-integration-plain

# Verbose, no-coverage variants — used by 'make test' above.
.PHONY: _test-unit-plain _test-postgres-plain _test-integration-plain
_test-unit-plain:
	$(GO) test $(TEST_UNIT_PKGS) $(TEST_INTERNAL_PKGS) \
	  -count=1 -timeout 120s -v
_test-postgres-plain:
	$(GO) test $(TEST_POSTGRES_PKGS) \
	  -tags=integration -count=1 -timeout 300s -v
_test-integration-plain:
	$(GO) test $(TEST_INT_PKGS) \
	  -tags=integration -count=1 -timeout 300s -v

# ── test-ci: parallel + race + coverage (used by CI / 'make ci') ─────────────
# All three suites run concurrently; profiles are merged into coverage.out.
# Wall-clock: ~60 s (was ~120 s sequential).
.PHONY: test-ci
test-ci: | .coverage
	$(MAKE) -j3 _test-unit _test-postgres _test-integration
	$(MAKE) _merge-coverage

# ── test-unit: unit + white-box internal tests (no Docker) ───────────────────
.PHONY: test-unit
test-unit:
	$(GO) test $(TEST_UNIT_PKGS) $(TEST_INTERNAL_PKGS) \
	  -count=1 -timeout 60s -v

.PHONY: test-postgres
test-postgres:
	$(GO) test $(TEST_POSTGRES_PKGS) -tags=integration -count=1 -timeout 300s -v

.PHONY: test-e2e
test-e2e:
	$(GO) test $(TEST_E2E_PKGS) -tags=e2e -count=1 -timeout 300s -v

# trivy: local mirror of ci.yml's "Trivy CVE scan" gate — build the amd64
# image, then fail on CRITICAL/HIGH/UNKNOWN CVEs that have a fix (.trivyignore
# applies automatically). The Dockerfile needs the go_private_token build
# secret: GO_PRIVATE_TOKEN from the environment, else `gh auth token`.
TRIVY_IMAGE ?= iam-user-profile-trivy
GO_PRIVATE_TOKEN ?= $(shell gh auth token 2>/dev/null)
export GO_PRIVATE_TOKEN

.PHONY: trivy
trivy:
	@command -v trivy >/dev/null || { echo "trivy not found (brew install trivy)"; exit 1; }
	@test -n "$$GO_PRIVATE_TOKEN" || { echo "GO_PRIVATE_TOKEN is empty: export it or run 'gh auth login'"; exit 1; }
	docker buildx build --platform linux/amd64 \
	  --load \
	  --secret id=go_private_token,env=GO_PRIVATE_TOKEN \
	  -t $(TRIVY_IMAGE) .
	trivy image --severity CRITICAL,HIGH,UNKNOWN --ignore-unfixed \
	  --ignorefile .trivyignore --exit-code 1 $(TRIVY_IMAGE)

# test-smoke: image size + startup gate checks against the CI-built image.
# Uses .github/scripts/smoke-tests.sh (same script the CI 'smoke' job runs). CI's
# 'smoke' job builds iam-user-profile-ci-test via docker/build-push-action before
# invoking the script; this target does the equivalent build locally first since
# the script itself only inspects/runs an already-loaded image — it never makes
# an HTTP request, so no running deployment or APP_URL is required.
.PHONY: test-smoke
test-smoke:
	@if [ -z "$$GO_PRIVATE_TOKEN" ]; then \
		echo "GO_PRIVATE_TOKEN must be set to a GitHub token with read access to BCBP-SOLUTIONS-FZC-LLC private repos (used by the Dockerfile's go_private_token build secret)."; \
		exit 1; \
	fi
	docker buildx build \
	  --load \
	  --tag iam-user-profile-ci-test \
	  --build-arg BUILD_VERSION=smoke-local \
	  --secret id=go_private_token,env=GO_PRIVATE_TOKEN \
	  .
	bash .github/scripts/smoke-tests.sh

# -----------------------------
# RUN
# -----------------------------

.PHONY: run
run:
	@-lsof -ti :$${APP_PORT:-8080} | xargs kill -9 2>/dev/null; true
	bash -c 'set -a && source .env && set +a && BUILD_VERSION=$(BUILD_VERSION) $(GO) run ./cmd/server'

# -----------------------------
# BUILD
# -----------------------------

.PHONY: build
build:
	@echo "Building binaries..."
	@mkdir -p bin
	# No -X version stamp: both binaries read BUILD_VERSION from the
	# environment at runtime (buildVersion is a local, not a linkable var).
	$(GO) build -o bin/$(APP_NAME) ./cmd/server
	$(GO) build -o bin/$(APP_NAME)-reconciler ./cmd/reconciler
	@echo "Verifying library packages compile..."
	$(GO) build ./internal/... ./pkg/...

# -----------------------------
# DOCKER (LOCAL POSTGRES + VALKEY)
# -----------------------------

.PHONY: docker-up
docker-up:
	@echo "Starting local PostgreSQL + PgBouncer + Valkey + floci (S3/SNS/SQS/Glue)..."
	docker compose up -d postgres pgbouncer redis floci floci-ui

.PHONY: docker-down
docker-down:
	@echo "Stopping local containers..."
	docker compose down

# docker-reset: stop the stack AND drop its volumes, so scripts/init-db.sql
# runs again on the next docker-up (needed once for volumes created before the
# postgres / user_profile_migrator / user_profile_app role split).
.PHONY: docker-reset
docker-reset:
	@echo "Stopping local containers and removing their volumes (local data is lost)..."
	docker compose down -v

# rls-check: prove row-level security is enforced on the local stack — the
# app role is not a superuser and cannot read or write across tenants.
.PHONY: rls-check
rls-check:
	bash scripts/rls-check.sh

.PHONY: pin-base-images
pin-base-images:
	@echo "Fetching SHA digests for Dockerfile base images..."
	@GOLANG_DIGEST=$$(docker buildx imagetools inspect golang:1.26.11-alpine --format '{{.Manifest.Digest}}') && \
	 DEBIAN_DIGEST=$$(docker buildx imagetools inspect debian:bookworm-slim --format '{{.Manifest.Digest}}') && \
	 DISTROLESS_DIGEST=$$(docker buildx imagetools inspect gcr.io/distroless/static-debian12:nonroot --format '{{.Manifest.Digest}}') && \
	 sed -E -i.bak \
	   -e "s|FROM golang:1.26.11-alpine(@sha256:[0-9a-f]+)?|FROM golang:1.26.11-alpine@$$GOLANG_DIGEST|" \
	   -e "s|FROM debian:bookworm-slim(@sha256:[0-9a-f]+)?|FROM debian:bookworm-slim@$$DEBIAN_DIGEST|" \
	   -e "s|FROM gcr.io/distroless/static-debian12:nonroot(@sha256:[0-9a-f]+)?|FROM gcr.io/distroless/static-debian12:nonroot@$$DISTROLESS_DIGEST|" \
	   Dockerfile && rm -f Dockerfile.bak && \
	 echo "golang:1.26.11-alpine $$GOLANG_DIGEST" > .docker-digests && \
	 echo "gcr.io/distroless/static-debian12:nonroot $$DISTROLESS_DIGEST" >> .docker-digests && \
	 echo "debian:bookworm-slim $$DEBIAN_DIGEST" >> .docker-digests && \
	 echo "Digests written to .docker-digests — commit both Dockerfile and .docker-digests"

# -----------------------------
# CI
# -----------------------------

.PHONY: ci
ci: tidy fmt-check vet lint arch-lint metrics-lint test-ci build

# -----------------------------
# COVERAGE
# -----------------------------

# cover / cover-func: parallel suites → merge → open report / print functions.
.PHONY: cover
cover: test-ci
	$(GO) tool cover -html=coverage.out

.PHONY: cover-func
cover-func: test-ci
	$(GO) tool cover -func=coverage.out

# -----------------------------
# DEBUG HELPERS
# -----------------------------

# race: quick parallel race-detector run without coverage overhead.
.PHONY: race
race:
	$(MAKE) -j3 _test-unit _test-postgres _test-integration

# -----------------------------
# SWAGGER
# -----------------------------

# extract-schemas: derive internal/eventschema/*.json from api/asyncapi.yaml.
# api/asyncapi.yaml is the single source of truth for event payload schemas.
# Re-run whenever asyncapi.yaml changes; commit the updated JSON files alongside.
# The JSON files are read by schema-gov validate --schema-dir internal/eventschema.
.PHONY: extract-schemas
extract-schemas:
	@echo "Extracting event schemas from api/asyncapi.yaml..."
	docker run --rm \
	  -v "$(CURDIR)":/workspace \
	  "$(SCHEMA_GOV_IMAGE)" extract \
	  --asyncapi   api/asyncapi.yaml \
	  --schema-dir internal/eventschema
	@echo "Done. Run 'git add internal/eventschema/' to stage the changes."

# swag: generate Swagger JSON/YAML from handler annotations into docs/swagger/.
# Re-run whenever annotations change. The output is checked in to the repo.
.PHONY: swag
swag:
	@echo "Generating Swagger docs..."
	$(GO) tool swag init \
	  -g swagger_info.go \
	  -d cmd/server,internal/adapter/inbound/http \
	  --output docs/swagger \
	  --parseDependency \
	  --parseInternal
	@echo "Swagger docs written to docs/swagger/"
	@python3 scripts/patch-swagger-extensions.py

.PHONY: swag-check
swag-check:
	bash .github/scripts/check-swagger-stale.sh

.PHONY: install-hooks
install-hooks:
	@mkdir -p .git/hooks
	@cp .githooks/pre-commit .git/hooks/pre-commit
	@chmod +x .git/hooks/pre-commit
	@cp .githooks/pre-push .git/hooks/pre-push
	@chmod +x .git/hooks/pre-push
	@echo "Installed git hooks"

# -----------------------------
# GODOC
# -----------------------------

# godoc: serve package documentation locally using pkgsite.
# Opens http://localhost:8080 — browse to the module path in the UI.
.PHONY: godoc
godoc:
	@echo "Starting pkgsite at http://localhost:8080 — press Ctrl-C to stop"
	$(GO) run golang.org/x/pkgsite/cmd/pkgsite@latest -open .

# -----------------------------
# SCHEMA GOVERNANCE
# -----------------------------
SCHEMA_GOV_IMAGE    ?= ghcr.io/bcbp-solutions-fzc-llc/platform-schemagov:0.4
# Force linux/amd64 for all schema-gov docker invocations — the image has no arm64 manifest.
# Docker Desktop's Rosetta 2 emulation on Apple Silicon runs amd64 containers transparently.
SCHEMA_GOV_PLATFORM ?= linux/amd64

# schema-pull: pull the platform-schemagov Docker image.
# Image is published linux/amd64 only (platform-schemagov CI); --platform forces
# emulation on Apple Silicon (requires Rosetta emulation enabled in Docker Desktop).
.PHONY: schema-pull
schema-pull:
	docker pull --platform "$(SCHEMA_GOV_PLATFORM)" "$(SCHEMA_GOV_IMAGE)"

# schema-validate: validate AsyncAPI spec + event schemas — 8 passes:
# (1) structure, (2) draft-07, (3) enum drift, (4) lifecycle annotations,
# (5) open-schema guard, (6) consumer strict-mode, (7) coverage, (8) AsyncAPI structure.
# No AWS credentials needed.
.PHONY: schema-validate
schema-validate: extract-schemas
	docker run --rm --platform "$(SCHEMA_GOV_PLATFORM)" \
	  -v "$(CURDIR)":/workspace \
	  "$(SCHEMA_GOV_IMAGE)" validate \
	  --asyncapi   api/asyncapi.yaml \
	  --schema-dir internal/eventschema

# schema-diff: show compatibility diff between two schema files.
# Usage: make schema-diff CURRENT=<path-to-current.json> PROPOSED=<path-to-proposed.json>
#        Optionally: SCHEMA_NAME=<name> (defaults to the PROPOSED filename stem)
.PHONY: schema-diff
schema-diff:
	@test -n "$(CURRENT)" && test -n "$(PROPOSED)" || { \
	  echo "Usage: make schema-diff CURRENT=<current.json> PROPOSED=<proposed.json> [SCHEMA_NAME=<name>]"; \
	  exit 1; \
	}
	docker run --rm --platform "$(SCHEMA_GOV_PLATFORM)" \
	  -v "$(CURDIR)":/workspace \
	  "$(SCHEMA_GOV_IMAGE)" diff \
	  --current     "$(CURRENT)" \
	  --proposed    "$(PROPOSED)" \
	  --schema-name "$(or $(SCHEMA_NAME),$(notdir $(basename $(PROPOSED))))"

# schema-prune: dry-run scan for orphaned Glue schemas (exist in Glue, not in repo).
# Pass EXECUTE=true to archive and delete: make schema-prune EXECUTE=true
# Requires GLUE_REGISTRY_NAME and AWS credentials.
.PHONY: schema-prune
schema-prune:
	@test -n "$(GLUE_REGISTRY_NAME)" || { \
	  echo "GLUE_REGISTRY_NAME is not set — add it to .env or pass on the command line"; \
	  exit 1; \
	}
	@rm -rf .tmp/glue-schemas
	@bash .github/scripts/stage-produced-event-schemas.sh .tmp/glue-schemas
	docker run --rm --platform "$(SCHEMA_GOV_PLATFORM)" \
	  -v "$(CURDIR)":/workspace \
	  -e AWS_ACCESS_KEY_ID \
	  -e AWS_SECRET_ACCESS_KEY \
	  -e AWS_SESSION_TOKEN \
	  -e AWS_REGION="$(AWS_REGION)" \
	  -e AWS_ENDPOINT_URL="$(AWS_ENDPOINT_URL)" \
	  "$(SCHEMA_GOV_IMAGE)" prune \
	  --registry   "$(GLUE_REGISTRY_NAME)" \
	  --schema-dir .tmp/glue-schemas \
	  $(if $(filter true,$(EXECUTE)),--execute,)

# schema-register / schema-prune / schema-verify all read a PascalCase,
# produced-only copy staged by .github/scripts/stage-produced-event-schemas.sh:
# schema-gov names each schema after its file stem, internal/eventschema is
# snake_case, and it also holds consumed schemas this service must never
# register (or have prune treat live schemas as orphans).
# schema-register: register event schemas to Glue (requires AWS credentials or floci).
# Set AWS_ENDPOINT_URL=http://localhost:4566 in .env for floci.
.PHONY: schema-register
schema-register:
	@test -n "$(GLUE_REGISTRY_NAME)" || { \
	  echo "GLUE_REGISTRY_NAME is not set — add it to .env or pass on the command line"; \
	  exit 1; \
	}
	@rm -rf .tmp/glue-schemas
	@bash .github/scripts/stage-produced-event-schemas.sh .tmp/glue-schemas
	docker run --rm --platform "$(SCHEMA_GOV_PLATFORM)" \
	  -v "$(CURDIR)":/workspace \
	  -e AWS_ACCESS_KEY_ID \
	  -e AWS_SECRET_ACCESS_KEY \
	  -e AWS_SESSION_TOKEN \
	  -e AWS_REGION="$(AWS_REGION)" \
	  -e AWS_ENDPOINT_URL="$(AWS_ENDPOINT_URL)" \
	  "$(SCHEMA_GOV_IMAGE)" register \
	  --registry   "$(GLUE_REGISTRY_NAME)" \
	  --schema-dir .tmp/glue-schemas

# schema-verify: fail unless every produced schema has an AVAILABLE version
# whose definition matches this checkout's file — the exact lookup GlueCodec
# does at startup (GetSchemaByDefinition, compact + ASCII-escaped like
# schema-gov register uploads it). Reads the same PascalCase staged copy
# schema-register uploads, so it covers exactly the produced schemas. Surfaces
# "pod would CrashLoop on NewGlueCodec" pre-deploy, which a name-only
# get-schema check cannot. Requires GLUE_REGISTRY_NAME, AWS credentials (or
# AWS_ENDPOINT_URL for floci) and python3.
.PHONY: schema-verify
schema-verify:
	@test -n "$(GLUE_REGISTRY_NAME)" || { \
	  echo "GLUE_REGISTRY_NAME is not set — add it to .env or pass on the command line"; \
	  exit 1; \
	}
	@rm -rf .tmp/glue-schemas-verify
	@bash .github/scripts/stage-produced-event-schemas.sh .tmp/glue-schemas-verify >/dev/null
	@failed=""; count=0; \
	for file in .tmp/glue-schemas-verify/*.json; do \
	  name=$$(basename "$$file" .json); count=$$((count + 1)); \
	  def=$$(python3 -c 'import json,sys; sys.stdout.write(json.dumps(json.load(open(sys.argv[1])), separators=(",", ":")))' "$$file"); \
	  status=$$(aws glue get-schema-by-definition \
	      --schema-id "RegistryName=$(GLUE_REGISTRY_NAME),SchemaName=$$name" \
	      --schema-definition "$$def" \
	      --region "$(AWS_REGION)" --query Status --output text 2>/dev/null); \
	  if [ "$$status" != "AVAILABLE" ]; then \
	    failed="$$failed $$name($${status:-not-registered})"; \
	  fi; \
	done; \
	rm -rf .tmp/glue-schemas-verify; \
	if [ -n "$$failed" ]; then \
	  echo "FAIL: this checkout's schema definition is not registered+AVAILABLE in '$(GLUE_REGISTRY_NAME)':$$failed"; \
	  echo "     run 'make schema-register' (or wait for schema-registry.yml) to register it"; \
	  exit 1; \
	fi; \
	echo "OK: all $$count iam-user-profile schema definitions registered and AVAILABLE in '$(GLUE_REGISTRY_NAME)'"

# -----------------------------
# CHECKS (mirror what CI runs; safe to call locally before pushing)
# -----------------------------

# fmt-check: verify formatting without modifying files (mirrors CI gofmt step).
.PHONY: fmt-check
fmt-check:
	@unformatted=$$(gofmt -l cmd/ internal/ pkg/ test/); \
	if [ -n "$$unformatted" ]; then \
		echo "FAIL: unformatted files:"; \
		echo "$$unformatted"; \
		exit 1; \
	fi
	@echo "gofmt: all files formatted"

# mod-verify: check that downloaded module zips match go.sum hashes.
.PHONY: mod-verify
mod-verify:
	$(GO) mod verify

# vuln-check: scan library packages for known vulnerabilities (excludes cmd/).
.PHONY: vuln-check
vuln-check:
	$(GO) run golang.org/x/vuln/cmd/govulncheck@latest ./internal/... ./pkg/...

# -----------------------------
# CLEAN
# -----------------------------

# Directory for per-suite coverage profiles (created on demand).
.coverage:
	@mkdir -p .coverage

.PHONY: clean
clean:
	rm -rf bin .coverage
	rm -f coverage.out coverage.html
