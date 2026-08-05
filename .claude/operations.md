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

- RED metrics per route (rate, errors, duration) from `gincommon` middleware.
- `http_request_timeout_total` counter distinguishes timeout-induced 503s.
- `pgmetrics` query histograms; slow-query log at 200 ms threshold.
- `outbox_leased_total`, `outbox_dead_letters_total` from `platform-events` (alert on DLQ rate > 0).
- `events_oversized_event_type_label_total` (alert on rate > 0 — means event type string is malformed).
- Custom business counters (all labelled by `version` = `BUILD_VERSION`):
  - `iam_users_provisioned_total` — successful profile creations (Provision + lazy EnsureSelfProvisioned).
  - `iam_users_deleted_total` — successful GDPR soft-deletions.
  - `iam_availability_changes_total{status}` — availability status changes, labelled by new status (`available`/`busy`/`ooo`).
  - `iam_signatures_uploaded_total` — successful signature confirmations.
  - `iam_signatures_deleted_total` — successful signature deletions.
  - `iam_stale_idp_sync_skipped_total` (LLD v10) — `PatchIdentity` calls where the recency guard skipped a stale IdP event (`event_time <= last_idp_sync_at`).
  - `iam_provisional_users_stale` (LLD v10, gauge) — count of `users` rows with `provisional=true` older than the lazy-provision SLA window; scraped from a periodic query.
  - `iam_signature_erasure_pending` (LLD v10, gauge) — count of `users` rows with `signature_erasure_pending=true`. Populated by BOTH the reconciler pod AND by `runSignatureErasurePendingExporter` in the long-running server so Prometheus sees a stable series across reconciler pod exits.
  - `iam_signature_erasure_pending_stale` (LLD v10, gauge) — count of rows whose `signature_erasure_pending` has been true longer than the 15-min SLA. Non-zero on a stable window is a stuck-reconciler signal. Populated by `runSignatureErasurePendingExporter`.
  - `iam_signature_erasure_failed_total{version, error_reason}` (LLD v10) — reconciler failures. `error_reason` labels: `list_error`, `delete_primary`, `delete_replica`, `clear_flag`. Alert authors must split PromQL by reason to distinguish AWS-side failures from DB-side ones.
  - `iam_rls_violations_total{violation_type}` (LLD v10) — Prometheus counter re-exported from `rls_violation_log` by the in-process exporter (see below); labels: `missing_or_invalid_guc`, `cross_tenant_access`.
- **Compliance-metric exporters (LLD v10) — all use the `sysPool` (`SYSTEM_DATABASE_URL`, BYPASSRLS role) so cross-tenant reads succeed:**
  - `runRLSViolationExporter` — every 5 min, scrapes `rls_violation_log.occurred_at` (renamed from `logged_at` in migration 000028), groups by `violation_type`, updates `iam_rls_violations_total`.
  - `runProvisionalStaleExporter` — every 5 min, counts `users WHERE provisional AND created_at < now()-15min`, sets `iam_provisional_users_stale` gauge.
  - `runSignatureErasurePendingExporter` — every 5 min, sets both the pending and pending-stale gauges from long-running server pods (the CronJob-only path was unreliable because the reconciler pod exits between scrapes).
- **New / updated alerts (LLD v10):**
  - `SignatureErasurePending` (Warning) — `iam_signature_erasure_pending > 0` for > 30 min.
  - `SignatureErasurePendingStale` (Critical) — `iam_signature_erasure_pending_stale > 0` sustained → the reconciler is stuck; GDPR SLA is at risk.
  - `SignatureErasureFailing` (Critical) — `rate(iam_signature_erasure_failed_total[15m]) > 0`; split by `error_reason` to route the page (`delete_replica` → IAM/CRR config; `clear_flag` → DB unreachable; etc.).
  - `StaleIdpSyncSpike` (Warning) — `rate(iam_stale_idp_sync_skipped_total[10m])` sustained above baseline (indicates out-of-order Keycloak webhook delivery).
  - `ProvisionalUsersStale` (Warning) — `iam_provisional_users_stale > 0` (rows stuck in `provisional=true` past SLA).
  - `RLSCrossTenantAccess` (Critical) — `iam_rls_violations_total{violation_type="cross_tenant_access"}` increases at all; **pages on first occurrence** (no threshold, no `for:` window).
  - `RLSMissingGUC` (Warning) — `iam_rls_violations_total{violation_type="missing_or_invalid_guc"}` increasing (pool/middleware misconfiguration).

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
- Binary: `cmd/reconciler/main.go`; consumes `signature_erasure_service.go`.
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
| `SQS_QUEUE_URL` | — | Not used at MVP (leave empty — consumer idles with a single WARN log on startup) |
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
| `PROCESSED_EVENTS_TTL_DAYS` | `7` | Days to retain processed SQS event IDs (LLD v10 explicit env var; was previously a hard-coded constant) |
| `CACHE_TTL_SECONDS` | `300` | Base cache TTL in seconds (LLD v10 explicit env var; actual TTL = base ± 30 s jitter) |
| `OOO_SWEEP_INTERVAL_SECONDS` | `60` | CronJob interval for OOO expiry reset |
| `SIGNATURE_ERASURE_RECONCILE_BATCH` | (platform default) | LLD v10 — max `users` rows the reconciler processes per tick |
| `RAG_SERVICE_URL` | — | RAG & Generation Service base URL (LLM model allow-list fetch) |
| `RAG_MODELS_CACHE_TTL` | `5m` | In-process TTL for the allowed model list |
| `S3_BUCKET` | — | Signature bucket name (required for signature endpoints) |
| `S3_PRESIGN_EXPIRY_SECONDS` | `300` | Presigned PUT/GET URL lifetime |
| `S3_REPLICA_BUCKET` | — | **LLD §8.7 K2** cross-region CRR replica bucket name. When set, `ObjectStore.DeleteAllVersions` sweeps both primary and replica during GDPR erasure (S3 does NOT replicate version-specific deletes). Leave empty for single-region deployments |
| `S3_REPLICA_REGION` | — | Region of the replica bucket; if the replica lives in the same region as the primary, leave empty |
| `AWS_ENDPOINT_URL` | — | LocalStack endpoint override for local dev/CI; leave empty in prod |
| `LOCALSTACK_AUTH_TOKEN` | — | LocalStack Pro token (local dev only) |
| `GLUE_REGISTRY_NAME` | `""` (NoopCodec) | Glue Schema Registry name. Safe to set in any environment, including with `PG_BOUNCER_MODE=true` — Glue encoding happens at SNS-publish time via `events.WithCodec` (platform-events v1.4.0), never touching the JSONB outbox. See `api-and-events.md` for details |
| `GLUE_REGISTRY_ARN` | — | Full registry ARN (used by `schema-gov register` CI job) |
| `SCHEMA_GOV_IMAGE` | (workflow-pinned) | Container image for `schema-gov` CLI invocations in CI |
| `BUILD_VERSION` | `dev` | Injected at build; used as the `version` label on all custom counters |

See `.env-example` for full list.

# CI/CD

GitHub Actions (`.github/workflows/`):

1. **validate-test.yml** — on push/PR (single `test` job, steps run in sequence):
   - Race detector + coverage: unit + postgres + integration with `-race`, merges coverage profiles
   - Coverage gate: combined statement coverage ≥ 95%; uploads `coverage.out` artifact, emits `pct` output for `pr-summary`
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
