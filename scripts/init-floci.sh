#!/usr/bin/env bash
# Floci ready-hook — provisions this service's AWS messaging topology
# (S3, SNS, SQS, Glue). Runs automatically on container start via the
# volume mount to /etc/floci/init/ready.d/.
#
# Uses floci/floci:2.1.0-compat — Glue Schema Registry is available in
# the free tier (no Pro licence required), so GlueCodec wire format works
# locally without any auth token.
set -euo pipefail

AWS_REGION=ap-south-1
ENDPOINT="--endpoint-url=http://localhost:4566"
awslocal() { aws $ENDPOINT --region "$AWS_REGION" "$@"; }

# ── S3 ────────────────────────────────────────────────────────────────────────
awslocal s3 mb s3://user-profile-signatures
echo "Bucket user-profile-signatures created"

# ── Glue Schema Registry ──────────────────────────────────────────────────────
# Floci includes Glue in its free tier — schema registration always runs here.
# Schema JSON files are read from /etc/floci/init/schemas/ (mounted from
# internal/eventschema/ in docker-compose.yml) so local dev stays in sync
# with the source-of-truth JSON files automatically.
# Schema names are PascalCase per LLD §7.3.1 — matching production Glue.
# JSON filenames on disk stay snake_case (schema-gov convention).
SCHEMA_DIR="/etc/floci/init/schemas"
awslocal glue create-registry --registry-name iam-events
echo "Glue registry iam-events created"

register_schema() {
  local FILE="$1" NAME="$2"
  awslocal glue create-schema \
    --registry-id "RegistryName=iam-events" \
    --schema-name "$NAME" \
    --data-format JSON \
    --compatibility BACKWARD \
    --schema-definition "$(cat "$FILE")"
  echo "Glue schema $NAME created (from $(basename "$FILE"))"
}

register_schema "${SCHEMA_DIR}/user_provisioned.json"          UserProvisioned
register_schema "${SCHEMA_DIR}/user_updated.json"              UserUpdated
register_schema "${SCHEMA_DIR}/user_availability_changed.json" UserAvailabilityChanged
register_schema "${SCHEMA_DIR}/user_deleted.json"              UserDeleted

# ── SNS topic ─────────────────────────────────────────────────────────────────
# Name matches api/asyncapi.yaml channels.iamUserEvents.address.
TOPIC_ARN=$(awslocal sns create-topic --name iam-user-events --query TopicArn --output text)
echo "SNS topic iam-user-events created: $TOPIC_ARN"

# ── subscribe_queue ────────────────────────────────────────────────────────────
# Creates DLQ, then main queue (redrive → DLQ, maxReceiveCount=5), then
# subscribes the main queue to iam-user-events with RawMessageDelivery=true.
#
# $1 = queue name   $2 = DLQ name   $3 = FilterPolicy JSON object (empty = no filter)
subscribe_queue() {
  local NAME="$1" DLQ_NAME="$2" FILTER="$3"

  # 1. DLQ — created first so its ARN is available for the redrive policy.
  local DLQ_URL DLQ_ARN
  DLQ_URL=$(awslocal sqs create-queue --queue-name "$DLQ_NAME" --query QueueUrl --output text)
  DLQ_ARN=$(awslocal sqs get-queue-attributes \
    --queue-url "$DLQ_URL" \
    --attribute-names QueueArn \
    --query 'Attributes.QueueArn' --output text)
  echo "  DLQ $DLQ_NAME: $DLQ_ARN"

  # 2. Main queue with redrive policy.
  local REDRIVE REDRIVE_ESC QUEUE_ATTRS
  REDRIVE=$(printf '{"deadLetterTargetArn":"%s","maxReceiveCount":"5"}' "$DLQ_ARN")
  REDRIVE_ESC=$(printf '%s' "$REDRIVE" | sed 's/"/\\"/g')
  QUEUE_ATTRS=$(printf '{"RedrivePolicy":"%s"}' "$REDRIVE_ESC")

  local QUEUE_URL QUEUE_ARN
  QUEUE_URL=$(awslocal sqs create-queue \
    --queue-name "$NAME" \
    --attributes "$QUEUE_ATTRS" \
    --query QueueUrl --output text)
  QUEUE_ARN=$(awslocal sqs get-queue-attributes \
    --queue-url "$QUEUE_URL" \
    --attribute-names QueueArn \
    --query 'Attributes.QueueArn' --output text)
  echo "  Queue $NAME: $QUEUE_URL"

  # 3. SNS subscription with optional filter policy.
  local SUB_ATTRS
  if [ -n "$FILTER" ]; then
    local FILTER_ESC
    FILTER_ESC=$(printf '%s' "$FILTER" | sed 's/"/\\"/g')
    SUB_ATTRS=$(printf '{"RawMessageDelivery":"true","FilterPolicy":"%s"}' "$FILTER_ESC")
  else
    SUB_ATTRS='{"RawMessageDelivery":"true"}'
  fi
  awslocal sns subscribe \
    --topic-arn "$TOPIC_ARN" \
    --protocol sqs \
    --notification-endpoint "$QUEUE_ARN" \
    --attributes "$SUB_ATTRS"

  echo "  $NAME subscribed to iam-user-events [filter: ${FILTER:-all events}]"
}

# ── Fan-out queues (HLD §9.1 / api/asyncapi.yaml) ─────────────────────────────
# In production these queues are created and owned by each consuming service.
# Created here so the full publish → fan-out pipeline works in local dev
# without running the consuming services.
#
#  Consumer          Queue                   DLQ                         Filter (EventType)
#  ────────────────────────────────────────────────────────────────────────────────────────
#  Audit Log         user-audit-q            user-audit-q-dlq            (all event types)
#  AuthZ Enrichment  user-authz-q            user-authz-q-dlq            UserUpdated, UserAvailabilityChanged, UserDeleted
#  Workflow Service  user-wf-q               user-wf-q-dlq               UserAvailabilityChanged, UserDeleted
#  Delegation Svc    delegation-cascade-q    delegation-cascade-q-dlq    UserUpdated  ← GAP-DEL-3 fix

echo "Creating fan-out queues..."
subscribe_queue "user-audit-q" "user-audit-q-dlq" ""

subscribe_queue "user-authz-q" "user-authz-q-dlq" \
  '{"EventType":["UserUpdated","UserAvailabilityChanged","UserDeleted"]}'

subscribe_queue "user-wf-q" "user-wf-q-dlq" \
  '{"EventType":["UserAvailabilityChanged","UserDeleted"]}'

# GAP-DEL-3: delegation service consumes UserUpdated{status:disabled} to
# auto-end active delegations when a delegate's account is disabled (DLG-D26).
# Filter: UserUpdated only — other event types are acked as no-ops by the
# cascade consumer, but filtering here avoids unnecessary queue traffic.
subscribe_queue "delegation-cascade-q" "delegation-cascade-q-dlq" \
  '{"EventType":["UserUpdated"]}'

# ── Inbound queue: TenantOffboarded (GAP-02) ──────────────────────────────────
# This service's OWN inbound consumer (SQS_QUEUE_URL) — not a fan-out queue.
# Populated in production by iam-realm-provisioner's TenantOffboarded event.
# No SNS subscription here — no local producer. Send directly to test:
#   aws --endpoint-url=http://localhost:4566 --region ap-south-1 sqs send-message \
#     --queue-url http://localhost:4566/000000000000/tenant-lifecycle-user-profile-q \
#     --message-body '{"id":"...","type":"TenantOffboarded","source":"iam-realm-provisioner","specversion":"1","tenant_id":"...","time":"...","data":null}'
echo "Creating inbound tenant-lifecycle queue..."
TENANT_LIFECYCLE_QUEUE=tenant-lifecycle-user-profile-q
TENANT_LIFECYCLE_DLQ="${TENANT_LIFECYCLE_QUEUE}-dlq"
TL_DLQ_URL=$(awslocal sqs create-queue --queue-name "$TENANT_LIFECYCLE_DLQ" --query QueueUrl --output text)
TL_DLQ_ARN=$(awslocal sqs get-queue-attributes \
  --queue-url "$TL_DLQ_URL" \
  --attribute-names QueueArn \
  --query 'Attributes.QueueArn' --output text)
TL_REDRIVE=$(printf '{"deadLetterTargetArn":"%s","maxReceiveCount":"5"}' "$TL_DLQ_ARN")
TL_REDRIVE_ESC=$(printf '%s' "$TL_REDRIVE" | sed 's/"/\\"/g')
TL_QUEUE_ATTRS=$(printf '{"RedrivePolicy":"%s"}' "$TL_REDRIVE_ESC")
awslocal sqs create-queue --queue-name "$TENANT_LIFECYCLE_QUEUE" --attributes "$TL_QUEUE_ATTRS" >/dev/null
echo "  Queue: $(awslocal sqs get-queue-url --queue-name "$TENANT_LIFECYCLE_QUEUE" --output text)"
echo "  DLQ:   $TL_DLQ_URL"

# ── Inbound queue: DelegationEnded (Gap 7 Option C) ─────────────────────────
# Self-healing delegate pointer clear — UP reacts to DelegationEnded events
# from iam-delegation (DELEGATION_EVENTS_QUEUE_URL).
# The SNS subscription (iam-delegation-events → this queue) is provisioned in
# iam-delegation's init-floci.sh, which owns that topic.
echo "Creating inbound delegation-events queue..."
DEL_EVENTS_QUEUE=delegation-events-user-profile-q
DEL_EVENTS_DLQ="${DEL_EVENTS_QUEUE}-dlq"
DE_DLQ_URL=$(awslocal sqs create-queue --queue-name "$DEL_EVENTS_DLQ" --query QueueUrl --output text)
DE_DLQ_ARN=$(awslocal sqs get-queue-attributes \
  --queue-url "$DE_DLQ_URL" \
  --attribute-names QueueArn \
  --query 'Attributes.QueueArn' --output text)
DE_REDRIVE=$(printf '{"deadLetterTargetArn":"%s","maxReceiveCount":"5"}' "$DE_DLQ_ARN")
DE_REDRIVE_ESC=$(printf '%s' "$DE_REDRIVE" | sed 's/"/\\"/g')
DE_QUEUE_ATTRS=$(printf '{"RedrivePolicy":"%s"}' "$DE_REDRIVE_ESC")
awslocal sqs create-queue --queue-name "$DEL_EVENTS_QUEUE" --attributes "$DE_QUEUE_ATTRS" >/dev/null
echo "  Queue: $(awslocal sqs get-queue-url --queue-name "$DEL_EVENTS_QUEUE" --output text)"
echo "  DLQ:   $DE_DLQ_URL"

echo "Floci initialisation complete."
echo "  SNS_TOPIC_ARN=$TOPIC_ARN"
echo "  Glue registry: iam-events (UserProvisioned, UserUpdated, UserAvailabilityChanged, UserDeleted)"
echo "  S3 bucket: user-profile-signatures"
