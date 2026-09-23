# AWS IAM policy for iam-user-profile

This directory holds the reference IAM policy that must be attached to the
service's IRSA role. The application does not create the role itself — that is
managed by platform Terraform. Copy the JSON in `policy.json` into the
Terraform module or apply it directly via `aws iam create-policy` /
`aws iam put-role-policy`.

The role is assumed by the service's Kubernetes ServiceAccount via IRSA. Wire
the ARN into Helm via `serviceAccount.annotations`:

```yaml
serviceAccount:
  create: true
  annotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::ACCOUNT_ID:role/iam-user-profile
```

The SAME role must be assumable by the signature-erasure reconciler CronJob
(same ServiceAccount by default), which is why the policy grants versioned
S3 delete permissions in addition to the server's read/write set.

## Grants breakdown

| Action | Purpose | Introduced |
|---|---|---|
| `s3:PutObject` | Signature upload finaliser (LLD §5.4 #11) | v1.0 |
| `s3:GetObject` | Signature download for Approver flow (LLD §8.5) | v1.0 |
| `s3:DeleteObject` | Owner-initiated signature delete (LLD §5.4 #12) | v1.0 |
| `s3:ListBucketVersions` | Signature-erasure reconciler enumerates all object versions before deletion (LLD §8.7 K2) | **v1.1** |
| `s3:ListBucketVersions` on bucket ARN | Same as above — bucket-level list is required for `ListObjectVersions` API | **v1.1** |
| `s3:DeleteObjectVersion` | Reconciler removes each version + delete marker (LLD §8.7 K2) | **v1.1** |
| `kms:Encrypt` / `kms:GenerateDataKey` | KMS SSE on presigned PUT (LLD §10.3) | v1.0 |
| `kms:Decrypt` | KMS SSE on GET during ComputeHash + presigned GET | v1.0 |
| `sns:Publish` | Outbox → SNS `iam-user-events` topic | v1.0 |
| `sqs:ReceiveMessage` / `DeleteMessage` / `GetQueueAttributes` | SQS consumer (idle at MVP, but role must permit for future subscription) | v1.0 |
| `glue:GetSchemaByDefinition` (+ `glue:GetSchemaVersion`) | GlueCodec resolves each schema's version ID once at startup by definition — this build's embedded schema, no periodic refresh (LLD §7.3.1) | v1.0 |
| `logs:CreateLogStream` / `PutLogEvents` | Container stdout to CloudWatch (if not using OTel collector for logs) | v1.0 |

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
policy — the bucket resource policy should deny `s3:DeleteObject` /
`s3:DeleteObjectVersion` from any principal other than this role. That is
managed by platform infrastructure and is not represented here.
