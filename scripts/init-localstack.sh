#!/bin/bash
set -e

# ── S3 ────────────────────────────────────────────────────────────────────────
awslocal s3 mb s3://user-profile-signatures
echo "Bucket user-profile-signatures created"

# ── Glue Schema Registry ──────────────────────────────────────────────────────
# Best-effort: Glue requires a LocalStack Pro license tier that includes it.
# If unavailable the script continues so SNS/SQS are always created.
if awslocal glue create-registry --registry-name iam-events 2>/dev/null; then
  echo "Glue registry iam-events created"
  SCHEMA_DEF='{"$schema":"http://json-schema.org/draft-07/schema#","type":"object"}'
  for SCHEMA in user.provisioned user.updated user.availability.changed user.deleted; do
    awslocal glue create-schema \
      --registry-id "RegistryName=iam-events" \
      --schema-name "$SCHEMA" \
      --data-format JSON \
      --compatibility NONE \
      --schema-definition "$SCHEMA_DEF"
    echo "Glue schema $SCHEMA created"
  done
else
  echo "Glue not available — skipping registry setup (GLUE_REGISTRY_NAME must remain empty)"
fi

# ── SNS topic ─────────────────────────────────────────────────────────────────
# Name matches api/asyncapi.yaml channels.iamUserEvents.address.
TOPIC_ARN=$(awslocal sns create-topic --name iam-user-events --query TopicArn --output text)
echo "SNS topic iam-user-events created: $TOPIC_ARN"

# ── subscribe_queue ────────────────────────────────────────────────────────────
# Creates DLQ, then main queue (redrive → DLQ, maxReceiveCount=5), then subscribes
# the main queue to iam-user-events with RawMessageDelivery=true.
#
# NOTE: --attributes for sqs create-queue and sns subscribe both accept a JSON blob
# where values are strings.  The RedrivePolicy and FilterPolicy values must themselves
# be JSON-encoded strings (JSON inside JSON), so the inner quotes are escaped with sed.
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

  # 2. Main queue — RedrivePolicy value is a JSON-encoded string, so the inner
  #    quotes must be escaped before embedding in the outer JSON blob.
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

  # 3. SNS subscription — FilterPolicy value is also a JSON-encoded string.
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
# Created here so the full publish → fan-out pipeline works in local dev without
# running the consuming services.
#
#  Consumer          Queue           DLQ                   Filter (EventType MessageAttribute)
#  ─────────────────────────────────────────────────────────────────────────────
#  Audit Log         user-audit-q    user-audit-q-dlq      (all event types)
#  AuthZ Enrichment  user-authz-q    user-authz-q-dlq      user.updated, user.availability.changed, user.deleted
#  Workflow Service  user-wf-q       user-wf-q-dlq         user.availability.changed, user.deleted

echo "Creating fan-out queues..."
subscribe_queue "user-audit-q" "user-audit-q-dlq" ""

subscribe_queue "user-authz-q" "user-authz-q-dlq" \
  '{"EventType":["user.updated","user.availability.changed","user.deleted"]}'

subscribe_queue "user-wf-q" "user-wf-q-dlq" \
  '{"EventType":["user.availability.changed","user.deleted"]}'

echo "LocalStack initialisation complete."
