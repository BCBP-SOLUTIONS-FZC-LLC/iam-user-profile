# AWS IAM policies for iam-user-profile

This directory holds the reference IAM policies for the service's two IRSA
roles. The application does not create the roles itself — that is managed by
platform Terraform (`policy.tf.example` is an illustrative snippet). Each
binary runs under its own Kubernetes ServiceAccount and role, with only what
that binary calls (**v1.4**, least privilege per binary):

| Role | ServiceAccount (Helm) | Policy | Used by |
|---|---|---|---|
| `iam-user-profile` | `serviceAccount` (default: release fullname) | [`policy.json`](policy.json) | API server (Deployment) |
| `iam-user-profile-reconciler` | `signatureErasure.serviceAccount` (default: `<fullname>-reconciler`) | [`reconciler-policy.json`](reconciler-policy.json) | Signature-erasure CronJob (`cmd/reconciler`) |

Wire each ARN into Helm:

```yaml
serviceAccount:
  create: true
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::ACCOUNT_ID:role/iam-user-profile
signatureErasure:
  serviceAccount:
    create: true
    annotations:
      eks.amazonaws.com/role-arn: arn:aws:iam::ACCOUNT_ID:role/iam-user-profile-reconciler
```

The API server cannot delete or list object versions, and has no access to
the replica bucket. The reconciler can do nothing but list and delete object
versions: no KMS (deleting a version needs no key), no SNS/SQS/Glue. The chart
refuses to render the CronJob without its own ServiceAccount
(`signatureErasure.serviceAccount.create: false` requires an explicit `name`).

## Grants breakdown — API server (`policy.json`)

| Action | Purpose | Introduced |
|---|---|---|
| `s3:PutObject` | The presigned PUT the server issues for a signature upload (LLD §5.4 #10) | v1.0 |
| `s3:GetObject` | `ComputeHash` reads the uploaded object back at confirm (LLD §5.4 #11) | v1.0 |
| `s3:GetObjectVersion` | The presigned GET for the Approver flow is pinned to the confirmed `signature_version_id` (LLD §8.5) | **v1.3** |
| `kms:Encrypt` / `kms:GenerateDataKey` | KMS SSE on presigned PUT (LLD §10.3) | v1.0 |
| `kms:Decrypt` | KMS SSE on GET during ComputeHash + presigned GET | v1.0 |
| `sns:Publish` | Outbox → SNS `iam.user.events` topic | v1.0 |
| `sqs:ReceiveMessage` / `DeleteMessage` / `ChangeMessageVisibility` / `GetQueueAttributes` / `GetQueueUrl` on the two inbound queues **only** (statement `ConsumeInboundQueues`) | SQS consumers on both inbound queues — `tenant-lifecycle-user-profile-q` (TenantOffboarded) and `delegation-ended-user-profile-q` (DelegationEnded); the latter was missing before v1.2. **No `SendMessage` on these queues (v1.4)** | v1.0 / **v1.2** / **v1.4** |
| `sqs:GetQueueAttributes` / `GetQueueUrl` / `SendMessage` on each queue's DLQ **only** (statement `ForwardToDLQ`) | platform-events DLQ forwarding (`events.WithDLQForwarding`): resolves the DLQ from the source queue's RedrivePolicy at startup (preflight) and forwards malformed / over-`SQS_MAX_RECEIVE_COUNT` messages; also the `platform_dlq_depth` sampling | **v1.2** |
| `glue:GetSchemaByDefinition` (+ `glue:GetSchemaVersion`) | GlueCodec resolves each schema's version ID once at startup by definition — this build's embedded schema, no periodic refresh (LLD §7.3.1) | v1.0 |
| `logs:CreateLogStream` / `PutLogEvents` | Container stdout to CloudWatch (if not using OTel collector for logs) | v1.0 |

Removed in **v1.4**: `sqs:SendMessage` on the two **source** queues. The
consumers act on whatever lands on them — a `TenantOffboarded` scrubs a whole
tenant's PII — so credentials that can enqueue there (a leaked IRSA session,
SSRF) could forge one. platform-events only ever sends to the DLQ it resolves
from the source queue's RedrivePolicy (`internal/adapter/outbound/sqs/dlq.go`),
so the server never needs it.

Removed in **v1.3** (moved to the reconciler, or unused): `s3:DeleteObject`
(no server code path deletes objects — a signature delete only flags it for
the reconciler), `s3:ListBucketVersions` / `s3:ListBucket`,
`s3:DeleteObjectVersion`, and every replica-bucket statement.

## Grants breakdown — reconciler (`reconciler-policy.json`)

| Action | Resource | Purpose |
|---|---|---|
| `s3:ListBucketVersions` / `s3:ListBucket` | signatures bucket | `ListObjectVersions` enumerates every version and delete marker of a signature key before erasure (LLD §8.7 K2) |
| `s3:DeleteObjectVersion` | signatures bucket objects | Deletes each version and delete marker (`DeleteObjects` with version IDs) |
| same two, conditioned on `aws:ResourceTag/GDPRErasureReplica = true` | CRR replica bucket | S3 does not replicate version-specific deletes, so the replica is erased explicitly |
| `logs:CreateLogStream` / `PutLogEvents` | EKS log groups | Container stdout to CloudWatch |

The reconciler also connects to Postgres (`SYSTEM_DATABASE_URL`, BYPASSRLS role)
and pushes metrics to the Pushgateway — neither involves IAM.

## Rolling out the v1.4 changes (no SendMessage on the source queues)

Safe in any order with the image: no code path sends to a source queue. Apply
the split `policy.json`, then confirm DLQ forwarding still works — a
permission error shows up as
`platform_dependency_request_seconds_count{dependency="sqs",operation="send_message",outcome="error"}`.

**Infra recommendation (not represented by this IAM policy):** the source
queues' own queue policies should allow `sqs:SendMessage` only from their
producer SNS topic — `aws:SourceArn` = the `iam.tenant.events` topic for
`tenant-lifecycle-user-profile-q`, the `iam.delegation.events` topic for
`delegation-ended-user-profile-q` — so no other principal in the account can
inject events either. `policy.tf.example` shows the shape.

## Rolling out the v1.3 changes (separate reconciler role)

Order matters — the reconciler must have its own working role before the
server's role loses the delete permissions, or erasures stop in between:

1. Create `iam-user-profile-reconciler` with `reconciler-policy.json`, trusted
   by `system:serviceaccount:<namespace>:<fullname>-reconciler`
   (`policy.tf.example`).
2. Deploy the chart with `signatureErasure.serviceAccount.annotations` set to
   that role's ARN. The CronJob now runs under the new ServiceAccount.
3. Confirm a reconciler run succeeds (`iam_user_profile_signature_erasure_failed_total`
   flat, `iam_user_profile_signature_erasure_pending` draining; CronJob logs).
4. Apply the reduced `policy.json` to `iam-user-profile` (drops
   `s3:DeleteObject`, version list/delete and every replica statement; adds
   `s3:GetObjectVersion`, which the version-pinned presigned GET needs).

## Rolling out the v1.2 changes

v1.2 adds the delegation-ended queue and both DLQs to the SQS statement. Apply
it **before** deploying an image with DLQ forwarding: `cmd/server` resolves
each configured queue's DLQ at startup and refuses to start when a queue has
no usable RedrivePolicy; a permission error is logged and retried on the
first forward instead, so a missing grant shows up as forwarding failures
(`platform_dependency_request_seconds_count{dependency="sqs",operation="send_message",outcome="error"}`).

## Rolling out the v1.1 changes

The v1.1 additions are **required** before the signature-erasure reconciler
CronJob starts firing (Helm default: every 5 minutes). Order of operations for
production:

1. Apply the new policy in Terraform / IAM console.
2. Verify the pod's ServiceAccount can `aws s3api list-object-versions
   --bucket <signatures> --prefix <tenant>/<user>/signature` from within a
   debug pod.
3. Deploy the new image + Helm chart.
4. Watch `iam_user_profile_signature_erasure_failed_total` — a non-zero rate immediately
   after rollout means the policy did not apply. Roll back the CronJob (`helm
   upgrade --set signatureErasure.enabled=false`) while investigating.

## Least-privilege scoping

The signatures bucket policy should also be tightened alongside the IAM
policies — the bucket resource policy should deny `s3:DeleteObject` /
`s3:DeleteObjectVersion` from any principal other than the
`iam-user-profile-reconciler` role (and the same on the replica bucket). That
is managed by platform infrastructure and is not represented here.
