# Versioning and releases

This repository is a **deployed Go microservice**, not a library other services `go get` — it has no `pkg/` public API surface for another module to import (`pkg/requestctx` is a typed context helper used only inside this repo's own request path), and its `go.mod` module path exists so this repo's own code compiles, not for import by sibling repos (contrast [`platform-events`](https://github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events)'s `VERSIONING.md`, which this document is modeled on — see also [`iam-authz-enrichment`](https://github.com/BCBP-SOLUTIONS-FZC-LLC/iam-authz-enrichment)'s `VERSIONING.md` for the sibling-IAM-service version of the same pattern — but differs from both for that reason). What gets versioned here is the **container image** (`ghcr.io/bcbp-solutions-fzc-llc/iam-user-profile`), the **Helm chart** (`deploy/helm/`), and the **runtime contract** — REST API, published/consumed event schemas, and operational surface — that every caller and downstream consumer depends on. Versions are published with **Git tags** and described in [CHANGELOG.md](./CHANGELOG.md).

## Semantic versioning (SemVer)

We use [SemVer 2.0.0](https://semver.org/): `MAJOR.MINOR.PATCH` (e.g. `v1.2.3`).

| Bump | When you change | Examples |
|------|-----------------|----------|
| **MAJOR** | Breaking change in the runtime contract (§ below) | Removing/renaming a REST field or endpoint, narrowing an enum, changing `signature_key`'s meaning or format, a breaking event-schema change not shipped as a new `type` (e.g. `UserUpdated.v2` per `api/asyncapi.yaml`'s own schema-evolution rules), removing/renaming a required env var, an incompatible `values.yaml` restructure |
| **MINOR** | New backward-compatible capability | A new optional REST field or endpoint, a new optional env var, a new optional Helm value, a new published or consumed event type, a new Prometheus metric |
| **PATCH** | Backward-compatible fix | Bug fix, performance improvement, dependency bump with no observable behavior change, documentation-only correction |

### What counts as the runtime contract

This service has no Go package for another service to import — its "public API" is the wire/deployment contract every HTTP caller, event consumer, and operator depends on.

| In scope (SemVer applies) | Out of scope (may change without MAJOR) |
|---------------------------|------------------------------------------|
| The REST endpoints in `internal/adapter/inbound/http/router.go` — paths, methods, request/response shapes documented in `docs/swagger/` (`GET/PATCH /users/:id`, `POST /users:batch`, `GET/PUT /users/:id/availability`, `GET/PUT /users/:id/llm-preferences`, `GET/PUT /users/:id/notification-preferences`, `POST/PUT/DELETE /users/:id/signature`, and the `/internal/*` routes consumed by other IAM services: `GET /internal/users/:id/llm-context`, `GET /internal/users/:id/signature`, `POST /internal/users`, `PATCH/DELETE /internal/users/:id`, `PUT /internal/users/:id/availability`) | `internal/*` package structure, exported Go identifiers, file layout — nothing here is imported by another module |
| `signature_key` — the bare S3 object key format this service is the source of truth for (consumed by the Approver workflow) | `cmd/server/main.go` internals, wiring order |
| `api/asyncapi.yaml`'s four published messages (`UserProvisioned`, `UserUpdated`, `UserAvailabilityChanged`, `UserDeleted`) and the one consumed message (`TenantOffboarded`) — event `type` values, envelope shape (`EventEnvelopeBase`), and per-event payload schemas, per the spec's own Backward-compatible/Breaking-change rules | The Glue schema version UUID itself (`dataschema`) — it rotates on every backward-compatible change by design, not a contract break |
| Required env var **names and semantics** (`.env-example`) | Env var **defaults** — tunable without a MAJOR bump unless the new default itself breaks a documented invariant (e.g. `SYSTEM_DATABASE_URL` silently falling back to `DATABASE_URL`) |
| `deploy/helm/values.yaml` top-level key names and shapes consumers actually set (`image.*`, `env.*`, `service.*`, `signatureErasure.*`, `existingSecret`, replica/autoscaling/probe fields) | Chart internals (`_helpers.tpl`, template structure) not exposed as a `values.yaml` key |
| Prometheus metric **names** in `internal/adapter/outbound/metrics/business.go` (`iam_user_profile_users_provisioned_total`, `iam_user_profile_users_deleted_total`, `iam_user_profile_availability_changes_total`, `iam_user_profile_signatures_uploaded_total`, `iam_user_profile_signatures_deleted_total`, `iam_user_profile_stale_idp_sync_skipped_total`, `iam_user_profile_provisional_users_stale`, `iam_user_profile_signature_erasure_pending`, `iam_user_profile_signature_erasure_pending_stale`, `iam_user_profile_signature_erasure_failed_total`, `iam_user_profile_processed_events_duplicates_total`, `iam_user_profile_unknown_event_acknowledged_total`, `iam_rls_violations_total`) — dashboards and alert rules key off these exact names | Metric **label cardinality** beyond what's documented, histogram bucket boundaries |
| `GET /healthz`/`GET /readyz` — existence and meaning (process-startup readiness vs. dependency health) | `GET /asyncapi`/`GET /asyncapi.yaml`/`GET /swagger/*any` content rendering — documentation surfaces, not a contract this service must hold byte-stable |

### Guarantees

- **Pre-`v1.0.0` (current status):** per [SemVer §4](https://semver.org/#spec-item-4), anything may change at any time while the major version is `0` — this service has not yet committed to a stable contract. The table above still indicates what's *more* disruptive than what within `v0.x` (a MINOR bump is still meant to signal "safer than a MAJOR bump would have been"), but a downstream REST caller, event consumer, or Helm deployment should not yet assume `v0.x` compatibility across a MINOR bump the way it could once `v1.0.0` ships.
- **MAJOR (once `v1` ships):** we avoid breaking changes to the runtime contract within `v1.x`. A breaking change ships as `v2.0.0` with migration notes in the CHANGELOG.
- **MINOR:** safe to redeploy without changing caller code or Helm values, unless you opt into a new capability.
- **PATCH:** drop-in image replacement; upgrade recommended for security fixes (every release is CVE-scanned, see below).

## Supported releases

| Version | Status | Image tag | Notes |
|---------|--------|-----------|-------|
| `v0.1.0` | **Current** | `ghcr.io/bcbp-solutions-fzc-llc/iam-user-profile:v0.1.0` | First tagged release (2026-07-29) — no formal support window yet, see below |
| `< v0.1.0` | — | — | No tagged releases before `v0.1.0` — `v0.1.0` is the first Git tag this repo has pushed |

This service has no formal support-window policy yet, since only one tag has shipped. Once a `v1.0.0` ships to a real environment, this section will define how long a superseded major line receives security-only fixes (expect the same platform convention `platform-events` uses: security fixes only, for a period the platform team sets, typically ~6 months after the next major).

`deploy/helm/Chart.yaml`'s `version`/`appVersion` (currently `0.3.0`/`0.2.0`) were set once at the chart's initial commit and have not been bumped alongside a tag since — do not treat them as the current release; the `v0.1.0` Git tag and its matching `CHANGELOG.md` entry are authoritative. See the maintainer process below for keeping them in sync going forward.

## Consume a release

This service is **not** consumed via `go get` — do not add this module as a dependency of another Go service. It is consumed as a **container image**, deployed via the **Helm chart** in `deploy/helm/`, exposing a REST API and publishing/consuming events per `api/asyncapi.yaml`.

### Pull and verify the image

```bash
docker pull ghcr.io/bcbp-solutions-fzc-llc/iam-user-profile:v0.1.0
```

Every tagged release is signed keylessly via Sigstore/Cosign (no long-lived key) — verify before deploying:

```bash
cosign verify \
  --certificate-identity-regexp "^https://github\.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/.github/workflows/.*@refs/tags/.*$" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  ghcr.io/bcbp-solutions-fzc-llc/iam-user-profile@<digest>
```

(Untagged `main`-branch builds use a different identity regexp — `push` job signs with `@refs/heads/(main|master)$` — since they're signed by `ci.yml`'s `push` job, not `release.yml`.)

### Image tag scheme

`.github/workflows/release.yml`'s `docker/metadata-action` step produces, per tag push:

| Tag pattern | Produced for | Example (from `v1.2.3`) |
|-------------|--------------|--------------------------|
| `vMAJOR.MINOR.PATCH` | Every release | `v1.2.3` |
| `vMAJOR.MINOR` | Every release | `v1.2` |
| `vMAJOR` | Every release | `v1` |
| `latest` | Stable releases only (no pre-release suffix) | `latest` |

| Pin style | Use when |
|-----------|----------|
| `vMAJOR.MINOR.PATCH` | Production; exact reproducibility (recommended — also enables the digest verification the release workflow's deploy-gate performs) |
| `vMAJOR.MINOR` | Accept PATCH updates automatically |
| `vMAJOR` | Accept MINOR/PATCH updates automatically — not recommended before `v1.0.0`, see the pre-`v1` guarantee note above |
| `latest` | Local/dev experiments only; never production |

### Deploy via Helm

```bash
helm upgrade iam-user-profile ./deploy/helm \
  --install \
  --namespace <your-namespace> \
  --set image.tag=v0.1.0 \
  --set existingSecret=iam-user-profile-secrets
```

`image.tag` (`deploy/helm/values.yaml`) defaults to the chart's own `appVersion` (`deploy/helm/Chart.yaml`) when unset — see `_helpers.tpl`'s `image` template. Chart `version`/`appVersion` are meant to be bumped manually alongside the Git tag (see the maintainer process below); as noted above, that bump has not happened since the initial commit, so do not deploy without explicitly setting `image.tag`.

## Maintainer release process

`.github/workflows/release.yml` automates validation, the image build/scan/sign, an optional live health-gated deploy, and GitHub Release creation. Your job is to prepare the commit and push the tag.

1. **Merge** all changes for the release to `main`. `.github/workflows/changelog-check.yml` already blocks any PR that touches `internal/`, `api/`, `deploy/`, or `cmd/` without a `CHANGELOG.md` update, so `[Unreleased]` should already be current.

2. **Update `CHANGELOG.md`:** move `[Unreleased]` entries into a new `## [X.Y.Z] - YYYY-MM-DD` section. `build`'s `verify-changelog-entry.sh` step fails the release if this section is missing — cut it *before* tagging.

3. **Bump `deploy/helm/Chart.yaml`'s `version`/`appVersion`** to match `X.Y.Z`. Nothing does this automatically — the release workflow overrides `image.tag` at deploy time via `--set`, but a consumer who deploys the chart without setting `image.tag` explicitly gets whatever `appVersion` was last committed, so a forgotten bump here silently ships a stale image to anyone relying on the chart's own default (see the Supported releases note above — this bump has been skipped since the chart's initial commit).

4. **Run `make ci` locally** to confirm everything is green before tagging:
   ```bash
   make ci   # tidy + fmt-check + vet + lint + arch-lint + test-ci (race, coverage) + build
   ```

5. **Create and push an annotated tag** — this triggers the release workflow automatically:
   ```bash
   git tag -a v0.1.0 -m "v0.1.0"
   git push origin v0.1.0
   ```

6. **The release workflow** (triggered by the tag) runs:
   - `validate-test`/`validate-quality` — the same reusable gates `ci.yml` uses, re-run at the exact tagged commit.
   - `build` — verifies the tag matches HEAD (`verify-release-tag.sh`), verifies the CHANGELOG entry exists, cross-compiles binaries for 5 platforms (a convenience for non-Docker runs — this service is deployed exclusively as a container).
   - `docker` — builds and pushes the semver-tagged image (see tag scheme above), CVE-scans it with Trivy (fails the release on CRITICAL/HIGH), generates a CycloneDX SBOM and SLSA provenance, signs with Cosign and self-verifies.
   - `deploy-gate` (requires `KUBECONFIG_B64`; fails immediately if not configured) — live Helm deploy, deployed-image-digest verification (guards against a GitOps controller substituting a different image after the Helm upgrade), rollout wait, then a 2-minute 5xx-rate health check (`status_class="5xx"`, the label `platform-gincommon` emits) with automatic `helm rollback` on failure.
   - `publish` — creates the GitHub Release with the CHANGELOG section as notes, plus binaries/checksums/SBOM/provenance attached; only runs if `deploy-gate` succeeded, so a skipped/failed gate never produces a Release a consumer could mistake for production-verified.

   Separately, `.github/workflows/schema-registry.yml` and `schema-health-quarterly.yml`/`schema-prune.yml` handle registering `api/asyncapi.yaml`'s event schemas to the AWS Glue registry and its ongoing governance — see [docs/runbook-schema-registry.md](docs/runbook-schema-registry.md) and `.claude/operations.md`'s Schema Governance section. `make schema-verify` (pre-deploy Glue-vs-spec drift check) is a local/CI safety check, not itself a `release.yml` job.

7. **Notify consumers** — every service that calls this API or subscribes to `iam.user.events` (Audit Log, AuthZ Enrichment, Workflow Service — see `api/asyncapi.yaml`'s fan-out queue registry) and whoever owns the Helm deployment — with upgrade notes if MINOR or MAJOR.

### Pre-release tags (optional)

| Tag pattern | Meaning |
|-------------|---------|
| `v1.1.0-rc.1` | Release candidate; not for production unless approved |
| `v1.1.0-beta.1` | Early integration testing |

Both match `release.yml`'s tag trigger (`v[0-9]*.[0-9]*.[0-9]*-*`) and produce a signed, scanned image — but never a `latest` tag (see the tag scheme table above).

## Compatibility matrix

| iam-user-profile | Go (`go.mod`) | `platform-gincommon` | `platform-events` | `platform-pgcommon` | `platform-schemagov` (`schema-gov` CLI) |
|---|---|---|---|---|---|
| `v0.1.0` | `1.26.5+` | `v1.2.1` | `v1.3.1` | `v1.1.2` | `0.3.0` |
| `main` (unreleased) | `1.26.11+` | `v2.1.0` (`/v2`) | `v2.2.1` (`/v2`) | `v2.0.2` (`/v2`) | `0.4` (CI pip-installs `schema-gov`) |

Other key runtime dependencies pinned in `go.mod` at the time of a given release (see `CHANGELOG.md` for exact per-release bumps): AWS SDK v2 (`sns`, `sqs`, `s3`, `glue`), `pgx/v5`, `go-redis/v9`, `santhosh-tekuri/jsonschema/v6` (event payload validation). None are re-exported — a consumer of this *service* never needs any of them as a direct dependency.

## Related files

| File | Purpose |
|------|---------|
| [CHANGELOG.md](./CHANGELOG.md) | User-facing history per version |
| [README.md](./README.md) | Mental model, interface contract, local dev, CI/CD summary |
| [CONTRIBUTING.md](./CONTRIBUTING.md#deployment) | Full deployment/release pipeline description, required secrets |
| [docs/lld/iam-lld-user-profile.md](./docs/lld/iam-lld-user-profile.md) | The runtime contract in full — endpoint shapes, event schemas, config, metrics |
| [docs/runbook-schema-registry.md](./docs/runbook-schema-registry.md) | Operator runbook for Glue registry drift, rollback, IAM |
| [ARCHITECTURE.md](./ARCHITECTURE.md) | Layer model, key invariants, Mermaid diagrams |
| [api/asyncapi.yaml](./api/asyncapi.yaml) | Published/consumed event contract — the async half of the runtime contract |
| [docs/swagger/](./docs/swagger/) | Generated REST API spec (`make swag`) — the sync half of the runtime contract |
| [.github/workflows/release.yml](./.github/workflows/release.yml) | Automated release pipeline |
| [deploy/helm/Chart.yaml](./deploy/helm/Chart.yaml) | Helm chart version / app version |
| [go.mod](./go.mod) | Module path and minimum Go version — not a consumable package |
