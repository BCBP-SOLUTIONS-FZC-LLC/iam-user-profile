# Security

## Tenant isolation (Layer 2, HLD §7.2)

- RLS policy on every tenant-scoped table keyed on `app.tenant_id` GUC.
- GUC injected transaction-locally by `platform-pgcommon` from `gincommon.RequestContext`.
- Service role lacks `BYPASSRLS`.
- Service **never** accepts `tenant_id` from request body for query scoping; always derives from GUC.

## Trust boundary

- Trusts `x-*` headers because mTLS guarantees they originate from Envoy after JWT validation.
- No token verification performed.
- `RequireAuth` rejects missing/empty/>256-byte/control-char headers with `401`.
- Internal routes additionally gated by Kubernetes NetworkPolicy.

## Signature object security (10.3)

- Private S3 bucket, SSE-KMS encrypted, keyed by tenant UUID.
- Only raster types (PNG, JPEG) accepted; SVG rejected (prevents stored-XSS/SSRF).
- All access via short-lived presigned URLs (PUT 300 s, GET 300 s).
- Presigned PUT binds `Content-Type`, `content-length-range` (0–1 MB), `x-amz-server-side-encryption: aws:kms`.
- On confirm, rejects `object_key` not under caller's `{tenant_id}/` prefix.
- `signature_image_hash` (SHA-256, recomputed server-side) enables Tender Service tamper detection.

## PII handling (10.4)

- Display name, email, phone, job title, signature image are PII.
- Scrubbed on GDPR delete.
- Excluded from logs (structured logging redacts these fields).
- Never logged: signature URLs, object keys, private preference values.

# Observability

## SLOs (p99, HLD §3.4)

| Endpoint type | Target | Notes |
|---|---|---|
| `POST /users:batch` | 30 ms | Valkey MGET + DB fill for misses |
| `GET /users/:id` | 20 ms | Single Valkey lookup |
| Write endpoints | 100 ms | RunInTx + outbox + cache DEL |
| Cache hit ratio | ≥ 90% target | Alert below 90% |
| Availability | 99.9% monthly | HLD §3.4 per-service target |

## Metrics

All metrics carry the `{domain, service, environment}` const labels (`domain="iam"`) injected centrally by `constLabels()` from `gincommon.MetricsConstLabels()`; the build version is only on `platform_build_info{version}`. See `internal/adapter/outbound/metrics/business.go` for the full registry and the three-tier classification comment.

- RED metrics per route (rate, errors, duration) from `gincommon` middleware.
- `platform_http_request_timeouts_total` counter distinguishes timeout-induced 503s.
- `pgmetrics` query histograms; slow-query log at 200 ms threshold.
- `platform_outbox_leased_events` and `platform_dlq_messages_total{operation="outbox_publish"}` from `platform-events` (alert on dead-letter increase > 0).
- `platform_telemetry_label_overflow_total{label="event_type"}` (alert on rate > 0 — means an event type string is malformed or the event_type limit is too low).

**Tier 1 — platform_\* (cross-domain, `{domain="iam", service, environment}`):**

- `platform_messages_received_total{queue}` — inbound SQS messages pulled from a queue before dedup/dispatch. Label: `queue` (`tenant_lifecycle`, `delegation_events`) — the registry approves no `event_type` here.
- `platform_messages_processed_total{queue, event_type}` — messages whose handler returned nil (includes forward-compat acks of unknown types).
- `platform_messages_failed_total{queue, event_type, reason}` — messages whose handler returned an error and were left on the queue for redelivery. `reason="handler_error"` is the only value currently emitted (the `handleWithMetrics` wrapper hardcodes it; `dedup_lookup` and `mark_processed` are reserved for future differentiation).
- `platform_duplicate_messages_total{queue, event_type}` — messages skipped because their envelope ID was already in `processed_events` (IDEMP-4). Supersedes the legacy Tier 3 counter during the parallel-emit window.

*Note:* `platform_duplicate_messages_total` and `platform_messages_received_total` are registry-proposed names pending Platform Observability Registry ratification. Until ratified, they are emitted alongside the legacy Tier 3 counter (`iam_user_profile_processed_events_duplicates_total`) so existing dashboards keep working.

**Tier 2 — iam_\* (domain-shared, `{service, environment}`):**

- `iam_rls_violations_total{violation_type}` (LLD v10) — Prometheus counter re-exported from `rls_violation_log` by the in-process exporter (see below); labels: `missing_or_invalid_guc`, `cross_tenant_access`.

**Tier 3 — iam_user_profile_\* (service-specific, `{service, environment}`):**

- `iam_user_profile_users_provisioned_total` — successful profile creations (Provision + lazy EnsureSelfProvisioned).
- `iam_user_profile_users_deleted_total` — successful GDPR soft-deletions.
- `iam_user_profile_availability_changes_total{status}` — availability status changes, labelled by new status (`available`/`busy`/`ooo`).
- `iam_user_profile_signatures_uploaded_total` — successful signature confirmations.
- `iam_user_profile_signatures_deleted_total` — successful signature deletions.
- `iam_user_profile_stale_idp_sync_skipped_total` (LLD v10) — `PatchIdentity` calls where the recency guard skipped a stale IdP event (`event_time <= last_idp_sync_at`).
- `iam_user_profile_provisional_users_stale` (LLD v10, gauge) — count of `users` rows with `provisional=true` older than the lazy-provision SLA window; scraped from a periodic query.
- `iam_user_profile_signature_erasure_pending` (LLD v10, gauge) — count of `users` rows with `signature_erasure_pending=true`. Populated by BOTH the reconciler pod AND by `runSignatureErasurePendingExporter` in the long-running server so Prometheus sees a stable series across reconciler pod exits.
- `iam_user_profile_signature_erasure_pending_stale` (LLD v10, gauge) — count of rows whose `signature_erasure_pending` has been true longer than the 15-min SLA. Non-zero on a stable window is a stuck-reconciler signal. Populated by `runSignatureErasurePendingExporter`.
- `iam_user_profile_signature_erasure_failed_total{error_reason}` (LLD v10) — reconciler failures. `error_reason` labels: `list_error`, `delete_primary`, `delete_replica`, `clear_flag`. Alert authors must split PromQL by reason to distinguish AWS-side failures from DB-side ones.
- `iam_user_profile_processed_events_duplicates_total{consumer}` — legacy Tier 3 duplicate-message counter; **deprecated**, kept during parallel-emit compat window alongside `platform_duplicate_messages_total`.
- `iam_user_profile_unknown_event_acknowledged_total{consumer, event_type}` — inbound events with no handler registered, acked forward-compat.

**Compliance-metric exporters (LLD v10)** — all use the `sysPool` (`SYSTEM_DATABASE_URL`, BYPASSRLS role) so cross-tenant reads succeed:

- `runRLSViolationExporter` — every 5 min, scrapes `rls_violation_log.occurred_at`, groups by `violation_type`, updates `iam_rls_violations_total`.
- `runProvisionalStaleExporter` — every 5 min, counts `users WHERE provisional AND created_at < now()-15min`, sets `iam_user_profile_provisional_users_stale` gauge.
- `runSignatureErasurePendingExporter` — every 5 min, sets both the pending and pending-stale gauges from long-running server pods (the CronJob-only path was unreliable because the reconciler pod exits between scrapes).

**Alerts (LLD v10):**

- `SignatureErasurePending` (Critical) — `iam_user_profile_signature_erasure_pending > 0` for > 15 min.
- `SignatureErasurePendingStale` (Critical) — `iam_user_profile_signature_erasure_pending_stale > 0` sustained → the reconciler is stuck; GDPR SLA is at risk.
- `SignatureErasureFailing` (Critical) — `rate(iam_user_profile_signature_erasure_failed_total[30m]) > 0`; split by `error_reason` to route the page (`delete_replica` → IAM/CRR config; `clear_flag` → DB unreachable; etc.).
- `StaleIdpSyncSpike` (Warning) — `rate(iam_user_profile_stale_idp_sync_skipped_total[10m])` sustained above baseline (indicates out-of-order Keycloak webhook delivery).
- `ProvisionalUsersStale` (Warning) — `iam_user_profile_provisional_users_stale > 0` (rows stuck in `provisional=true` past SLA).
- `RLSCrossTenantAccess` (Critical) — `iam_rls_violations_total{violation_type="cross_tenant_access"}` increases at all; **pages on first occurrence** (no threshold, no `for:` window).
- `RLSMissingGUC` (Warning) — `iam_rls_violations_total{violation_type="missing_or_invalid_guc"}` increasing (pool/middleware misconfiguration).
- `IAMUserProfileConsumerHandlerFailing` (Warning) — `rate(platform_messages_failed_total{domain="iam"}[5m]) > 0` for 5 min; handler errors leave SQS messages on the queue for redelivery and eventually exhaust `MaxReceiveCount`, routing to DLQ.
- `IAMUserProfileConsumerNotProcessing` (Critical) — messages received but none processed for 10 min; indicates a stalled or panic-looping consumer handler.

**Important:** HTTP error-rate alerts (`IAMUserProfileHighErrorRate`, `IAMUserProfileCriticalErrorRate`) use `status_class="5xx"` — this is the label platform-gincommon v1.3.0 emits. Using `status=~"5.."` matches nothing and makes the alert permanently silent.

## Tracing & logging

- OTel OTLP initialized by `gincommon.InitTracingFromEnv()`.
- One outbound HTTP call: `GET /api/internal/models` to RAG & Generation Service (startup + 5-min TTL).
- Logs are Zap-structured, carry `trace_id`, `tenant_id`, `user_id`, never log PII/signature keys/URLs.

## Health

- `/healthz` — liveness (always 200 if process up).
- `/readyz` — checks `pool.Health()` + Valkey (degraded-but-ready if cache down).
- `terminationGracePeriodSeconds: 75` — 30 s HTTP drain + 30 s outbox drain + 15 s buffer (see `deploy/helm/values.yaml`).

## Graceful shutdown order (LLD v10 correction)

`cmd/server/main.go` orders shutdown steps deliberately:

1. `srv.Shutdown(shutdownCtx)` — stop accepting HTTP, drain in-flight (30 s).
2. `outboxRunner.Stop()` — publishes events committed before shutdown; honours `OUTBOX_DRAIN_TIMEOUT`.
3. `cancelBackgroundWork()` — cancels the ctx used by OOO sweep, exporters, SQS consumer.
4. `sqsConsumer.Stop()` — waits for in-flight handlers.
5. `cache.Close()` — after every HTTP-driven cache read has completed.

Step 2 MUST come before step 3. The outbox Runner respects the ctx passed to `Start()`, so cancelling before `Stop()` would turn its `DrainTimeout` into a no-op and drop events committed during the HTTP-drain window.

## Signature erasure reconciler (LLD v10)

- Deployed as a Kubernetes CronJob (`deploy/helm/templates/signature-erasure-cronjob.yaml`), schedule **every 5 minutes**.
- Binary: `cmd/reconciler/main.go`; consumes `signature_erasure_service.go`. Defaults `APP_NAME` to `iam-user-profile-reconciler` (distinct from `cmd/server`'s `iam-user-profile`) so the two binaries' metrics/traces carry different `service` labels instead of colliding under one name; calls `gincommon.ObservabilityMiddlewares` + `metrics.Register()` at startup even though this binary has no gin engine/`/metrics` endpoint of its own (the collectors still need to exist because the job increments them), and wraps the reconcile run in its own OTel span (`reconciler.signature-erasure`).
- Uses the **sysPool** (`SYSTEM_DATABASE_URL`, BYPASSRLS role) for the cross-tenant `ListSignatureErasurePending` / `ClearSignatureErasurePending` queries. Falls back to the app DSN with a warning in dev; production must set `SYSTEM_DATABASE_URL` or the reconciler is a silent no-op under RLS.
- **Cross-region CRR erasure (LLD §8.7 K2):** when `S3_REPLICA_BUCKET` is set, `ObjectStore.DeleteAllVersions` sweeps both primary and replica buckets before clearing the flag. Failures on the replica are wrapped with a `"replica bucket %q:"` prefix so the reconciler classifies by `error_reason=delete_replica`.
- Required IAM SIDs on the signature bucket (see `deploy/iam/policy.json`):
  - `SignatureVersionedListRequiredByReconciler` — `s3:ListBucketVersions`, `s3:ListBucket`
  - `SignatureVersionedDeleteForGDPRErasure` — `s3:DeleteObjectVersion`, `s3:GetObjectVersion`
  - `SignatureReplicaListForGDPRErasure` + `SignatureReplicaDeleteForGDPRErasure` on the **replica** bucket ARN, scoped by `aws:ResourceTag/GDPRErasureReplica=true` — required only when CRR replica is configured.
- Batch size controlled by `SIGNATURE_ERASURE_RECONCILE_BATCH`.
- End-to-end flow described in `flows-and-concurrency.md`.

## Runbooks

- `docs/runbook-schema-registry.md` — operator runbook for Glue registry drift, schema rollback, IAM permission failures, and the `schema-gov` CLI (LLD v10).

# Configuration

**Key env vars:**

| Variable | Default | Notes |
|---|---|---|
| `APP_NAME` | — | Service name, used in logs |
| `APP_ENV` | `""` (production) | `dev`/`staging`/`prod`; affects OTel defaults |
| `APP_PORT` | `8080` | HTTP listen port |
| `DATABASE_URL` | — | Full DSN; takes precedence over `PG_*` vars |
| `PG_HOST` | `localhost` | |
| `PG_PORT` | `5433` | Points to PgBouncer in local dev; set to `5432` for direct Postgres |
| `PG_BOUNCER_MODE` | `true` | Set `true` when pool routes through PgBouncer (enables simple-query protocol); required in local dev |
| `MIGRATION_DATABASE_URL` | — | Direct Postgres DSN for migrations; bypasses PgBouncer (advisory locks are session-scoped). Falls back to `DATABASE_URL`/`PG_*` if unset |
| `SYSTEM_DATABASE_URL` | — | **LLD §4.4** BYPASSRLS pool DSN — used by the erasure reconciler, OOO expiry sweep, and compliance-metric exporters (`runProvisionalStaleExporter`, `runSignatureErasurePendingExporter`, `runRLSViolationExporter`). Must target a role with `BYPASSRLS` (e.g. `user_profile_migrator` or `admin_readonly`). Falls back to `DATABASE_URL` in dev with a startup warning; cross-tenant queries then return 0 rows under RLS |
| `PG_USER` | — | Required if `DATABASE_URL` unset |
| `PG_PASSWORD` | — | Required if `DATABASE_URL` unset |
| `PG_DBNAME` | — | Required if `DATABASE_URL` unset |
| `PG_SSLMODE` | `require` | Set to `disable` for local dev |
| `PG_MAX_CONNS` | `10–20` | Pool size per pod instance |
| `PG_MIN_CONNS` | `0` | Required under PgBouncer txn pooling |
| `PG_SLOW_QUERY_THRESHOLD` | `200ms` | Slow-query log threshold |
| `VALKEY_URL` | `localhost:6379` | Redis connection string |
| `SNS_TOPIC_ARN` | — | `iam-user-events` topic ARN |
| `SQS_QUEUE_URL` | — | Inbound `TenantOffboarded` consumer queue; leave empty and the consumer idles with a single INFO log on startup (dev/test) |
| `SQS_CONCURRENCY` | `2` | Concurrent message handler goroutines (`eventcfg.LoadSQS`, `platform-events`) |
| `SQS_MAX_MESSAGES` | `10` | Messages per `ReceiveMessage` poll |
| `SQS_WAIT_SECONDS` | `20` | Long-poll wait time |
| `SQS_VISIBILITY_TIMEOUT` | `30s` | Message visibility timeout while a handler runs |
| `OTEL_SERVICE_NAME` | — | Service name for OTel |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `localhost:4317` | OTLP gRPC endpoint |
| `OTEL_EXPORTER_OTLP_INSECURE` | `true` if `APP_ENV=dev`, else `false` | |
| `AWS_REGION` | `ap-south-1` | AWS region |
| `AWS_ACCESS_KEY_ID` | — | AWS credentials (or use IRSA in prod) |
| `AWS_SECRET_ACCESS_KEY` | — | |
| `OUTBOX_POLL_INTERVAL` | `500ms` | Outbox runner poll cycle |
| `OUTBOX_BATCH_SIZE` | `50` | Records per poll cycle |
| `OUTBOX_MAX_ATTEMPTS` | `5` | Before moving to dead-letter |
| `OUTBOX_DRAIN_TIMEOUT` | `30s` | Drain timeout during graceful shutdown |
| `OUTBOX_PUBLISH_CONCURRENCY` | `4` (Helm default; platform default is `1`) | Concurrent SNS publish goroutines |
| `OUTBOX_PUBLISH_TIMEOUT` | (platform default) | Per-message SNS publish timeout |
| `OUTBOX_STARTUP_JITTER` | `0` | Random delay before first outbox poll |
| `OUTBOX_CLAIM_LEASE_DURATION` | (platform default) | LLD v10 explicit env var — lease duration for the outbox claim (how long a claimed batch is invisible to other pollers before it can be re-claimed) |
| `OUTBOX_RETENTION_DAYS` | `8` | Days to retain published `outbox_events` rows before `runner.PrunePublished` deletes them — separate knob from `PROCESSED_EVENTS_TTL_DAYS` below (outbox retention vs. consumer dedup-ledger TTL) |
| `PROCESSED_EVENTS_TTL_DAYS` | `8` | Days to retain processed SQS event IDs (PE-1: strictly > 7-day SQS main-queue lifetime) |
| `CACHE_TTL_SECONDS` | `300` | Base cache TTL in seconds (LLD v10 explicit env var; actual TTL = base ± 30 s jitter) |
| `OOO_SWEEP_INTERVAL_SECONDS` | `60` | CronJob interval for OOO expiry reset |
| `SIGNATURE_ERASURE_RECONCILE_BATCH` | (platform default) | LLD v10 — max `users` rows the reconciler processes per tick |
| `RAG_SERVICE_URL` | — | RAG & Generation Service base URL (LLM model allow-list fetch) |
| `RAG_MODELS_CACHE_TTL` | `5m` | In-process TTL for the allowed model list |
| `S3_BUCKET` | — | Signature bucket name (required for signature endpoints) |
| `S3_PRESIGN_EXPIRY_SECONDS` | `300` | Presigned PUT/GET URL lifetime |
| `S3_REPLICA_BUCKET` | — | **LLD §8.7 K2** cross-region CRR replica bucket name. When set, `ObjectStore.DeleteAllVersions` sweeps both primary and replica during GDPR erasure (S3 does NOT replicate version-specific deletes). Leave empty for single-region deployments |
| `S3_REPLICA_REGION` | — | Region of the replica bucket; if the replica lives in the same region as the primary, leave empty |
| `AWS_ENDPOINT_URL` | — | floci endpoint override for local dev/CI (`http://localhost:4566`); leave empty in prod |
| `GLUE_REGISTRY_NAME` | `iam-events` (local dev default) | Glue Schema Registry name. Safe to set in any environment, including with `PG_BOUNCER_MODE=true` — Glue encoding happens at SNS-publish time via `events.WithCodec` (platform-events v1.4.0), never touching the JSONB outbox. Non-empty by default in `.env-example` since floci includes Glue in its free tier; leave blank for `NoopCodec`. See `api-and-events.md` for details |
| `GLUE_REGISTRY_ARN` | — | Full registry ARN (used by `schema-gov register` CI job) |
| `SCHEMA_GOV_IMAGE` | (workflow-pinned) | Container image for `schema-gov` CLI invocations in CI |
| `BUILD_VERSION` | `dev` | Injected at build; used as the `version` label on all custom counters |

See `.env-example` for full list.

# CI/CD

GitHub Actions (`.github/workflows/`):

1. **validate-test.yml** — on push/PR (single `test` job, steps run in sequence):
   - Race detector + coverage: unit + postgres + integration with `-race`, merges coverage profiles
   - Coverage gate: combined statement coverage ≥ 95%; uploads `coverage.out` artifact, emits `pct` output for `pr-summary`
   - E2E: `make test-e2e` (`test/e2e/`, `-tags=e2e`) — full-stack, self-contained via Postgres/LocalStack testcontainers, no coverage profile. `TestE2E_EventPublishing_GlueEncoding` self-skips (LocalStack Community has no Glue API)
   - Architecture lint: `go-arch-lint` enforces Clean Architecture rules
   - Swagger staleness: `make swag` + diff
   - Schema sync: `schema-gov extract --check`

2. **validate-quality.yml** — on push/PR:
   - `gofmt` check
   - `go mod tidy` drift check
   - `go vet`
   - `golangci-lint` (inline GHA annotations)
   - `govulncheck`
   - `go mod verify`

3. **Additional workflows / jobs:**
   - `build-image` — Hadolint + `.dockerignore` check as its first steps (fail-fast, no separate job), then Docker Buildx build + GHCR cache; `linux/amd64` only
   - `changelog-check` — fails if CHANGELOG.md not updated when source changes
   - `trivy` — CVE scan (CRITICAL/HIGH); SARIF + CycloneDX SBOM
   - `smoke` — smoke tests run via `.github/scripts/smoke-tests.sh` against the built image (not a Go test suite)
   - `pr-summary` — posts Markdown status table on every PR push

4. **Push to `main`** — builds + pushes `linux/amd64` image to GHCR; signs with Cosign keyless signing (Sigstore OIDC); self-verifies signature.

5. **Release (`v*` tags)** — validate → build → CVE scan → SBOM → Cosign sign+verify → **`make schema-verify`** (LLD v10 pre-deploy gate: `schema-gov` verifies that every event type's registered schema name / latest version in Glue matches `api/asyncapi.yaml`; blocks the deploy on drift) → **deploy-gate** (Helm upgrade + rollout verify + 2-min error-rate check; auto-rollback via `helm rollback`) → GitHub Release with semver tags, checksums, SBOM, SLSA provenance. Schema registry jobs register event schemas to Glue via `schema-gov register`.

# Schema Governance (`platform-schemagov`)

Read this before touching anything in `scripts/`, `.github/workflows/schema-registry.yml`, or any
file related to Glue, CloudWatch, or event schema validation.

**Status: migration complete.** All schema-governance logic lives in
`github.com/BCBP-SOLUTIONS-FZC-LLC/platform-schemagov` and is invoked from workflows via
`docker run schema-gov <command>`. The nine scripts that previously implemented governance in
`scripts/` have been removed.

```
platform-schemagov/
  schemagov/core/       — pure validation and classification logic (no I/O, no AWS)
  schemagov/adapters/   — AWS + filesystem I/O (boto3, git, filesystem)
  schemagov/cli/        — CLI commands exposed as `schema-gov`
```

**Rule: keep governance logic out of `scripts/` and out of workflow `run:` blocks. Extend
`platform-schemagov` instead.** When asked to add, extend, or fix schema-governance behavior, the
answer is always: implement it in `platform-schemagov`, expose it as a CLI command, call it from
the workflow via `docker run schema-gov <command>`.

## Local scripts — what remains in `scripts/`

These four files are local dev/build tooling, **not** governance logic, and are not subject to
this migration:

| File | Purpose |
|---|---|
| `scripts/init-db.sql` | Local dev DB setup (roles, extensions) |
| `scripts/init-floci.sh` | floci S3 bucket + SNS/SQS topology + Glue registry bootstrap |
| `scripts/patch-swagger-extensions.py` | Swagger post-processing during `make swag` |
| `scripts/merge_coverage.py` | Merges per-suite coverage profiles for the CI gate |

Do not add any new governance-related file to `scripts/`.

## Rules

**Do:**
- Implement new governance behavior in `platform-schemagov` and call it from the workflow.
- Delete scripts from `scripts/` once their CLI replacement is confirmed working in CI.
- When a script has a bug, fix the `platform-schemagov` module — not the script.
- If `schema-gov` is missing a command you need, say so explicitly and implement the command in
  `platform-schemagov` before wiring it into the workflow.

**Do not:**
- Add new files to `scripts/` for governance logic.
- Modify any script already replaced by a `schema-gov` command.
- Add `pip install`, `python3 -c`, or inline Python governance logic to the workflow.
- Add new `aws` CLI commands or `jq` pipelines inside workflow `run:` blocks.
- Increase bash complexity in `scripts/*.sh` — those files are frozen pending deletion.
- Copy validation logic from one place to another — if it exists in `platform-schemagov`, call it
  from there.
- Add new bash functions to the workflow to work around a missing CLI command.

## Adding new governance behavior

When governance logic is needed that `schema-gov` does not yet support, follow this sequence —
do not skip steps:

1. **Core module** (`platform-schemagov/schemagov/core/your_module.py`) — pure logic, no
   `print()`/`sys.exit()`/`open()`/`boto3`; returns a result dataclass with `errors`/`warnings`
   lists.
2. **Adapter** (`platform-schemagov/schemagov/adapters/your_adapter.py`) — I/O and AWS, client
   injected via `__init__` for testability; returns structured data, raises on failure, never
   prints.
3. **CLI command** (`platform-schemagov/schemagov/cli/commands/your_command.py`) — owns all
   output and exit codes; calls the pure core function and returns `1 if result.errors else 0`.
   Register it in `platform-schemagov/schemagov/cli/main.py`.
4. **Workflow step** — call the new command via `docker run ... "$SCHEMA_GOV_IMAGE" your-command
   [flags]` (see Docker Run Reference below).
5. **Delete the old script** — if this replaces something in `scripts/`, remove it.

### Extraction guidance

When converting an existing `scripts/` file into a `platform-schemagov` module:

| Original pattern | Target pattern |
|---|---|
| `argparse` / `sys.argv` | Remove — CLI layer owns argument parsing |
| `print(...)` | Remove — CLI layer owns output via `cli/output.py` |
| `sys.exit(1)` | Remove — return a result object with `errors: list[str]` |
| `open(path)` / `json.load` | Remove — caller passes parsed dicts |
| `boto3.client(...)` inline | Remove — adapter receives client in `__init__` |
| `subprocess.run(["git", ...])` | Move to `adapters/git.py`, pass result as parameter |
| Inline counters mutated in a loop | Replace with `summarise(results)` post-loop |
| `exit 0` / `exit 1` in bash | Replace with return-value inspection in CLI command |

The core module must be testable without Docker, AWS credentials, or filesystem access.

## Anti-patterns

These indicate the migration is moving in the wrong direction — do not do any of this:

```bash
# ✘  pip install in the workflow — the image has all deps
pip install boto3 check-jsonschema pyyaml

# ✘  inline Python in the workflow
python3 - <<'EOF'
import yaml; spec = yaml.safe_load(open("api/asyncapi.yaml"))
# ... new governance logic ...
EOF

# ✘  new aws CLI command added to a workflow run: block
aws glue list-schemas --registry-id "RegistryName=${REGISTRY_NAME}" ...

# ✘  new file added to scripts/ that implements governance logic
scripts/check-new-lifecycle-rule.py

# ✘  re-introducing a governance script that was already removed
scripts/check-schema-lifecycle.py    # deleted — logic now lives in `schema-gov validate`

# ✘  calling a governance script from a workflow instead of the CLI
python3 scripts/check-schema-lifecycle.py api/asyncapi.yaml
# correct:
docker run ... "$SCHEMA_GOV_IMAGE" validate --asyncapi api/asyncapi.yaml
```

## Docker Run Reference

```yaml
env:
  SCHEMA_GOV_IMAGE: ghcr.io/bcbp-solutions-fzc-llc/platform-schemagov:0.4
```

```bash
docker run --rm \
  -v "${{ github.workspace }}":/workspace \    # repo root → /workspace
  -v "${{ runner.temp }}":/tmp \               # metric JSON files shared between steps
  -e AWS_ACCESS_KEY_ID \
  -e AWS_SECRET_ACCESS_KEY \
  -e AWS_SESSION_TOKEN \
  -e AWS_REGION="${{ vars.AWS_REGION }}" \
  -e GITHUB_ACTIONS \                          # enables ::error:: / ::warning:: annotations
  "${{ env.SCHEMA_GOV_IMAGE }}" <command> [flags]
```

| Command | Fatal on failure | AWS required |
|---|---|---|
| `validate --asyncapi F --schema-dir D` | Yes | No — omit credential env vars |
| `diff --current F --proposed F --schema-name N` | Yes | No |
| `extract --asyncapi F --schema-dir D [--check]` | Yes (`--check` mode fails on drift) | No |
| `changelog --asyncapi F ...` | Yes | No |
| `usage-check --source prometheus --prometheus-url URL ...` | No (always exits 0) | No |
| `usage-check --source disabled` | No (always exits 0) | No |
| `enforce-lifecycle --usage-file F --asyncapi F` | Yes | No |
| `register --registry R --schema-dir D` | Yes | Yes |
| `prune --registry R --env E --output F` | No (dry-run orphan detection) | Yes |
| `metrics --registry R --env E ...` | No (always exits 0) | Yes |

`usage-check` source selection: set `PROMETHEUS_URL` variable to use Prometheus (no AWS
credentials needed); leave it unset to use `--source disabled` (lifecycle enforcement is
skipped). CloudWatch (`--source cloudwatch --namespace NS ...`) is a supported `schema-gov` flag
but is deliberately not wired into this repo's workflow — CloudWatch usage metrics and the
`USAGE_METRIC_NAMESPACE` variable were dropped in favor of Prometheus-only.

The image is built and published from `platform-schemagov` CI. Pin to a digest for production
stability; use `:latest` for development.
