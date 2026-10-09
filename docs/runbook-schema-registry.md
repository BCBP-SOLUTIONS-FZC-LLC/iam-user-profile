# Runbook — AWS Glue Schema Registry state

## The contract

The service resolves its five event schemas' version IDs from AWS Glue once
at startup **by definition** (`eventbus.NewGlueCodec` →
`glue:GetSchemaByDefinition` with each embedded `internal/eventschema/*.json`
file, sent in the exact compact form `schema-gov register` uploads). Each
build therefore stamps the version that describes its own payloads — not the
registry's latest — and the ID is fixed for the life of the pod (no
refresher). Startup fails fast if any definition isn't registered (or isn't
`AVAILABLE`) — the pod will not accept traffic. This is intentional;
publishing an event whose header points at a version that doesn't describe
it silently misleads every consumer downstream.

The four expected schema names in the registry are **PascalCase**, matching the
domain event type constant verbatim — no translation (`domain.GlueSchemaName`
was removed; migrated from dot-notation while this service was still
undeployed, LLD rev 0.46):

| Registered Glue schema name |
|---|
| `UserProvisioned` |
| `UserUpdated` |
| `UserAvailabilityChanged` |
| `UserDeleted` |

Note: the **JSON filenames** in `internal/eventschema/` (`user_provisioned.json`,
etc.) are snake_case to satisfy `schema-gov validate`'s Pass 7 coverage rule
(CHANGELOG.md). They do not dictate the registered Glue schema name — but
schema-gov takes a schema's name from its **file stem** in every command
(`register`, `diff`, `usage-check`, `prune`). So every one of those steps,
in `schema-registry.yml`, `schema-prune.yml` and the Makefile, reads a
PascalCase, produced-only copy staged by
`.github/scripts/stage-produced-event-schemas.sh` into `.tmp/glue-schemas`.
Before this, `register` created `user_provisioned` etc. (names the codec
never looks up, so every pod would fail startup), `diff` always saw "first
registration", lifecycle enforcement never matched an event, and `prune`
listed **every live schema as an orphan** — its `--execute` mode would have
archived and deleted all four.

**Two consumed schemas also live in `internal/eventschema/`:**
`tenant_offboarded.json` (`TenantOffboarded`, produced by Realm Provisioner)
and `delegation_ended.json` (`DelegationEnded`, produced by Delegation).
`schema-gov extract` derives a file for every message in `api/asyncapi.yaml`,
published or consumed alike, and validate's Pass 7 requires them. The
staging script skips both by name, so they are **never** registered in this
service's registry, diffed, usage-classified or pruned — their producers own
them. A file that is neither mapped nor listed as consumed fails the script.

## Pre-deploy checklist

Run this once, in the target AWS account, before every promotion to a new
environment. Runs the exact lookup the pod runs at startup —
`get-schema-by-definition` with each staged schema file (serialized the way
`schema-gov register` uploads it), requiring `AVAILABLE` — so it also catches
a schema registered from a *different* commit. Needs `aws` and `python3`.

```bash
export GLUE_REGISTRY_NAME=iam-events   # or the env-specific name
export AWS_REGION=ap-south-1
make schema-verify
```

Expected output:

```
OK: all 5 iam-user-profile schema definitions registered and AVAILABLE in 'iam-events'
```

Failure modes and fixes:

- `... not registered+AVAILABLE in 'iam-events': UserProvisioned(not-registered) ...`
  No version has this checkout's definition (schema missing, or registered
  from a different commit). Register them:

  ```bash
  make schema-register
  make schema-verify   # re-check
  ```

  (`schema-gov register` does name schemas after the file stem — which is
  why `make schema-register` and CI register the PascalCase staged copy, not
  `internal/eventschema/` itself. No manual `aws glue create-schema` needed.)

- The IAM role running `aws glue get-schema-by-definition` returns AccessDenied.
  Ensure the caller can `glue:GetSchemaByDefinition` / `glue:GetSchemaByDefinition` (see
  `deploy/iam/policy.json` sid `GlueSchemaRegistryReadOnly`).

## What happens if a schema is missing at pod startup

`NewGlueCodec` returns an error of the form:

```
resolve glue schema "UserProvisioned" in registry "iam-events" by
definition: <underlying AWS error> — this binary's schema version isn't
registered yet: wait for schema-registry.yml to register it, or run
`make schema-verify`
```

The most common cause is a deploy that outran `schema-registry.yml` for a
release that changed a schema: the pod CrashLoops until registration lands,
then starts on its own. A definition that differs from every registered
version (an `internal/eventschema` file edited without `make
extract-schemas`) never resolves.

The pod exits before opening the HTTP port. Kubernetes will restart-loop it
(CrashLoopBackOff). Nothing publishes to SNS during this state.

**Mitigation:** if schema-registry.yml is still running for this release,
wait — the pod recovers on its own. Otherwise register the missing schema
(or `helm rollback`), then re-deploy. Do NOT set `GLUE_REGISTRY_NAME=""` in an
attempt to fall through to the `NoopCodec` — that publishes unversioned JSON
and permanently corrupts the audit trail for the duration.

## Local development

`scripts/init-floci.sh` registers the four schemas under the same PascalCase
names into floci's Glue emulation. Unlike LocalStack Community (which gated
Glue behind a Pro licence), floci includes Glue Schema Registry in its free
tier, so `GLUE_REGISTRY_NAME=iam-events` is the `.env-example` default and the
real `GlueCodec` wire format runs in local dev out of the box. Set
`GLUE_REGISTRY_NAME=""` only to fall back to `NoopCodec` for a quick local
run without the wire-format encoding.

## Adding a new event type

1. Add the payload struct and PascalCase event-type constant to
   `internal/core/domain/events.go` — this constant IS the Glue schema name,
   no separate translation to maintain.
2. Add the JSON schema file to `internal/eventschema/` using the snake_case
   filename convention (e.g. `user_approver_promoted.json`).
3. Register the schema in `eventschema.ByEventType` (`internal/eventschema/schemas.go`) — both the enqueue-time `ValidatingCodec` and `cmd/server/main.go`'s Glue by-definition `schemaNames` list derive from this one map, so there's no separate registration step in `eventbus/`.
4. Add the file stem → PascalCase name to `name_for` in
   `.github/scripts/stage-produced-event-schemas.sh` (it fails loudly on an
   unmapped file) and a `register_schema` call to `scripts/init-floci.sh`. A
   new *consumed* schema goes in that script's consumed list instead.
5. Run `make schema-validate` locally.
6. Merge, then run `make schema-register` in every environment before the
   first pod that would publish the new event starts.

## IAM policy — required SIDs

Two IRSA roles, one per binary (policy v1.3). Missing any of these produces
`AccessDenied` at startup (server) or on the first reconciler tick.

**API server role** (`deploy/iam/policy.json`):

**Glue Schema Registry (read):**
- `GlueSchemaRegistryReadOnly` — `glue:GetRegistry`, `glue:GetSchema`,
  `glue:GetSchemaVersion`, `glue:GetSchemaByDefinition`, `glue:ListSchemas`,
  `glue:QuerySchemaVersionMetadata` on `${glue_registry_arn}` +
  `${glue_registry_arn}/*`.

**Signature bucket (upload / read only):**
- `SignatureUploadAndRead` — `s3:PutObject`, `s3:GetObject`,
  `s3:GetObjectVersion` on `${signatures_bucket}/*`. No delete, no version
  listing, no replica access.

**KMS + SNS + SQS:** `KMSForSignatureBucketSSE`, `PublishUserEvents`,
`ConsumeInboundQueuesAndForwardToDLQ` — see `policy.json` for the exact action lists.

**Signature-erasure reconciler role** (`deploy/iam/reconciler-policy.json`,
the CronJob's own ServiceAccount — LLD §8.7 K2):
- `SignatureVersionList` — `s3:ListBucketVersions`, `s3:ListBucket` on
  `${signatures_bucket}`.
- `SignatureVersionDelete` — `s3:DeleteObjectVersion` on
  `${signatures_bucket}/*`.
- Only when `S3_REPLICA_BUCKET` is set: `SignatureReplicaVersionList` /
  `SignatureReplicaVersionDelete` — the same on `${signatures_replica_bucket}`
  with `Condition: StringLike { aws:ResourceTag/GDPRErasureReplica: "true" }`.
- `CloudWatchLogs`. Nothing else: no KMS, SNS, SQS or Glue.

## CI registration: turning it on

Until AWS is wired for this repo, the Glue jobs (registration in
`schema-registry.yml`, `schema-prune.yml`, `schema-health-quarterly.yml`) are
**skipped**, not failed: they are gated on `vars.AWS_REGION != ''`, as in
iam-org-membership. To enable them:

1. Set `AWS_REGION` as a **repository** (or organization) variable — a
   job-level `if` is evaluated before the GitHub environment is attached, so an
   environment-only variable leaves the jobs skipped.
2. Per environment (`staging`, `production`): the `GLUE_REGISTRY_NAME`
   variable (`iam-events`) and the `AWS_ACCESS_KEY_ID` /
   `AWS_SECRET_ACCESS_KEY` secrets.

The PR diff check (`pr-check`) and schema validation run regardless.

## Required env vars

Set in `deploy/helm/values.yaml` (per environment) or `.env-example` (dev):

| Variable | Purpose | Notes |
|---|---|---|
| `DATABASE_URL` | App pool DSN, RLS-enforced | Points at PgBouncer (port 5433 in dev) |
| `SYSTEM_DATABASE_URL` | **BYPASSRLS** pool DSN | Used by the erasure reconciler, OOO sweep, and compliance-metric exporters. Must target a `BYPASSRLS` role that can write (`user_profile_migrator`) — never the read-only `admin_readonly`, which both binaries reject at startup. Required outside dev (both binaries refuse to start without it); falls back to `DATABASE_URL` in dev with a startup warning |
| `MIGRATION_DATABASE_URL` | Direct-Postgres DSN | Migrations require `pg_advisory_lock` (session-scoped) so must bypass PgBouncer |
| `GLUE_REGISTRY_NAME` | Glue registry name | Set to `iam-events` in production. Leave empty in dev (NoopCodec). Safe to combine with `PG_BOUNCER_MODE=true` — Glue encoding happens at SNS-publish time, not in the JSONB outbox |
| `S3_BUCKET` | Signature bucket name | Required for signature endpoints |
| `S3_REPLICA_BUCKET` | CRR replica bucket name | LLD §8.7 K2 — required only if primary has CRR enabled; leave empty otherwise |
| `S3_REPLICA_REGION` | Replica region | Only if different from the primary region |
| `AWS_REGION` | Primary region | `ap-south-1` in production |
