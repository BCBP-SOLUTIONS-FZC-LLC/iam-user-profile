# Runbook — AWS Glue Schema Registry state

## The contract

The service reads its four event schemas from AWS Glue at startup
(`eventbus.NewGlueCodec` pre-fetches every version ID). Startup fails fast if
any schema is missing — the pod will not accept traffic. This is intentional;
publishing an event whose header points at a non-existent Glue schema
version silently poisons every consumer downstream.

The four expected schema names in the registry are **PascalCase per LLD §7.3.1**:

| Domain event type | Registered Glue schema name |
|---|---|
| `user.provisioned` | `UserProvisioned` |
| `user.updated` | `UserUpdated` |
| `user.availability.changed` | `UserAvailabilityChanged` |
| `user.deleted` | `UserDeleted` |

The translation lives in `domain.GlueSchemaName`
(`internal/core/domain/events.go`) — an explicit switch, not a mechanical
transform, so a new event type will not silently register under a wrong name.

Note: the **JSON filenames** in `internal/eventschema/` (`user_provisioned.json`,
etc.) are snake_case to satisfy `schema-gov validate`'s Pass 7 coverage rule
(CHANGELOG.md). That is a source-file convention only and does not dictate the
registered Glue schema name.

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
  Ensure the caller can `glue:GetSchemaVersion` (see
  `deploy/iam/policy.json` sid `GlueSchemaRegistryReadOnly`).

## What happens if a schema is missing at pod startup

`NewGlueCodec` returns an error of the form:

```
prefetch glue schema "UserProvisioned" (event type "user.provisioned") in
registry "iam-user-events": <underlying AWS error> — run `make schema-verify`
to confirm the four expected schemas exist
```

The pod exits before opening the HTTP port. Kubernetes will restart-loop it
(CrashLoopBackOff). Nothing publishes to SNS during this state.

**Mitigation:** roll back the Helm release with `helm rollback` and register
the missing schema, then re-deploy. Do NOT set `GLUE_REGISTRY_NAME=""` in an
attempt to fall through to the `NoopCodec` — that publishes unversioned JSON
and permanently corrupts the audit trail for the duration.

## Local development

`scripts/init-localstack.sh` registers the four schemas under the same
PascalCase names into LocalStack's Glue mock. LocalStack Pro is required for
Glue; without it the script logs and continues, and the app must run with
`GLUE_REGISTRY_NAME=""` (NoopCodec).

## Adding a new event type

1. Add the payload struct and event-type constant to
   `internal/core/domain/events.go`.
2. Extend the `GlueSchemaName` switch with the new dot-notation → PascalCase
   mapping.
3. Add the JSON schema file to `internal/eventschema/` using the snake_case
   filename convention (e.g. `user_approver_promoted.json`).
4. Register the schema in `eventschema.ByEventType` (`internal/eventschema/schemas.go`) — both the enqueue-time `ValidatingCodec` and `cmd/server/main.go`'s Glue pre-fetch `schemaNames` list derive from this one map, so there's no separate registration step in `eventbus/`.
5. Update `scripts/init-localstack.sh` with the new `register_schema` call.
6. Run `make schema-validate` locally.
7. Merge, then run `make schema-register` in every environment before the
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
