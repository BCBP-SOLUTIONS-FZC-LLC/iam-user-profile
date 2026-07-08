# Changelog

All notable changes to `iam-user-profile` are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

---

## [Unreleased]

## [1.0.0] - 2026-07-08

First tagged release.

### Added

- **`platform-schemagov v0.3.0`** — `schema-gov prune` command available: identifies and
  removes orphaned Glue schemas (exist in registry but not in repo). Dry-run by default;
  `--execute` archives all version definitions to `docs/schema-archive/` before deleting.
  `schema-gov validate` now runs 8 passes (added Pass 7: AsyncAPI↔schema coverage;
  Pass 8: AsyncAPI structure). New flag `--warn-days` controls deprecation warning window;
  `SCHEMA_FREEZE_EXPIRES_AT` env var enables automatic freeze expiry in `register`.
- **Cosign keyless signing** — CI `push` job and `release.yml` `docker` job both sign the
  pushed image via Sigstore OIDC (`cosign sign --yes IMAGE@DIGEST`) and immediately
  self-verify with an anchored `--certificate-identity-regexp`. No long-lived key required.
- **PR summary comment** — `pr-summary` CI job posts or updates a single Markdown table
  on every PR push, showing each check's status and the live coverage %. Implemented via
  `actions/github-script` + `.github/scripts/pr-summary.js`; uses `always()` so the
  comment is updated even when upstream jobs fail.
- **Registry cache for Docker builds** — `build-image` job uses
  `type=registry,ref=IMAGE:buildcache,mode=max` alongside the GHA cache. Fork-safe: the
  `CAN_PUSH` expression suppresses the registry write on fork PRs where `packages: write`
  is blocked by GitHub.
- **`SOURCE_DATE_EPOCH`** wired into Docker `build-args` in both `ci.yml` and `release.yml`
  for reproducible layer hashes.
- **`go-arch-lint` binary caching** — cached under `~/go/bin` keyed to `v1.15.0`; a
  `command -v` guard skips reinstall on cache hit.
- **Coverage output in PR summary** — `coverage-gate.sh` emits `pct=<value>` to
  `$GITHUB_OUTPUT` before the gate check so the percentage is available to `pr-summary`
  even on gate failure.
- **`schema-prune` Makefile target** — dry-run scan for orphaned Glue schemas locally;
  pass `EXECUTE=true` to archive and delete.
- **`freeze-watchdog.yml`** — runs every 4 hours on a cron; queries the GitHub Actions API
  for `SCHEMA_FREEZE` state, computes freeze age from `updated_at`, and escalates through
  three tiers (note → `::warning` → `::error` + exit 1). Optional Slack escalation via
  `SLACK_WEBHOOK_URL` secret.
- **`go mod verify`** added to both `validate-test` and `validate-quality` jobs after
  module download, guarding against tampered module zips.

### Changed

- **`platform-schemagov` bumped `v0.2.0` → `v0.3.0`** across all workflow files and
  Makefile (`SCHEMA_GOV_IMAGE`).
- **"Detect orphaned schemas" steps** in `schema-registry.yml` (staging and production)
  replaced: the 35-line `aws glue list-schemas` + bash block is now a single
  `schema-gov prune` dry-run call — same warnings, no bash complexity, zero `aws` CLI
  invocations outside schema-gov.
- **`schema-prune.yml`** — previously broken (referenced non-existent
  `scripts/prune-glue-schemas.sh`); now wired to `schema-gov prune [--execute]`.
- **`schema-registry.yml`** — `SCHEMA_FREEZE_EXPIRES_AT` passed through to `register`
  steps so the freeze watchdog auto-expires stale freezes.
- **Release asset naming** standardised to `iam-user-profile_{version}_{os}_{arch}[.exe]`
  (goreleaser convention); `.exe` suffix added automatically for Windows future builds.
- **`checksums.txt`** — consolidated checksum file attached to GitHub Releases, replacing
  the per-binary `.sha256` asset. Format is `sha256sum --check`-compatible.
- **Trivy DB cache key** changed from `trivy-db-${{ runner.os }}-${{ github.run_id }}`
  to `trivy-db-${{ runner.os }}` in both `ci.yml` and `release.yml` so the DB is reused
  across runs, not re-downloaded every time.
- **Action versions** pinned to full three-part patch versions across all workflow files
  for supply-chain hygiene.
- **Validate comment** in `schema-registry.yml` header updated: "6 passes" → "8 passes".
- **`schema-health-quarterly.yml`** Step Summary: stale reference to `check-event-usage.py`
  replaced with `schema-gov usage-check`.

### Previously added (schema governance — v0.2.0 batch)

- `platform-schemagov v0.2.0` integration — all schema governance runs via
  `docker run ghcr.io/bcbp-solutions-fzc-llc/platform-schemagov:v0.2.0 <command>`.
- Makefile targets: `extract-schemas`, `schema-pull`, `schema-validate`, `schema-diff`,
  `schema-register`.
- `SCHEMA_GOV_IMAGE` variable in `.env-example`.
- `.github/workflows/schema-registry.yml` — staging and production Glue registration,
  changelog generation, metrics, fully driven by `schema-gov` CLI.
- `internal/eventschema/` — JSON Schema data directory derived by `make extract-schemas`.
- `validate.yml` refactored into `validate-test.yml` + `validate-quality.yml` (parallel).

### Previously removed (v0.2.0 batch)

- `scripts/extract-asyncapi-schemas.py` → `schema-gov extract`
- `scripts/update-schema-changelog.py` → `schema-gov changelog`
- `scripts/check-schema-lifecycle.py` → `schema-gov validate` (Pass 4)
- `scripts/check-enum-semantics.py` → `schema-gov validate` (Pass 3)
- `scripts/diff-glue-schemas.py` → `schema-gov diff`
- `scripts/register-glue-schemas.sh` → `schema-gov register`
- `scripts/emit-schema-metrics.sh` → `schema-gov metrics`

### Added (post-v0.2.0)

- **`ValidatingCodec`** (`internal/adapter/outbound/eventbus/validating_codec.go`) —
  wraps the inner `GlueCodec`/`NoopCodec` and validates every event payload against its
  registered draft-07 JSON Schema before encoding. Fail-closed: an invalid payload or an
  unregistered event type is rejected before anything reaches the outbox, so the whole
  transaction (business row + event) rolls back together. Covered by
  `test/unit/events/event_contract_test.go`.
- **`.githooks/pre-commit`** + `make install-hooks` — local commit gate running `make tidy`,
  `fmt-check`, `lint`, and `swag-check`; installed automatically by `make setup`.
- **`.github/scripts/check-swagger-stale.sh`** — swagger-staleness check extracted from an
  inline `validate-test.yml` script into its own file; backs the new `make swag-check`
  Makefile target.

### Changed (post-v0.2.0)

- **Coverage gate raised from ≥70% to ≥95%** (combined unit + postgres + integration
  statement coverage).
- **`platform-schemagov` bumped `v0.3.0` → `0.4`** across `schema-registry.yml`,
  `validate-test.yml`, and the Makefile; inline CloudWatch usage-check support removed —
  `usage-check` now only supports `--source prometheus` (via `PROMETHEUS_URL`) or
  `--source disabled`.
- **CI: redundant `coverage` job removed from `ci.yml`** — it re-ran the entire
  `make test-ci` suite a second time after `validate-test.yml` already ran it with `-race`
  and gated on coverage. The gate, `coverage.out` artifact upload, and the `pct` output
  consumed by `pr-summary` now live in `validate-test.yml`'s `test` job; `pr-summary` and
  `push` depend on `validate-test` directly.
- **CI: `build-image`** now always builds `linux/amd64` only — it exists solely to warm
  the cache for the `trivy`/`smoke` load steps, both of which use amd64, so building
  arm64 there too paid for QEMU emulation with no consumer (a contributor to timeouts on
  `main`). The real multi-arch (`amd64`+`arm64`) image is still built and published by the
  separate `push` job. Job timeout raised 15m → 25m.
- **`internal/eventschema/*.json` renamed** from dot-notation (`user.provisioned.json`) to
  underscore-notation (`user_provisioned.json`) to match `schema-gov validate`'s Pass 7
  (AsyncAPI↔schema coverage) file-naming convention.
- **`api/asyncapi.yaml`** — `user.updated`'s `changed_fields` enum gained `status` (already
  emitted by `provisioning_service.go` and already present in the JSON schema, just
  undocumented in the contract); `additionalProperties: true` now declared explicitly on
  all four payload schemas; `minItems: 1` / `uniqueItems: true` added to `changed_fields`
  now that the publisher guarantees it's never empty (see Fixed).

### Fixed (post-v0.2.0)

- **`UpdateUser` could publish `user.updated` with an empty `changed_fields`** — the event
  publish was guarded by a broader `changed` flag that included internal-only fields
  (`DisplayNameOverridden`, `JobTitleOverridden`); an override-flag-only PATCH would
  enqueue an event with `changed_fields: []`. Now guarded by `len(changedFields) > 0`,
  matching the equivalent `PatchIdentity` path. The DB write still happens; only the
  now-pointless event publish is skipped.
- **`scripts/patch-swagger-extensions.py`** — `patch_docs_go()` dropped the trailing
  newline from `docs/swagger/docs.go` on every run (unlike the JSON/YAML patchers), making
  `make swag`/`swag-check` non-idempotent.
- **Go 1.26.4 → 1.26.5** — resolves CVE-2026-39822 (root escape via symlink + trailing
  slash in `os`) and CVE-2026-42505 (ECH privacy leak in `crypto/tls`), flagged by Trivy in
  the built binary. Dockerfile builder image re-pinned to the matching digest.
- **`aws-sdk-go-v2/service/s3` bumped to v1.97.3** to resolve a `govulncheck` finding.
- **`.go-arch-lint.yml`** schema corrected and a Clean Architecture violation in the
  signature flow closed.
- **`schema-registry.yml`**: `--namespace` removed from the `schema-gov metrics` call — a
  missing `AWS_REGION` in that step's context was producing an invalid CloudWatch endpoint
  (`https://monitoring..amazonaws.com`) and failing the job.
- Various CI/Docker hardening: private-module auth (`GO_PRIVATE_TOKEN` + credential store),
  BuildKit secret layering (separate module download from build), digest-pinned base image
  checks, and reusable-workflow `packages: read`/`secrets: inherit` wiring.

### Previously removed (v0.2.0 batch, corrected)

- `internal/adapter/outbound/eventbus/validating_codec.go` and `test/unit/events/` were
  never actually removed — the prior entry describing their removal was incorrect.
  `ValidatingCodec` was added afterward (see Added, above) and both are active.

### Changed (pre-release hardening)

- **GitHub Actions dependency bumps** (Dependabot): `docker/login-action` 4.2.0 → 4.4.0,
  `docker/build-push-action` 7.2.0 → 7.3.0, `github/codeql-action` 4.36.2 → 4.37.0,
  `azure/setup-helm` 4.2.0 → 5.0.1, `aws-actions/configure-aws-credentials` 4.3.1 → 6.2.2
  (major version bump — verify behavior on the next `schema-prune`/`schema-health-quarterly`
  run, both of which use this action).

### Fixed (pre-release hardening)

- **`ci.yml`'s `pr-summary` job had zero repo-read access** — its `permissions:` block
  declared only `pull-requests: write`; once a job declares its own `permissions`,
  everything unlisted defaults to `none`. `Checkout` failed with "repository not found"
  regardless of any `CI_REPO_READ_TOKEN` fallback, since `GITHUB_TOKEN` itself had no
  `contents` scope for that job. Every other job already declared `contents: read`
  explicitly or inherited it from the workflow-level default. Added `contents: read`.
- **`schema-registry.yml`'s `pr-check` job failed outright** when AWS credentials weren't
  configured for the `staging` environment (e.g. repos where they haven't been set up
  yet). The `Configure AWS credentials` and `Diff schemas against staging registry` steps
  now check a preceding step's output and skip cleanly instead — `secrets.*` cannot be
  referenced directly in `if:` conditions, so the secrets are piped into `env` first.
  Schema validation (no AWS needed) still always runs.
- **Dependabot couldn't resolve the Go module graph at all** — `git_dependencies_not_reachable`
  on every `gomod` update, including unrelated public dependencies, because it had no
  credentials for the private `platform-events`/`platform-gincommon`/`platform-pgcommon`
  modules and Go module resolution needs the full build list to succeed. Added a `git`
  registry entry to `.github/dependabot.yml` using a `GO_PRIVATE_TOKEN` secret — this must
  be added under **Settings → Secrets and variables → Dependabot** (a separate store from
  Actions secrets, even when reusing the same name/value).
