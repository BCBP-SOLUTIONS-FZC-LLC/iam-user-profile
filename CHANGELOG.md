# Changelog

All notable changes to `iam-user-profile` are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

---

## [Unreleased]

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
- `internal/adapter/outbound/eventbus/validating_codec.go` — runtime validation removed;
  moved to `schema-gov extract --check` in CI.
- `test/unit/events/` — contract tests removed alongside `validating_codec.go`.
