# Changelog

All notable changes to `iam-user-profile` are documented here.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

---

## [Unreleased]

### Changed — BREAKING (ops): migrated to the platform libraries' `platform_*` metrics contract

The platform libraries (platform-gincommon, platform-events, platform-pgcommon;
versions not chosen yet) removed every pre-standard metric name with no
compatibility period, since none had been deployed.

- **Observability identity.** `cmd/server` and `cmd/reconciler` set
  `gincommon.Config{Domain: "iam", Environment: APP_ENV}`; platform-events
  (`events.InitMetrics`) and platform-pgcommon (`pgmetrics.InitWithIdentity`,
  called before any `pgcommon.NewPool` so the pool gauges register) take the
  same identity from `gincommon.MetricsConstLabels()`. Registration warnings
  are logged; an invalid identity aborts startup. Every metric now carries
  `{domain, service, environment}`; `version` is only on `platform_build_info`.
- **APP_ENV vocabulary.** Must be one of `local`, `dev`, `test`, `staging`,
  `prod`. Helm `values.yaml` changes `APP_ENV` from `production` to `prod`
  (and sets `OBSERVABILITY_DOMAIN: iam`); the production checks in
  `validateRequiredEnv` (Valkey TLS) and the docs router (`DocsConfig`) now
  test for `prod`. `.env-example` and docker-compose set `OBSERVABILITY_DOMAIN`.
- **Business metrics** (`internal/adapter/outbound/metrics/business.go`) use
  gincommon's `{domain, service, environment}` const labels for every tier.
  `platform_messages_received_total` drops its `event_type` label (the
  registry approves only `queue`). platform-events now also registers the four
  consumer counters; this service registers them first, so platform-events
  logs four `RegistrationWarning`s and disables its copies (no double count).
- **Monitoring.** Alerts (`deploy/monitoring/app-alerts.yml`, Helm
  `prometheusrule.yaml`), the prometheus-adapter rule and HPA
  (`platform_http_requests_per_second`), and the release health gate query the
  successors: `http_requests_total` → `platform_http_requests_total`,
  `http_request_duration_seconds` → `platform_http_request_duration_seconds`,
  `outbox_dead_letters_total` →
  `platform_dlq_messages_total{operation="outbox_publish"}` (with a
  born-at-1 series guard). Aggregations keep `domain, service, environment`;
  alerts on `proposed` registry metrics carry `metric_status: proposed`.
- **Tests:** `test/dbseed` rows implement `pgx.Rows.TypeMap()` (pgx v5.11,
  via platform-pgcommon).

### Fixed — Docs: tenant offboarding's per-user event fan-out documented as built

- LLD §8.7a, the §14 test matrix and §16 C14 said `TenantOffboarded` emits no
  per-user `UserDeleted` and skips the J1 delegate sweep, contradicting rev
  0.53's changelog and the code. `ScrubTenant` replays the per-user
  `SoftDelete`, so it emits one `UserDeleted` per scrubbed user plus one
  `UserAvailabilityChanged` per still-live delegator cleared — at most 2N
  events for an N-user tenant. Kept deliberately; the LLD (rev 0.54),
  `api/asyncapi.yaml`, `ARCHITECTURE.md` and `.claude/api-and-events.md` now
  match. New unit tests pin both event counts. No behaviour change.

### Fixed — Glue schema versions resolved by definition, not "latest"; refresher removed

- `GlueCodec` now resolves each produced schema's version ID once at startup
  via `glue:GetSchemaByDefinition`, sending the embedded schema in exactly the
  compact form `schema-gov register` uploads (parity-tested against Python),
  and requires `AVAILABLE`. The `GetSchemaVersion(LatestVersion)` prefetch and
  the 5-minute `StartRefresher` stamped events with whatever version was
  newest — wrong during deploy/registration races, after rollbacks, and when a
  schema was registered ahead of deploy. `StartRefresher`,
  `GlueCodec.WithLogger` and `buildGlueCodec`'s logger parameter are removed;
  a definition not registered yet fails startup until `schema-registry.yml`
  registers it (LLD rev 0.53).
- `test/fixtures/floci.go` registered a placeholder definition for all four
  schemas; it now registers the real embedded schemas so the by-definition
  lookup is exercised end to end. New e2e tests cover the rollout case (v1
  still stamped after v2 is registered) and a stale definition failing startup.
- `docs/architecture/mermaid/event-outbox-flow.mmd` failed to render (a `;`
  inside a note is a Mermaid statement separator) — fixed, and its
  `ARCHITECTURE.md` copy re-synced.

### Fixed — Schema governance: delegation_ended.json committed, false-positive Pass 6 warning silenced

- **`internal/eventschema/delegation_ended.json` was never staged after being created locally.**
  The file existed on disk but was untracked — CI's fresh checkout meant it was absent when
  `schema-gov validate` ran its Pass 7 coverage check, causing exit code 1. Committed the file
  (consumer-side governance artifact for `DelegationEnded`, mirroring `tenant_offboarded.json`).
- **`delegation_event_consumer.go` comment triggered a false-positive in schema-gov Pass 6.**
  The comment described the *absence* of strict decoding ("no DisallowUnknownFields") but
  schema-gov's text scan matched the literal string regardless of context. Reworded to
  "lenient (non-strict) mode" — no behaviour change.
- **`Makefile` schema-gov targets now pass `--platform linux/amd64`** to all `docker run`
  invocations. The `platform-schemagov` image is published amd64-only; without the flag the
  schema-pull and validate steps silently chose the wrong architecture on Apple Silicon.

### Added — E2E suite wired into CI

- **`validate-test.yml`'s `test` job now runs `make test-e2e`** (`test/e2e/`, `-tags=e2e`)
  after the existing race+coverage step. Fully self-contained via Postgres/LocalStack
  testcontainers — no external dependency beyond Docker, same as the existing
  postgres/integration suites. A failure here now blocks `trivy`/`smoke`/`push`/release
  exactly like the race detector and coverage gate already do. `TestE2E_EventPublishing_GlueEncoding`
  self-skips (LocalStack Community has no Glue API) — expected, not a failure.
- **Fixed a real bug found while validating this wiring:** `TestE2E_All18APIs_1By1_WithSQSVerification`
  never set `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY`, unlike its sibling e2e tests
  (`TestE2E_SNSFilterPolicies_QueueRouting`, `TestE2E_DLQ_PoisonMessage_E2E13`). Without
  them the AWS SDK's default credential chain fell through to EC2 IMDS, which timed out
  against `169.254.169.254` on every SNS publish attempt — the outbox runner retried
  silently (no `Warn`/`Error` log, since the runner only logs poll-cycle failures, not
  per-message publish failures) and every step's SQS-delivery assertion failed. Fixed by
  adding the same `t.Setenv` calls. Also switched the test's outbox runner to its own
  pool (no `GUCProvider`) and to polling `runner.Ready()` instead of a fixed sleep before
  issuing requests, matching `TestE2E_SNSFilterPolicies_QueueRouting`'s established
  pattern — belt-and-suspenders, not itself the fix for the credential issue.
- **`README.md`/`.claude/operations.md`/`ARCHITECTURE.md`** updated to describe the new
  CI step and document `TestE2E_All18APIs_1By1_WithSQSVerification` (previously undocumented).

### Fixed — Outbox retention conflated with dedup-ledger TTL; observability/library-boundary gaps

- **Outbox pruning used `PROCESSED_EVENTS_TTL_DAYS` instead of its own retention setting.**
  `runMaintenanceSweep` (`cmd/server/main.go`) called `runner.PrunePublished` with the SQS
  consumer's dedup-ledger TTL — a value with no relationship to how long published
  `outbox_events` rows should be kept. Added a dedicated `OUTBOX_RETENTION_DAYS` env var
  (default `8`, documented in `README.md`/`.claude/operations.md`, wired into
  `.env-example` and `deploy/helm/values.yaml`) and pass it to `PrunePublished` instead.
- **`cmd/reconciler/main.go` never wired Postgres pool/query metrics onto gincommon's
  registerer**, unlike `cmd/server`. Added `pgmetrics.InitWithRegisterer(serviceName,
  buildVersion, gincommon.MetricsRegisterer())` so the reconciler's DB metrics are
  collected the same way the server's are.
- **Logs could silently bypass the gincommon-backed sink.** `internal/core/service/logging.go`'s
  `contextLogger` fell back to `slog.Default()` (writing to stderr via Go's stdlib `log/slog`,
  not through `platform-gincommon`) whenever a service was constructed without `WithLogger`.
  Removed the fallback — a nil logger is now a true no-op, matching `iam-org-membership`'s
  convention. Production wiring always calls `WithLogger` with gincommon's `logger.NewLogger`,
  so this only changes behavior for services built without it (mostly tests).
- **Duplicate local interfaces removed** in favor of the single `internal/core/port` versions:
  `service.TxRunner` (`internal/core/service/helpers.go`) and `postgres.Logger`
  (`internal/adapter/outbound/postgres/logger_adapter.go`) were structurally identical
  to `port.TxRunner`/`port.Logger` and are now just that type directly.
- **`internal/adapter/outbound/eventbus/codec.go` defined its own `NoopCodec`**, duplicating
  `platform-events/pkg/events.NoopCodec` byte-for-byte. Removed the local type; every call
  site (production and tests) now uses `events.NoopCodec` directly.

### Changed — Local dev AWS emulator swapped from LocalStack to floci

- **`docker-compose.yml`'s `localstack` service replaced by `floci` + a new `floci-ui`**
  web console (`http://localhost:4503`), matching the swap `iam-org-membership` and
  `iam-delegation` already made. floci is an open-source (MIT), always-free drop-in
  LocalStack replacement that includes Glue Schema Registry in its free tier — local dev
  now exercises the real `GlueCodec` wire format by default instead of falling back to
  `NoopCodec`. `.env-example` now defaults `GLUE_REGISTRY_NAME=iam-events` /
  `GLUE_REGISTRY_ARN` to real values and no longer has `LOCALSTACK_AUTH_TOKEN`;
  `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` changed from `localstack`/`localstack` to
  `test`/`test` (floci's compat image convention).
- **`docker-compose.pro.yml` deleted** — no longer needed; floci needs no Pro-tier split
  to get Glue.
- **`scripts/init-localstack.sh` renamed to `scripts/init-floci.sh`** and rewritten
  against the plain `aws` CLI (floci's compat image, not `awslocal`) — same S3 bucket,
  SNS topic, fan-out queues, and Glue registry topology as before.
- **`Makefile`'s `docker-up-pro` target removed.** `make docker-up` now starts
  `floci`/`floci-ui` alongside Postgres/PgBouncer/Valkey.
- Not changed: `test/fixtures/localstack.go`/`localstack_snssqs.go` and the e2e/postgres
  testcontainers suites, which pull `localstack/localstack:3` directly via
  testcontainers-go for CI — a separate concern from the `make docker-up` local dev
  stack. No production code, API, or event schema changed.

### Added — Test coverage expansion, internal availability route documented

- **New unit tests raising statement coverage** across several previously-thin packages:
  `WithLogger` setter coverage for `availability_service`, `llm_context_service`,
  `preferences_service`, `provisioning_service`, `signature_erasure_service`, and
  `user_service`; `internal/adapter/inbound/http/middleware_coverage_test.go`; a white-box
  `internal/adapter/outbound/eventbus/validating_codec_internal_test.go`; a white-box
  `internal/adapter/outbound/postgres/scan_helpers_test.go`; and a large new
  `test/unit/handler` suite (`coverage_gaps_zero_percent_test.go`,
  `coverage_remaining_gaps_test.go`) plus a new e2e `test/e2e/all_apis_sqs_test.go`. No
  production behavior changed — test-only additions.
- **`AvailabilityHandler.InternalPutAvailability`** (`internal/adapter/inbound/http/availability_handler.go`)
  — a thin, swaggo-annotated wrapper around the existing `PutAvailability` handler, added
  purely so `PUT /internal/users/{id}/availability` (an iam-system–gated route that already
  existed in `router.go`, wired to `PutAvailability` directly) shows up in the generated
  Swagger docs under the Internal tag — it was previously undocumented there.
  `docs/swagger/*` regenerated to match.
- **`test/unit/s3/lld_v10_test.go` renamed to `object_store_test.go`** — Go test-file naming
  convention, no content change beyond the rename.

### Fixed — go-arch-lint config drift (parallel to the `apispec`/`glueformat` fix below)

- Independently registered the `api` package (as `api_spec`) and `internal/glueformat` as
  `.go-arch-lint.yml` components on this branch, before it merged the equivalent fix already
  on `main` (which named the same package-embed component `apispec`) — the merge kept this
  branch's `api_spec` name; both fixes are functionally identical, just named differently.

### Security

- **`.env-example`'s `LOCALSTACK_AUTH_TOKEN` had a real token value accidentally committed** —
  replaced with an empty placeholder. This only scrubs the current file; the prior value
  remains in git history and should be rotated if it was ever a live token.

### Fixed — schema-gov extract drift (missing consumed-event schema file)

- **`internal/eventschema/tenant_offboarded.json` was missing**, failing CI's
  `schema-gov extract --check`. `schema-gov` extracts a schema file for every message in
  `api/asyncapi.yaml` — published or consumed, no filter — so this service's *consumed*-only
  `TenantOffboardedPayload` (produced by `iam-realm-provisioner`) needed a file too.
- **Widened `TenantOffboardedPayload` in `api/asyncapi.yaml`** to match the real owner's fields
  (`tenant_id`, `realm`, `export_s3_key`, `offboarded_at` — was `tenant_id` only) before
  generating the file, since `schema-registry.yml`'s `register` step pushes every file in
  `internal/eventschema/` to the shared `iam-events` Glue registry unconditionally — an
  as-extracted stub would have pushed an incomplete, competing definition of a schema this
  service doesn't own. Kept `additionalProperties: true` per `schema-gov validate`'s Pass 5
  open-schema guard (platform-wide rule, no `false` allowed) — `iam-realm-provisioner`'s own
  `asyncapi.yaml` currently uses `false` there, which is a bug on their side, not replicated
  here.
- **No Go code changes** — `tenant_offboarded.json` is not `go:embed`'d; `eventschema.ByEventType`
  only covers this service's own four published events. See LLD rev 0.48.

### Fixed — go-arch-lint cross-adapter dependency violations

- **`.go-arch-lint.yml` had drifted from the actual package layout** and CI's `go-arch-lint` job
  started failing: `api/embed.go` was never registered as a component, and two real cross-adapter
  import edges had crept in as the codebase grew (`adapters_inbound` importing `adapters_outbound`,
  and one `adapters_outbound` member importing another — both forbidden by the archfile). Fixed as
  code changes, not linter suppressions, mirroring the equivalent fix already shipped in
  `iam-org-membership`.
- **New `internal/glueformat` package** — the Glue wire-format header logic (`PrependHeader`/
  `StripHeader`) extracted out of `eventbus/codec.go`, plus `glueformat.DecodeCodec` replacing
  `eventbus.GlueDecodeCodec` (see the "Added" entry above). The inbound SQS consumer
  (`user_event_consumer.go`) now depends on this no-internal-deps leaf package instead of the
  outbound `eventbus` package.
- **`internal/core/port/tx_runner.go` now owns `WithTx`/`TxFromContext`** (the `pgx.Tx` context
  accessor), moved out of `internal/adapter/outbound/postgres/db.go` — `postgres.WithTx`/
  `TxFromContext` remain as thin re-exports for existing call sites. `eventbus.Publisher.Enqueue`
  now calls `port.TxFromContext` directly instead of importing the `postgres` package.
- **New `apispec` component** (`in: api`) added to `.go-arch-lint.yml`, matching
  `iam-org-membership`'s naming, so `internal/adapter/inbound/http/asyncapi.go`'s embed of
  `api/embed.go` is a recognized dependency rather than an untracked import.
- No schema/API/event *behavior* changed anywhere in this fix — only package locations. See LLD
  rev 0.47.

### Changed — Event type names migrated to PascalCase (breaking wire-format change)

- **`user.provisioned` → `UserProvisioned`, `user.updated` → `UserUpdated`, `user.availability.changed` → `UserAvailabilityChanged`, `user.deleted` → `UserDeleted`.**
  Closes a divergence from the HLD's own Event Catalog (§9.4), which has always specified
  PascalCase for every event on the platform including this service's own four, and from every
  sibling IAM service's actual convention (`iam-delegation`'s `DelegationStarted`,
  `iam-realm-provisioner`'s `TenantOffboarded`) — all of which use the HLD's PascalCase name
  verbatim, with no translation layer. This service was the only one that deviated, publishing a
  different string as the wire-level `type`/SNS `EventType` value and translating it to PascalCase
  only at the Glue API boundary. Undertaken now, while this service remains undeployed — this
  becomes a breaking change requiring dual-publish/consumer-migration the moment a real deployment
  or a real consumer exists.
- **Removed `domain.GlueSchemaName(eventType)`** (`internal/core/domain/events.go`) — the event
  type constant IS the Glue schema name now, no translation, matching `iam-delegation`'s
  `domain.event.go` convention. `GlueCodec.fetchVersionID` (`internal/adapter/outbound/eventbus/codec.go`)
  passes the event type directly to `SchemaId.SchemaName`.
- **`internal/eventschema/schemas.go`'s `ByEventType` map** re-keyed to the PascalCase constants.
- **`api/asyncapi.yaml`** updated throughout: `info.description`'s naming-convention text, all four
  messages' `EventType` message-attribute `value:` fields, every SNS filter-policy list, the
  `EventEnvelopeBase.type` enum and its `x-enum-descriptions` keys.
- **`scripts/init-localstack.sh`** — SNS subscription filter policies for `user-authz-q`/`user-wf-q`.
- **`scripts/patch-swagger-extensions.py`** — the `x-events` Swagger extension's per-event `type`
  values and cross-referencing filter strings.
- **Tests updated**: every literal event-type-string assertion across
  `test/unit/eventbus/`, `test/unit/events/`, `test/unit/user_service/`, `test/e2e/`, and
  `test/fixtures/` now uses the PascalCase form. `test/unit/domain/glue_schema_name_test.go` deleted
  (tested the now-removed `GlueSchemaName` function).
- **Docs**: LLD rev 0.46, `ARCHITECTURE.md` (including three mermaid diagrams — one of which
  mistakenly conflated this service's own `UserUpdated` event with Keycloak's unrelated external
  webhook naming during a first-pass mechanical find/replace; caught and corrected before commit),
  `README.md`, `.claude/*.md`. No schema/API *payload* shape changed — only the `type` string and
  the Glue schema name.
- **Cross-service audit (follow-up):** checked every sibling IAM repo for a dependency on the old
  wire value. `iam-delegation` hardcoded `domain.EventUserUpdated = "user.updated"` for its
  delegate-disabled cascade (Bug 2/DLG-D26) — updated to `"UserUpdated"` in the same pass (that
  repo's LLD rev 2.11), since its still-unprovisioned SNS subscription would otherwise have gone
  live already broken. `iam-authz-enrichment` already hardcoded PascalCase in its own consumer and
  `api/asyncapi.yaml` — that integration was silently broken *before* this migration (expecting a
  value this service never sent) and is fixed as a side effect; no changes needed there.
  `iam-org-membership`, `iam-realm-provisioner`, `iam-catalog-admin`, `iam-group-mapping`, and
  `iam-tender-acl` have no dependency on any of these event types.

### Added — Multi-consumer idempotency store, inbound Glue decoding, consumer metrics

- **`port.IdempotencyStore` replaced by `port.ProcessedEventsStore`, generalized from a single
  hardcoded consumer to an explicit `consumer` parameter.** `IsProcessed`/`MarkProcessed` now take
  `(ctx, consumer domain.ProcessedEventsConsumer, eventID string)` instead of
  `(ctx, eventID uuid.UUID)` — `event_id` was always stored as `text`, so the UUID typing was never
  load-bearing. New `domain.ProcessedEventsConsumer` string type with
  `ConsumerTenantLifecycle = "user_event_consumer"` (the legacy wire value,
  kept so existing `processed_events` rows stay valid across deploys) and a
  `postgres.DefaultProcessedEventsConsumer()` accessor. New `internal/core/port/tx_runner.go`
  formalizes the `TxRunner` interface `postgres.TxRunner` already implemented informally.
- **New `MarkProcessedInTx(ctx, tx, consumer, eventID)`** — records the
  dedup row inside a caller-supplied transaction, so a future handler that
  needs to commit its dedup marker atomically with a business write (the
  `iam-org-membership` EVT-14 pattern) can join an existing tx instead of
  opening its own. `MarkProcessed` is now a thin wrapper over it. A new
  `internal/adapter/inbound/consumer/dedup.go` extracts this alongside `skipDuplicate`/`ackUnknown`
  as shared helpers so a future second consumer doesn't reimplement the check-then-act,
  mark-last pattern; `user_event_consumer.go` was restructured from a free function into a
  `UserEventConsumer{scrubber, dedup, tx, log}` struct with a `Handle` method built on top of them.
- **New `eventbus.GlueDecodeCodec`** — a decode-only `events.Codec` with no
  Glue client, registry name, or schema names; stripping the 18-byte Glue
  wire header is fully self-describing. Wired into the SQS consumer via
  `events.WithConsumerCodec(eventbus.GlueDecodeCodec{})` so inbound events
  from other Glue-encoding publishers (e.g. `iam-realm-provisioner`'s
  `TenantOffboarded`) decode correctly regardless of this service's own
  publish-side `GLUE_REGISTRY_NAME` configuration. `GlueCodec.Decode` and
  the new codec now share a `stripGlueHeader` helper.
  ***Moved** in a later pass — see "Fixed — go-arch-lint cross-adapter dependency violations"
  below — to `internal/glueformat.DecodeCodec`; same behavior, new package.*
- **Two new Prometheus counters**: `iam_processed_events_duplicates_total{consumer}`
  (incremented when the idempotency pre-check finds an already-processed
  event — IDEMP-4) and `iam_unknown_event_acknowledged_total{consumer, event_type}`
  (incremented when an inbound event has no registered handler and is
  acknowledged without processing, previously logged at `Warn` with no
  metric — the log level for this case is now `Info`, since an
  unrecognised-but-expected event type on a co-produced topic is normal
  forward-compat behavior, not a warning condition).
- **`events.WithConcurrency(concurrency)` and an explicit `Region`** added to
  the SQS consumer's `SQSConfig`.
- **New `internal/adapter/inbound/consumer/guc.go`** — extracts the
  `withTenantGUC` helper (binds a synthetic `iam-system` GUC for a target
  tenant) out of `user_event_consumer.go`, consolidating the pattern for
  reuse by future event handlers on this consumer.
- **New `postgres.SystemPoolConfig(dsn, log)`** helper centralizing the
  BYPASSRLS system-pool config shared by `cmd/server/main.go` and
  `cmd/reconciler/main.go` — forces `PGBouncerMode: true` unconditionally
  (the system pool has no `GUCProvider` and always connects through
  PgBouncer in production; the Go zero-value `false` would silently leave
  it on extended protocol and default `MinConns` to 2, breaking
  transaction-pooling deployments). `cmd/reconciler/main.go` previously
  built this config inline without forcing `PGBouncerMode`.
- **Metrics registry wiring**: `cmd/server/main.go` now explicitly passes
  the same `prometheus.Registerer` gincommon's HTTP metrics use to
  `platform-events`' `events.InitWithRegisterer` and
  `platform-pgcommon/pkg/pgmetrics`' `InitWithRegisterer`, so outbox/consume
  metrics and `pgcommon_*` pool/query instruments land on the same registry
  as gincommon and this service's own business counters instead of an
  implicit/separate one.
- `cmd/reconciler/main.go` now calls `gincommon.Shutdown(log)` on exit. It also defaults `APP_NAME`
  to `iam-user-profile-reconciler` (was `iam-user-profile`, colliding with `cmd/server`'s own
  default) and wraps its run in an OTel span, matching `iam-realm-provisioner`'s reconciler
  convention.
- **`eventbus.Validator` interface and `SchemaValidator` type (`validator.go`) replaced by
  `validating_codec.go`'s `ValidatingCodec`** (type-aliased as `SchemaValidator` so the name stays
  valid in prose/docs). It implements `events.Codec` directly and wraps `inner` (always `NoopCodec`
  at enqueue time), so `eventbus.Publisher.Enqueue` now calls `codec.Encode` purely for its
  validation side effect and discards the returned bytes — the *original* payload is what gets
  marshaled into the envelope. `cmd/server/main.go`'s codec/publisher construction was factored into
  a new `cmd/server/wiring.go` (`buildGlueCodec`, `buildSNSPublisher`); the enqueue-time codec
  (`ValidatingCodec`→`NoopCodec`) and the SNS-publish-time codec (real `GlueCodec` when
  `GLUE_REGISTRY_NAME` is set) are built and passed separately — never to be swapped. New
  `eventschema.ByEventType` map is the single source both codecs' schema lists derive from, so
  adding a new event type no longer needs a second registration step in `eventbus/`.
- **`consumer.New` now takes `eventcfg.SQSConfigEnv`** (`platform-events/pkg/config.LoadSQS()`)
  instead of a bare queue-URL string with hand-parsed `SQS_CONCURRENCY` — `SQS_MAX_MESSAGES`/
  `SQS_WAIT_SECONDS`/`SQS_VISIBILITY_TIMEOUT` are now also env-driven (previously hardcoded
  `MaxMessages: 10, WaitSeconds: 20`, no visibility-timeout override). Added to `.env-example` and
  `deploy/helm/values.yaml`'s `env:` block.

### Changed — Migrations consolidated to a single file

- **`internal/adapter/outbound/postgres/migrations/000002_indexes` through `000006_signature_version_id`
  removed.** The entire schema — extensions, ENUM types, `app_tenant_id()`, all seven tables, every
  index, trigger functions/attachments, RLS (`log_rls_violation`/`rls_check_tenant`/policies), and the
  `admin_readonly` role — now lives in a single `000001_schema.up.sql` / `.down.sql` pair. This service
  has never been deployed, so there was no rolling-upgrade history across the six files worth
  preserving. Verified round-trip (`up` then `down`) against a real PostgreSQL 16 container (clean
  apply, clean teardown, no leftover tables/functions/types) and the full `test/postgres` suite
  (`TestRLSPolicyEnforcement`, `TestRLSOnAvailability*`, `TestRLSForceEnabledOnTenantTables`,
  `TestAppRoleLacksBypassRLS`) passes unchanged against it. `docs/lld/iam-lld-user-profile.md` (rev
  0.40) and every `.claude/`/README/ARCHITECTURE citation of the old per-concern filenames or their
  line numbers were updated to match.

### Fixed — Stale delegation-ownership references (Org & Membership → Delegation Service)

- **`api/asyncapi.yaml`, `ARCHITECTURE.md`, `README.md`, `docs/lld/iam-lld-user-profile.md` (rev 0.41),
  and the `.claude/` reference docs corrected: delegation is owned by the standalone Delegation Service
  (`iam-delegation`), not Org & Membership.** Delegation was extracted from `iam-org-membership` into
  its own service (ADR-0008 Option C) — confirmed against `iam-delegation`'s own README/CLAUDE.md: it
  owns the `delegations`/`delegation_tenant_settings` tables, calls this service's endpoint #18
  (`PUT /internal/users/:id/availability`, DLG-6), and publishes `DelegationStarted`/`DelegationEnded`
  to its own `iam.delegation.events` topic (not `iam.membership.events`) — but several docs in this
  repo still described Org & Membership as the OOO-with-delegation coordinator. No schema/API/event
  *behavior* changed — this service's own endpoint #18 semantics are identical regardless of which
  service calls it; this was a documentation-only correction.

### Fixed — Future-dated OOO no longer activates immediately (cross-service, with `iam-delegation`)

- **`PUT /internal/users/:id/availability` with an `ooo_from` genuinely in the
  future used to flip `status` to `ooo` immediately** — a caller (notably
  the Delegation Service creating a delegation with a future `starts_at`)
  would see the delegator marked OOO, and its delegate start receiving
  routed work, before the leave actually began. `SetAvailability` now keeps
  the caller's *current* status when `ooo_from` is more than clock-skew
  tolerance in the future, persisting the OOO window fields (`ooo_from`,
  `ooo_until`, `delegate_id`, `note`) without flipping `status` yet. A new
  `ActivatePendingOOOAtomic` sweep, run every tick alongside the existing
  `SweepExpiredOOO` (`runOOOSweep` in `cmd/server/main.go`), flips
  `status → ooo` in a single `UPDATE` once `ooo_from` is reached — the same
  statement also handles the case where the service was down through an
  entire OOO window (`ooo_until` already past by the time the row is
  picked up): it clears the stale scheduling fields instead of activating
  a window that already ended. Exposed to the core layer as an optional
  `port.OOOActivator` capability interface (not a new required method on
  `AvailabilityRepository`, to avoid touching every hand-rolled test fake
  that implements it) — `AvailabilityService.ActivatePendingOOO` type-
  asserts for it and no-ops if the repository doesn't implement it. New
  migration `000002_ooo_activation_sweep_index` adds a partial index on
  `(ooo_from) WHERE status <> 'ooo' AND ooo_from IS NOT NULL`. This service
  now defers the status flip regardless of what any caller requests — see
  `iam-delegation`'s `CHANGELOG.md`/`ARCHITECTURE.md` (DLG-D25) for the
  counterpart fix, which independently defers `DelegationStarted` and the
  `SetAvailability` call itself until `starts_at` is reached.

### Fixed — Inbound-delegate sweep published a hardcoded `available` status (Bug 2, cross-service with `iam-delegation`)

- **When a delegate was disabled or soft-deleted, the `UserAvailabilityChanged`
  event published for each affected delegator hardcoded `status: "available"`**
  instead of reading the delegator's actual row — an OOO delegator whose
  delegate got disabled was reported as `available` with no `ooo_from`/
  `ooo_until`, even though they were still genuinely OOO and their `delegate_id`
  pointer had simply been cleared. Root cause: `sweepInboundDelegatesTx`
  built the event from a synthetic `domain.Availability{Status:
  AvailabilityAvailable}` rather than the row `ClearInboundDelegates` had
  just updated. Fixed by changing `ClearInboundDelegates`'s `UPDATE ...
  RETURNING` to return each affected delegator's full, actual availability
  (status/ooo_from/ooo_until/note, delegate_id now nil) instead of bare
  `user_id`s — `port.AvailabilityRepository.ClearInboundDelegates` now
  returns `[]*domain.Availability`, not `[]uuid.UUID` — and building the
  event directly from that real data. Affects both call sites that share
  `sweepInboundDelegatesTx`: `PatchIdentity` (status→disabled) and
  `SoftDelete`.
- **`UserUpdatedPayload` gained an optional `status` field** — previously
  `changed_fields` could say status changed but never what it changed *to*,
  which left any consumer needing to react to a specific status value (e.g.
  "disabled") with no way to do so from this event alone. Populated
  conditionally, mirroring the existing `email` field's pattern. Additive
  and backward-compatible (`additionalProperties: true` on
  `UserUpdatedPayload` in both `api/asyncapi.yaml` and
  `internal/eventschema/user_updated.json`). See `iam-delegation`'s
  `CHANGELOG.md`/`ARCHITECTURE.md` for the Delegation Service side of Bug 2,
  which consumes this new field to end delegations for a disabled delegate.
- **Bug 2a follow-up (no further changes needed on this side):** the wider
  "nobody handles the work" scenario (Sharmila OOO, Priya disabled, no valid
  handler) traced to four sub-gaps across three services. The two attributed
  to this service — the incorrect availability status above, and the
  Delegation Service never ending the affected grant — are both closed by
  this fix and `iam-delegation`'s DLG-D26/DLG-D27 (a new
  `DelegationEscalationRequested` event notifying tenant_admin/tenant_owner).
  The remaining gap — Workflow Service has no fallback when a delegate
  becomes unavailable during an active OOO window — is a separate
  repo/team this session has no code access to; it is documented as a known
  cross-team dependency in `iam-delegation`'s LLD §11.5b, not addressed here.

### Test — Cross-service contract guard (`ValidateOOOWindow` requires `ooo_until` whenever `status=ooo`)

- Found during a production-readiness review that `iam-delegation`'s internal call for creating
  an **open-ended** delegation (no `ends_at`, a first-class case — DLG-4 Extend and its
  review-cron exist only to serve open-ended delegations) sent `status: "ooo"` with no
  `ooo_until` at all. `ValidateOOOWindow` (unchanged — this service's contract was always
  correct) unconditionally rejects that combination with 422 on **both** the public and internal
  `PUT .../availability` routes (one shared handler, `availability_handler.go`), so every
  open-ended delegation create was silently failing in production. Confirmed live (not by
  inspection) with a new test,
  `TestPutAvailability_OOO_NoUntil_IamSystemCaller_ReproducesOpenEndedDelegationCreateFailure`,
  which drives the real handler — not a fake — with an `iam-system`-role request shaped exactly
  like `iam-delegation`'s actual HTTP client output, and observes the real 422 before any fix
  existed. The fix landed entirely on `iam-delegation`'s side (see its matching CHANGELOG entry,
  DLG-D29) — this test now stays as a permanent guard on this service's own validation contract,
  not a marker expected to flip.

### Changed — Metrics moved to a dedicated port

- **`/metrics` no longer shares the API's gin router/port (`APP_PORT`, 8080)** — it now serves
  from a second, independent `http.Server` on its own port (`METRICS_PORT`, default `9090`),
  mirroring `iam-org-membership`'s and `iam-tender-acl`'s identical split. Previously a
  `NetworkPolicy` grant for the monitoring namespace (`networkPolicy.metricsIngress`) had to open
  the *same* port the tenant-facing/gateway API used, since NetworkPolicy filters by port, not
  path — meaning any pod matching that selector had L3/L4 reach to the whole API surface, not
  just `/metrics`. The split closes that gap: `networkpolicy.yaml`'s `metricsIngress` rule now
  targets `service.metricsPort` exclusively.
- `deploy/helm/values.yaml`: added `service.metricsPort: 9090` and `env.METRICS_PORT`;
  `deployment.yaml`/`service.yaml` now declare a second `metrics` container/service port;
  `servicemonitor.yaml`'s endpoint now scrapes the `metrics` port instead of `http`.
  `Dockerfile` now `EXPOSE`s both `8080` and `9090`.

### Changed — Glue encoding moved from outbox-enqueue to SNS-publish time

- **Bumped `platform-events` v1.3.x → v1.4.0.** Adopts the new `events.WithCodec` /
  `events.WithConsumerCodec` publisher/consumer hooks (`pkg/events/publisher.go`,
  `pkg/events/codec.go`) so wire-format encoding of an envelope's payload happens
  immediately before SNS publish, not at outbox-enqueue time.
- **Glue Schema Registry encoding now happens at SNS-publish time, not at
  outbox-enqueue time.** `internal/adapter/outbound/eventbus/codec.go`'s
  `GlueCodec` and `NoopCodec` now implement `events.Codec` directly (`Encode` takes
  `json.RawMessage`; both gained a `Decode` method for interface completeness) and
  are wired into `cmd/server/main.go`'s `events.NewSNSPublisher(..., events.WithCodec(rawCodec))`
  call, rather than into the outbox publisher. `outbox_events.payload` now always
  contains plain, schema-validated JSON — never a Glue-encoded binary header —
  regardless of whether `GLUE_REGISTRY_NAME` is set. This resolves the
  architectural limitation where `GlueCodec`'s binary 18-byte header broke
  `outbox_events.payload` (JSONB) under `PGBouncerMode`.
- **Removed the `main.go` startup panic** that forbade `GLUE_REGISTRY_NAME` and
  `PG_BOUNCER_MODE=true` from being set simultaneously — the conflict no longer
  exists, since Glue encoding never touches the transactional outbox.
  `GLUE_REGISTRY_NAME` can now be safely set in every environment, including
  production (where Helm defaults `PG_BOUNCER_MODE=true`).
- **Renamed `ValidatingCodec` → `SchemaValidator`**
  (`internal/adapter/outbound/eventbus/validating_codec.go` →
  `.../validator.go`). It no longer wraps or delegates to a wire-format `Codec` —
  it only validates a payload against its registered JSON Schema via the new
  `Validate(ctx, eventType, payload) error` method (previously a three-return
  `Encode` that delegated to an inner codec). `NewValidatingCodec(inner)` →
  `NewSchemaValidator()` (no `inner` argument).
- **`eventbus.Publisher`** now depends on a narrow `Validator` interface
  (`Validate(ctx, eventType, payload) error`) instead of the local `Codec`
  interface (removed — `Publisher` and `GlueCodec`/`NoopCodec` now use
  `platform-events/pkg/events.Codec` directly where a codec is still needed).
  `Publisher.Enqueue` no longer sets `SchemaID` on the envelope at enqueue
  time — the SNS publisher's configured `events.Codec` sets it at publish time.

## [0.1.0] - 2026-07-29

First tagged release. `v0.1.0` is the first version tag this repo has
actually pushed.

### Changed — dependency bumps & test/tooling fixes

- **`platform-pgcommon` v1.1.1 → v1.1.2, `platform-gincommon` v1.2.0 → v1.2.1,
  `platform-events` v1.3.0 → v1.3.1.** All three close outstanding
  `govulncheck` findings (Go toolchain, `golang.org/x/text`, `grpc`).
  `platform-events` v1.3.1 additionally fixes `OutboxRecord.Payload`'s
  `[]byte`/JSONB encoding mismatch under `PGBouncerMode` (SQLSTATE 22P02) at
  the source.
- **New `test/postgres/outbox_pgbouncer_test.go`** — regression test that
  exercises `eventbus.Publisher.Enqueue` against a real Postgres with
  `PGBouncerMode: true` (`pgx.QueryExecModeSimpleProtocol`), the one protocol
  mode no existing test covered. Verified it reproduces the SQLSTATE 22P02
  failure when `insertEnvelope`'s payload param is reverted to `[]byte`.
- **Fixed `TestE2E_DLQ_PoisonMessage_E2E13`** — LocalStack evaluates a queue's
  `RedrivePolicy` lazily, only when a receive is next attempted against the
  source queue, unlike real AWS SQS's background sweep. The test now resets
  visibility after every attempt (including the last) and issues one explicit
  receive to trigger the evaluation before checking the DLQ.
- **`make test-smoke`** now builds `iam-user-profile-ci-test` locally first
  (mirroring CI's `smoke` job) instead of failing with "No such image" —
  the script only inspects/runs an already-built image, it never makes an
  HTTP request.

Aligns implementation with LLD v10 (iam-lld-user-profile-v10-updated). All
changes are grouped by the LLD sign-off item (§16 C) they resolve, followed by
non-C-item alignment work.

### Added — resolved sign-off items

- **C5 (J1) — inbound delegate-pointer sweep on delete/disable.**
  `AvailabilityRepository.ClearInboundDelegates(tenantID, targetUserID)` walks
  `user_availability` and nulls every `delegate_id` pointing at the target,
  returning the affected user IDs. `ProvisioningService.SoftDelete` and
  `PatchIdentity` (when status transitions to `disabled`) call
  `sweepInboundDelegates`, which emits `UserAvailabilityChanged` per delegator
  and invalidates their `up:user:{tenant}:{delegator}` cache keys. New partial
  index `idx_user_avail_delegate` on `(tenant_id, delegate_id) WHERE
  delegate_id IS NOT NULL` (migration 000023) supports the sweep query.

- **C7 (J3) — provisional-user staleness alert.** New Prometheus gauge
  `iam_provisional_users_stale` + alert `IAMUserProfileProvisionalUsersStale`
  in `deploy/helm/templates/prometheusrule.yaml`. Non-zero for 15 minutes
  → warn.

- **C9 (K1) — delegator cache eviction after sweep.**
  `sweepInboundDelegates` iterates the `RETURNING user_id` result set and
  post-commit issues `cache.Delete(up:user:{tenant}:{delegator},
  up:llmctx:{tenant}:{delegator})` for each delegator — the missing piece from
  the earlier J1 fix that left stale "delegating to Deleted user" projections
  for up to the 300s TTL.

- **C10 (K2) — durable version-complete GDPR signature erasure.** New column
  `users.signature_erasure_pending BOOLEAN` (migration 000023, partial index
  `idx_users_sig_erasure` on `(id, tenant_id) WHERE
  signature_erasure_pending = true`) set transactionally in
  `user_repository.SoftDelete` whenever `signature_key` was non-null. The
  previous best-effort `objectStore.Delete` call is removed. New standalone
  binary `cmd/reconciler` walks the pending set, deletes every S3 version +
  delete marker via `ObjectStore.DeleteAllVersions` (uses
  `ListObjectVersions` + batched `DeleteObjects`), and clears the flag only on
  confirmed erasure. Runs as a Kubernetes CronJob every 5 minutes
  (`deploy/helm/templates/signature-erasure-cronjob.yaml`; the Dockerfile now
  bakes the `reconciler` binary alongside the server). Two new metrics:
  `iam_signature_erasure_pending` (gauge) + `iam_signature_erasure_failed_total`
  (counter), each with a page-level alert.

- **C11 (L1) — field-level phone minimization on cross-user reads.** New
  helper `canSeePhone(rc, targetUserID)` in
  `internal/adapter/inbound/http/user_handler.go`. `toUserResponse` now takes
  a `showPhone bool` parameter; phone is emitted only when the caller is self
  or holds `tenant_admin` / `tenant_owner`. Applied to `GET /users/:id`, the
  self-provision path, `POST /users:batch`, and `PATCH /users/:id`. Internal
  iam-system handlers pass `showPhone=true` since they operate on behalf of
  authorised services.

- **C12 (L2) — IdP recency guard on `PATCH /internal/users/:id`.** New nullable
  column `users.last_idp_sync_at TIMESTAMPTZ` (migration 000023). New DTO field
  `PatchIdentityRequest.event_time`; `PatchIdentityInput` gained a matching
  `EventTime *time.Time`. `ProvisioningService.PatchIdentity` now returns
  `PatchIdentityResult{User, Skipped}` — when `event_time <=
  users.last_idp_sync_at` the request is a 200 no-op and no `UserUpdated`
  event fires. New counter `iam_stale_idp_sync_skipped_total` +
  `IAMUserProfileStaleIdpSyncSpike` alert. Applied event_time is stamped via
  `UserRepository.TouchLastIdpSync` in the same transaction that persists the
  update.

### Added — non-C-item LLD alignment

- **§4.3 RLS hardening (migration 000024).** `rls_check_tenant` now `STRICT`
  + `SET search_path = public`; distinguishes `missing_or_invalid_guc` from
  `cross_tenant_access` (previously both bucketed as `missing_guc`).
  `rls_violation_log` gains forensic columns `user_id`, `session_role`,
  `client_addr`, `application_name`, `query_text` (default via
  `session_user` / `inet_client_addr()` / `current_setting('application_name',
  true)`), plus partial dedup index `idx_rls_violation_log_dedup`.
  `log_rls_violation` captures `current_query()` into the new `query_text`
  column. New metric `iam_rls_violations_total{violation_type}` (counter,
  scraped every 5m by `runRLSViolationExporter` in `cmd/server/main.go`).
  Alerts: `IAMUserProfileRLSCrossTenantAccess` (no `for:` — pages on first
  occurrence), `IAMUserProfileRLSMissingGUC` (warn on 10m sustained rate).

- **§4.5 sync_primary_email trigger.** Now `AFTER INSERT OR UPDATE OF
  is_primary, email, deleted_at` with a `WHEN` guard on
  `IS DISTINCT FROM OLD.*` (migration 000024) so idempotent maintenance
  UPDATEs no longer fire the mirror-to-users write.

- **§4.2 miscellaneous alignments (migration 000023).**
  `user_notification_preferences.created_at` added (LLD §4.2:383).
  `chk_ooo_window` relaxed from `>` to `>=` to permit zero-length windows
  per LLD §4.2:498.

- **§7.3.1 Glue Schema Registry mapping.** Domain event types (dot-notation)
  are translated to PascalCase schema names at the AWS API boundary via
  `domain.GlueSchemaName` (`user.provisioned` → `UserProvisioned`, etc.).
  `GlueCodec.fetchVersionID` uses it before every `GetSchemaVersion` call.
  `scripts/init-localstack.sh` was updated to register under PascalCase too so
  local dev matches production. New `make schema-verify` target checks each
  expected name is present in the target registry pre-deploy.

- **§10.3 presign PUT bound to size.** `ObjectStore.PresignPut` gained a
  `byteSize int64` parameter and binds `ContentLength` into the presigned URL
  so S3 rejects oversized uploads at the edge. `PresignRequest.byte_size`
  (required, 1..1_048_576) added to the DTO.

- **§11.2 metrics catalogue** — five new Prometheus series:
  `iam_stale_idp_sync_skipped_total`, `iam_provisional_users_stale`,
  `iam_signature_erasure_pending`, `iam_signature_erasure_failed_total`,
  `iam_rls_violations_total`. All registered in
  `internal/adapter/outbound/metrics/business.go` with `iam_` prefix
  disambiguated by Prometheus `job` label per C8.

- **§12 configuration.** New documented env vars in `.env-example`:
  `CACHE_TTL_SECONDS`, `OUTBOX_CLAIM_LEASE_DURATION`,
  `PROCESSED_EVENTS_TTL_DAYS`, `SIGNATURE_ERASURE_RECONCILE_BATCH`.

- **`deploy/iam/`** — new IAM policy reference (`policy.json`,
  `policy.tf.example`, `README.md`) documenting the two v1.1 SIDs required for
  the erasure reconciler (`s3:ListBucketVersions` on the bucket,
  `s3:DeleteObjectVersion` + `s3:GetObjectVersion` on objects).

- **`docs/runbook-schema-registry.md`** — operator runbook covering pre-deploy
  `make schema-verify`, CrashLoopBackOff behavior on missing schema, and the
  new-event-type checklist.

### Changed — API (breaking for the two-phase signature flow)

Signature endpoint DTOs updated to match LLD §5.4 (10)(11)(14) verbatim:

| Endpoint | Field change |
|---|---|
| `POST /users/:id/signature` | Request: `byte_size` (int, required) added |
| `POST /users/:id/signature` | Response: `expires_in_seconds` → `expires_in`; `max_file_size_bytes` removed |
| `PUT  /users/:id/signature` | Request: `signature_image_hash` → `sha256` |
| `PUT  /users/:id/signature` | Response: `updated_at` added |
| `GET  /internal/users/:id/signature` | Response: `url` → `signature_url`; `user_id` + `updated_at` added; `expires_in_seconds` removed |
| `GET  /internal/users/:id/llm-context` | Response: `tenant_id` + `availability_status` removed (LLD §5.4 (13) exact field set) |
| `POST /users:batch` | Path: was `POST /users/batch`; now uses Google custom-method colon syntax per LLD §5.4 (2) — httprouter treats the mid-segment `:` as a literal |
| `PATCH /internal/users/:id` | Request: `event_time` (RFC 3339, optional) added — feeds the recency guard |

Swagger regenerated (`docs/swagger/`) to reflect every rename.

### Fixed

- **`LLD §7.3.1` Glue schema names.** Codec was passing dot-notation event
  types (`user.provisioned`) as the Glue schema name; the registry holds
  PascalCase (`UserProvisioned`). Under the previous mapping, the first event
  publish of each type would fail `GetSchemaVersion` and crash the pod
  through the outbox retry loop. Fixed by the explicit switch in
  `domain.GlueSchemaName`.

- **Signature deletion race.** The pre-C10 code deleted the S3 object
  post-commit best-effort inside the SoftDelete goroutine — a version-aware
  reconciler CronJob is now the single authoritative deleter, so a
  simultaneous re-provisioning cannot race against a stale delete.

- **AsyncAPI SNS `EventType` badge never rendered.**
  `internal/adapter/inbound/http/asyncapi.go:snsEventType()` walked the
  bindings tree looking for `sns.messageAttributes.event_type.value` (snake
  case). `api/asyncapi.yaml` declares the attribute under `EventType`
  (PascalCase, per LLD §7.3), so the walker never matched and the branch on
  `renderMessage` line 517 that emits the `event_type: …` HTML badge was
  dead code. Fixed by trying PascalCase first and falling back to snake case
  for backwards compat. Covered by test `TestAsyncAPIHandler_RendersWithoutPanic`.

### Added — post-v10 hardening (migrations 000025–000031)

These landed after the initial v10 sign-off pass and close the residual
compliance / correctness gaps surfaced by three adversarial audits.

**Migrations**

- **000025** — `users_tenant_username_active_idx` refined to exclude
  empty-string usernames (LLD §4.2 partial-unique semantics).
- **000026** — `ALTER TABLE rls_violation_log DISABLE ROW LEVEL SECURITY`
  (+ `NO FORCE ROW LEVEL SECURITY`). LLD §4.3 requires this so
  `log_rls_violation()` — invoked from RLS policy triggers — cannot
  recurse into itself if the table were ever accidentally re-enabled.
- **000027** — `users.username TEXT → citext`. LLD §4.2:452 mandates
  case-insensitive uniqueness (`"Asha"` and `"asha"` must collide within a
  tenant). The partial unique index `users_tenant_username_active_idx` is
  dropped + recreated on the new column type.
- **000028** — `rls_violation_log.logged_at → occurred_at` rename. LLD §4.3
  names the audit timestamp `occurred_at`; the initial migration used
  `logged_at`. Includes rebuild of `idx_rls_violation_log_dedup` and
  `rls_violation_log_logged_at_idx → rls_violation_log_occurred_at_idx`.
  `MaintenanceSweeper.CleanOldRows` / `RLSViolationCounts` updated to
  query the renamed column.
- **000029** — new `admin_readonly` PostgreSQL role (`NOLOGIN BYPASSRLS`)
  with `SELECT` on the five tenant tables plus `rls_violation_log` /
  `processed_events`. LLD §4.3 / §4.4 compliance-support reader; the
  password / IAM mapping is provisioned externally by Terraform.
- **000030** — narrow `idx_users_sig_erasure` from `(id, tenant_id)` to
  `(id)` only. Matches LLD §4.2 partial-index spec; the reconciler scan
  is cross-tenant so tenant_id in the index adds no locality benefit.
- **000031** — `users.job_title DROP NOT NULL`. LLD §8.7 GDPR scrub sets
  `job_title = NULL`; the initial migration declared `NOT NULL DEFAULT ''`
  which forced `SoftDelete` to write an empty string, blurring the
  deleted-vs-empty distinction on dashboards. `scanUser` now reads
  `job_title` via `*string` so pgx can map SQL NULL cleanly.

**Cross-region GDPR erasure (LLD §8.7 K2)**

- New env vars `S3_REPLICA_BUCKET` and `S3_REPLICA_REGION` (see
  `.env-example`, `deploy/helm/values.yaml`).
- `s3.ObjectStore.WithReplica(client, bucket)` — attach a secondary
  BYPASSRLS-scoped client for the replica bucket.
- `s3.ObjectStore.DeleteAllVersions` now sweeps primary AND replica when
  configured; a replica-side failure is wrapped with a
  `"replica bucket %q:"` prefix so the reconciler can classify by
  `error_reason=delete_replica`.
- Deploy plumbing: `deploy/iam/policy.json` adds
  `SignatureReplicaListForGDPRErasure` +
  `SignatureReplicaDeleteForGDPRErasure` SIDs scoped to the replica bucket
  ARN with a `GDPRErasureReplica` tag condition. Deployment +
  signature-erasure CronJob templates surface `signatureErasure.replicaBucket` /
  `.replicaRegion` env vars conditionally.

**BYPASSRLS pool for cross-tenant reads (LLD §4.4)**

- New env var `SYSTEM_DATABASE_URL` — DSN for a privileged
  BYPASSRLS role used by the erasure reconciler, the OOO expiry sweep,
  and the compliance-metric exporters. Falls back to `DATABASE_URL` in
  dev with a `log.Warn` at startup.
- `pgadapter.SystemDSNFromEnv()` + a second `*pgxpool.Pool` (`sysPool`)
  wired in both `cmd/server/main.go` and `cmd/reconciler/main.go`.
- `UserRepository.WithSysPool()` + `MaintenanceSweeper.WithSysPool()` +
  `AvailabilityRepository.NewAvailabilityRepositoryWithSysPool()` route
  cross-tenant queries (`ListSignatureErasurePending`,
  `ClearSignatureErasurePending`, `CountSignatureErasurePending`,
  `CountSignatureErasurePendingStale`, `CountProvisionalStale`,
  `ResetExpiredOOOAtomic`) through the BYPASSRLS pool. Without this
  fix the reconciler and OOO sweep were silent no-ops in production
  because RLS filtered out every row.

**Observability additions**

- New gauge `iam_signature_erasure_pending_stale` — count of rows whose
  `signature_erasure_pending` has been true longer than the LLD §11.1
  SLA (15m). Non-zero on a stable window is a stuck-reconciler signal.
- `iam_signature_erasure_failed_total` gains an `error_reason` label
  (`list_error`, `delete_primary`, `delete_replica`, `clear_flag`).
  Alert authors should split PromQL by reason.
- New background workers in `cmd/server/main.go`:
  `runProvisionalStaleExporter` (5-min tick, populates
  `iam_provisional_users_stale`) and `runSignatureErasurePendingExporter`
  (5-min tick, populates both erasure gauges from the long-running
  pod — the CronJob-only path was unreliable because the reconciler
  pod exits between Prometheus scrapes).

**Wire-contract corrections (LLD §5.5 / §8.8 / §17)**

| Endpoint | Before | After |
|---|---|---|
| `POST /internal/users` | 201 Created | **200 OK** (LLD §8.8.15) |
| `DELETE /internal/users/:id` | 204 No Content | **200 OK** (LLD §8.8.17) |
| `GET /internal/users/:id/llm-context` (missing user) | 404 | **200 with defaults** — "never 404" contract for RAG |
| Content-Type ≠ `application/json` on write | 400 `invalid_content_type` | **415 `unsupported_media_type`** — HTTP-spec status |
| `PATCH /internal/users/:id` with `status: "deleted"` | Silently promoted to deleted | **422 `invalid_status_transition`** — must use DELETE |
| `ErrorResponse` body | `{code, message, details}` | Hybrid: LLD §17 fields `{error, status, trace_id, request_id}` + legacy fields for backwards compatibility |
| Notification prefs responses | `gin.H{}` untyped maps | Typed `NotifPrefsListResponse` |
| Notification prefs with empty `channels[]` | `422 invalid_channel` | **200** — LLD §5.4(9) treats empty as "muted" |

Handler-side changes: `RequireJSONContentType()` middleware
(returns 415), `newErrorResponse()` helper populates every ErrorResponse
call site with LLD fields, `defaultLLMContext()` fallback swallows
`ErrUserNotFound` on the llm-context path, `safeBindErrMessage()`
sanitises `json.Decoder` errors before returning them to the client
(closes a PII leak — raw messages could echo request-body values).

**Provisioning `Upsert` idempotency (LLD §5.4 #15)**

- `provisional = false` on enrichment (one-way flip; a replayed
  provisional=true event cannot re-flag the row).
- `source` one-way promotion: `local → federated`, never reversed.
- Overridden fields (`display_name_overridden`, `job_title_overridden`)
  gate the diff so a replayed IdP event against a locally-overridden
  field is a true no-op, keeping `updated_at` / `record_version` stable.
- `ON CONFLICT WHERE` clause includes `users.deleted_at IS NULL` to
  prevent resurrecting soft-deleted users.

**Delegate sweep now transactional (LLD §8.7 J1)**

- `sweepInboundDelegatesTx` runs INSIDE `RunInTx` — the users UPDATE,
  `ClearInboundDelegates`, and per-delegator `UserAvailabilityChanged`
  events all commit atomically. Previously the sweep ran post-commit
  with the parent `ctx`; the tx-bound publisher was absent from that
  scope so events silently dropped. Cache invalidation stays
  post-commit as `invalidateDelegatorCaches`.

**Shutdown order fix**

- `cmd/server/main.go` orders shutdown as: HTTP `Shutdown` →
  `outboxRunner.Stop()` → `cancelBackgroundWork()` → SQS `Stop()` →
  `cache.Close()`. The previous order cancelled the runner's context
  before calling `Stop()`, turning the `DrainTimeout` into a no-op and
  losing events committed during the HTTP-drain window.

**Domain / repository**

- `NotificationPreference.CreatedAt time.Time` added and scanned from
  the repository. Column already existed via migration 000023; the
  domain struct now exposes it.
- `UserRepository.FindByID` and `FindManyByIDs` filter
  `status <> 'deleted' AND deleted_at IS NULL` (LLD §8.7 GDPR
  invisibility contract). The batch handler surfaces filtered IDs
  through the `missing[]` response array.
- `UserRepository.CountSignatureErasurePendingStale(olderThan)` +
  matching stub in the port interface.

### Test coverage

- **Merged coverage: 100.0%** (2,431 / 2,431 statements, zero uncovered
  blocks) — was 84.5% at the start of the v10 work, 97.2% mid-way, and
  99.5% after the first coverage pass. `make test-ci` runs unit +
  postgres + integration in parallel and merges via
  `scripts/merge_coverage.py`.
- **1,195 automated test cases** across `test/unit/`, `test/integration/`,
  `test/postgres/`, `test/e2e/`, and white-box `internal/…_test.go`.
  ~40 new tests added in the coverage push (validation classifiers, OTel
  span branches, sysPool fallback paths, replica-bucket sweep, error_reason
  classification, PATCH `status=deleted` rejection, hybrid ErrorResponse
  request-id sources, tx-bound EnqueueCtx failures).
- New helpers in `internal/adapter/outbound/postgres/scan_helpers.go`
  extract the four `for rows.Next()` loops and the per-row transaction of
  `ResetExpiredOOOAtomic` into unit-testable functions backed by a minimal
  `scanRows` interface and a `txBeginnerFunc` closure. Every DB-driver error
  branch is now reachable from a unit test without introducing a mock DB
  driver dependency.
- New tests in
  `internal/adapter/outbound/postgres/scan_helpers_test.go` and
  `internal/adapter/outbound/postgres/reset_one_row_test.go` cover every
  `rows.Scan` / `rows.Err` / `BeginTx` / `Commit` / `pgx.ErrNoRows` branch
  via inline fake tx implementations (~40 LOC).
- Cross-repository documentation in Excel workbook
  `Testing/User-Profile-Testing(new).xlsx`, sheet `10-July-2026`: 87 delta
  rows (T-01…T-87), every one green.

### Changed — CI job-minute optimization

- **`ci.yml`: removed the standalone `lint-dockerfile` job** — Hadolint and the
  `.dockerignore` existence check now run as the first two steps of
  `build-image` instead. A lint failure now exits before the (much more
  expensive) build step ever starts, and there's no separate job/job-minute
  spent on a ~15-30s check. `trivy`, `smoke`, and `pr-summary`'s `needs:`
  simplified accordingly (now depend on `build-image` directly).
- Fixed a latent bug this surfaced: `.github/scripts/pr-summary.js`'s `rows`
  still referenced the removed `lint-dockerfile` job key — since `allPassed`
  requires every row's `result === 'success'`, an unresolvable key would have
  permanently forced the "some checks failed" headline even when everything
  passed. Merged into the `build-image` row instead. Also corrected a stale
  "linux/amd64 + linux/arm64" claim in the same file's footer (image caching
  has been amd64-only since an earlier change).
- **`ci.yml`: `paths-ignore: ['**.md', 'docs/architecture/**']`** on `push`/
  `pull_request` — commits that only touch Markdown docs or the mermaid
  diagrams no longer trigger the full pipeline (Postgres/Valkey
  testcontainers, race-detector suite, Docker build, 3 Trivy scans). A commit
  touching both docs and code still runs normally.
- **`freeze-watchdog.yml`: collapsed the `[staging, production]` matrix into
  one sequential job** — same per-environment checks, Step Summary, and
  three-tier alerting, but half the billed job-runs for this cron workflow.
  The job now fails if *any* environment hits the critical tier, after
  checking both (matches the prior `fail-fast: false` behavior); Slack
  escalation now loops over just the critical environment(s).
- **`freeze-watchdog.yml`: cron cadence `every 4h` → `daily` (09:00 UTC)** —
  cuts this workflow from ~180 to ~30 job-minutes/month. Kept daily rather
  than weekly: detection latency goes from ~4h to ~24h (still inside the
  `warn_hours=24` tier, so a warning can still fire before `fail_hours=72`
  escalates to critical) rather than up to 7 days, which would have let a
  forgotten freeze block schema registration silently for most of a week.

### Added — RLS-1 durable schema check

- **`TestRLSForceEnabledOnTenantTables`** (`test/postgres/rls_test.go`) —
  queries `pg_class.relrowsecurity`/`relforcerowsecurity` directly for all 5
  tenant-scoped tables (`users`, `user_availability`, `user_llm_preferences`,
  `user_notification_preferences`, `user_emails`) and asserts both are true,
  plus asserts `rls_violation_log` stays RLS-disabled (recursion guard). The
  existing behavioral RLS tests all run as the app role, so they only prove
  `ENABLE ROW LEVEL SECURITY` works — `ENABLE` alone already blocks a
  non-owner role, so those tests would not notice if a future migration
  silently dropped `FORCE ROW LEVEL SECURITY` (which specifically closes the
  table-owner/superuser bypass). Verified the test actually catches the
  regression: temporarily removed one `FORCE` statement from migration
  000004, confirmed the test failed with a clear message on exactly that
  table (and only that table), then reverted.
- **`TestAppRoleLacksBypassRLS`** (`test/postgres/rls_test.go`) — the
  enforcement gate behind MIG-3/RLS-4: queries `pg_roles` and asserts
  `user_profile_app` (the role serving live multi-tenant traffic) has neither
  `BYPASSRLS` nor `SUPERUSER`. Includes `admin_readonly` as a positive
  control — it legitimately *must* have `BYPASSRLS` (LLD §4.3 compliance
  reader) — so the test provably distinguishes true from false rather than
  passing trivially. Verified the regression path: temporarily added
  `BYPASSRLS` to the test fixture's `CREATE ROLE user_profile_app`
  statement, confirmed the new test failed with a clear message, then
  reverted.
