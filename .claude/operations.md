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
- Custom: `up_cache_hits_total`, `up_cache_misses_total`, `up_batch_size`, `up_signature_presign_total`.
- **RLS violation alerts:** Scheduled job queries `rls_violation_log` every 5 min:
  - `rls_violations_total{type="missing_or_invalid_guc"}` (Warning) → pool misconfiguration.
  - `rls_violations_total{type="cross_tenant_access"}` (Critical) → possible attack or service bug.

## Tracing & logging

- OTel OTLP initialized by `gincommon.InitTracingFromEnv()`.
- One outbound HTTP call: `GET /api/internal/models` to RAG & Generation Service (startup + 5-min TTL).
- Logs are Zap-structured, carry `trace_id`, `tenant_id`, `user_id`, never log PII/signature keys/URLs.

## Health

- `/healthz` — liveness (always 200 if process up).
- `/readyz` — checks `pool.Health()` + Valkey (degraded-but-ready if cache down).
- `terminationGracePeriodSeconds: 45` — outbox runner drains before SIGTERM kill.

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
| `OUTBOX_PUBLISH_CONCURRENCY` | `1` | Concurrent SNS publish goroutines |
| `OUTBOX_PUBLISH_TIMEOUT` | (platform default) | Per-message SNS publish timeout |
| `OUTBOX_STARTUP_JITTER` | `0` | Random delay before first outbox poll |
| `OUTBOX_CLAIM_LEASE_DURATION` | (platform default) | Lease duration for outbox batch claim |
| `PROCESSED_EVENTS_TTL_DAYS` | `7` | Days to retain processed SQS event IDs |
| `CACHE_TTL_SECONDS` | `300` | Base cache TTL (actual TTL = base ± 30 s jitter) |
| `OOO_SWEEP_INTERVAL_SECONDS` | `60` | CronJob interval for OOO expiry reset |
| `RAG_SERVICE_URL` | — | RAG & Generation Service base URL (LLM model allow-list fetch) |
| `RAG_MODELS_CACHE_TTL` | `5m` | In-process TTL for the allowed model list |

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

3. **Additional jobs:**
   - `lint-dockerfile` — Hadolint
   - `build-image` — Docker Buildx build + GHCR cache; `linux/amd64` only on PRs, `linux/amd64` + `linux/arm64` on push/manual runs
   - `changelog-check` — fails if CHANGELOG.md not updated when source changes
   - `trivy` — CVE scan (CRITICAL/HIGH); SARIF + CycloneDX SBOM
   - `smoke` — smoke tests against cached image
   - `pr-summary` — posts Markdown status table on every PR push

4. **Push to `main`** — builds + pushes multi-platform image to GHCR; signs with Cosign keyless signing (Sigstore OIDC); self-verifies signature.

5. **Release (`v*` tags)** — validate → build → CVE scan → SBOM → Cosign sign+verify → **deploy-gate** (Helm upgrade + rollout verify + 2-min error-rate check; auto-rollback via `helm rollback`) → GitHub Release with semver tags, checksums, SBOM, SLSA provenance. Schema registry jobs register event schemas to Glue via `schema-gov register`.
