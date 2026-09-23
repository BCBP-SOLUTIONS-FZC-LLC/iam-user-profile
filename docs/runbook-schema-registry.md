# Runbook — AWS Glue Schema Registry state

## The contract

The service resolves its four event schemas' version IDs from AWS Glue once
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
(CHANGELOG.md). That is a source-file convention only and does not dictate the
registered Glue schema name.

**A fifth file, `tenant_offboarded.json`, also lives in `internal/eventschema/` — it is not
one of "the four" above.** `TenantOffboarded` is a *consumed* event (produced by the Realm
Provisioner); this service never publishes it, never embeds its schema via `//go:embed`, and
never validates against it at runtime — `eventschema.ByEventType` (`schemas.go`) only covers
the four published events. The file exists solely because `schema-gov extract` (LLD rev 0.48)
derives a schema file for every message in `api/asyncapi.yaml`, published or consumed alike,
with no filter — and `schema-gov register` then loads *every* file in `--schema-dir`
unconditionally, so this file also gets pushed to the shared `iam-events` Glue registry on
every `schema-registry.yml` run. It is kept deliberately structurally equivalent to
`iam-realm-provisioner`'s own `TenantOffboardedPayload` so that push is always an
UNCHANGED/compatible no-op against the real owner's registration, never a competing
definition. **If you ever see `TenantOffboarded [NEW VERSION]` in a `schema-registry.yml` run
against this repo, stop and investigate** — it means this file has drifted from the real
owner's shape (or the owner's shape changed and this file wasn't updated to match) before
being registered.

## Pre-deploy checklist

Run this once, in the target AWS account, before every promotion to a new
environment. Fails loudly if any schema is missing.

```bash
export GLUE_REGISTRY_NAME=iam-user-events   # or the env-specific name
export AWS_REGION=ap-south-1
make schema-verify
```

Expected output:

```
OK: all four schemas present in registry 'iam-user-events'
```

Failure modes and fixes:

- `missing Glue schemas ... UserProvisioned UserUpdated ...`
  The registry does not yet have the schemas. Register them:

  ```bash
  make schema-register
  make schema-verify   # re-check
  ```

  If `schema-gov register` names schemas after the filename stem (snake_case),
  the outputs will not match the LLD-expected PascalCase names — coordinate
  with the platform-schemagov team to add a name-override flag OR pre-create
  the PascalCase schemas via `aws glue create-schema` before deploy.

- The IAM role running `aws glue get-schema` returns AccessDenied.
  Ensure the caller can `glue:GetSchemaVersion` / `glue:GetSchemaByDefinition` (see
  `deploy/iam/policy.json` sid `GlueSchemaRegistryReadOnly`).

## What happens if a schema is missing at pod startup

`NewGlueCodec` returns an error of the form:

```
resolve glue schema "UserProvisioned" in registry "iam-user-events" by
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
4. Update `scripts/init-floci.sh` with the new `register_schema` call.
5. Run `make schema-validate` locally.
6. Merge, then run `make schema-register` in every environment before the
   first pod that would publish the new event starts.

## IAM policy — required SIDs

The pod's IAM role must include the following SIDs (see
`deploy/iam/policy.json`). Missing any of these produces `AccessDenied` at
startup or on the first reconciler tick.

**Glue Schema Registry (read):**
- `GlueSchemaRegistryReadOnly` — `glue:GetRegistry`, `glue:GetSchema`,
  `glue:GetSchemaVersion`, `glue:GetSchemaByDefinition`, `glue:ListSchemas`,
  `glue:QuerySchemaVersionMetadata` on `${glue_registry_arn}` +
  `${glue_registry_arn}/*`.

**Signature bucket (GDPR erasure — LLD §8.7 K2):**
- `SignatureObjectReadWrite` — `s3:PutObject`, `s3:GetObject`,
  `s3:DeleteObject`.
- `SignatureVersionedListRequiredByReconciler` — `s3:ListBucketVersions`,
  `s3:ListBucket` on `${signatures_bucket}`.
- `SignatureVersionedDeleteForGDPRErasure` — `s3:DeleteObjectVersion`,
  `s3:GetObjectVersion` on `${signatures_bucket}/*`.

**Cross-region replica (only when `S3_REPLICA_BUCKET` is set):**
- `SignatureReplicaListForGDPRErasure` — `s3:ListBucketVersions`,
  `s3:ListBucket` on `${signatures_replica_bucket}` with `Condition:
  StringLike { aws:ResourceTag/GDPRErasureReplica: "true" }`.
- `SignatureReplicaDeleteForGDPRErasure` — `s3:DeleteObjectVersion`,
  `s3:GetObjectVersion` on `${signatures_replica_bucket}/*` with the same
  tag condition.

**KMS + SNS + SQS:** `KMSForSignatureBucketSSE`, `PublishUserEvents`,
`ConsumeUserEvents` — see `policy.json` for the exact action lists.

## Required env vars

Set in `deploy/helm/values.yaml` (per environment) or `.env-example` (dev):

| Variable | Purpose | Notes |
|---|---|---|
| `DATABASE_URL` | App pool DSN, RLS-enforced | Points at PgBouncer (port 5433 in dev) |
| `SYSTEM_DATABASE_URL` | **BYPASSRLS** pool DSN | Used by the erasure reconciler, OOO sweep, and compliance-metric exporters. Must target a role with `BYPASSRLS` (`user_profile_migrator` or `admin_readonly`). Falls back to `DATABASE_URL` in dev with a startup warning |
| `MIGRATION_DATABASE_URL` | Direct-Postgres DSN | Migrations require `pg_advisory_lock` (session-scoped) so must bypass PgBouncer |
| `GLUE_REGISTRY_NAME` | Glue registry name | Set to `iam-events` in production. Leave empty in dev (NoopCodec). Safe to combine with `PG_BOUNCER_MODE=true` — Glue encoding happens at SNS-publish time, not in the JSONB outbox |
| `GLUE_REGISTRY_ARN` | Full registry ARN | For IAM policy scoping; used by `schema-gov register` |
| `S3_BUCKET` | Signature bucket name | Required for signature endpoints |
| `S3_REPLICA_BUCKET` | CRR replica bucket name | LLD §8.7 K2 — required only if primary has CRR enabled; leave empty otherwise |
| `S3_REPLICA_REGION` | Replica region | Only if different from the primary region |
| `AWS_REGION` | Primary region | `ap-south-1` in production |
