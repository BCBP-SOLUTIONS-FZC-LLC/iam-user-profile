#!/bin/bash
set -e

# ── S3 ────────────────────────────────────────────────────────────────────────
awslocal s3 mb s3://user-profile-signatures
echo "Bucket user-profile-signatures created"

# ── Glue Schema Registry ──────────────────────────────────────────────────────
# Best-effort: Glue requires LocalStack Pro. If unavailable the script continues
# so SNS/SQS are always created.
# Schema definitions are read from /etc/localstack/init/schemas/ (mounted from
# internal/eventschema/ in docker-compose.yml) so local dev stays in sync with
# the source-of-truth JSON files automatically.
SCHEMA_DIR="/etc/localstack/init/schemas"
# Register schemas under the PascalCase names LLD §7.3.1 prescribes — matching
# what production Glue holds (see docs/runbook-schema-registry.md). The JSON
# filenames on disk stay snake_case (schema-gov coverage-rule convention);
# only the registered Glue schema name is PascalCase.
if awslocal glue create-registry --registry-name iam-events 2>/dev/null; then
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
#  AuthZ Enrichment  user-authz-q    user-authz-q-dlq      UserUpdated, UserAvailabilityChanged, UserDeleted
#  Workflow Service  user-wf-q       user-wf-q-dlq         UserAvailabilityChanged, UserDeleted

echo "Creating fan-out queues..."
subscribe_queue "user-audit-q" "user-audit-q-dlq" ""

subscribe_queue "user-authz-q" "user-authz-q-dlq" \
  '{"EventType":["UserUpdated","UserAvailabilityChanged","UserDeleted"]}'

subscribe_queue "user-wf-q" "user-wf-q-dlq" \
  '{"EventType":["UserAvailabilityChanged","UserDeleted"]}'

# ── Inbound queue: TenantOffboarded (GAP-02) ──────────────────────────────────
# This service's OWN inbound consumer (SQS_QUEUE_URL, internal/adapter/inbound/
# consumer) — not a fan-out queue above. Populated in production by
# iam-realm-provisioner's TenantOffboarded event, delivered via SNS→SQS the
# same way iam-group-mapping's tenant-lifecycle-groupmap-q is (see that
# service's api/asyncapi.yaml for the canonical envelope contract this
# service consumes but does not own). No SNS topic/subscription exists for it
# here since there is no local producer to publish it — send a message
# directly to exercise the consumer:
#   awslocal sqs send-message --queue-url <url> --message-body \
#     '{"id":"...","type":"TenantOffboarded","source":"iam-realm-provisioner","specversion":"1","tenant_id":"...","time":"...","data":null}'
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
# Self-healing delegate pointer clear — User Profile reacts to DelegationEnded
# events from iam-delegation (DELEGATION_EVENTS_QUEUE_URL) and calls
# ClearDelegatePointer so a stale delegate_id in user_availability is fixed
# even when Delegation's own fire-and-forget HTTP call failed.
# The SNS subscription (iam-delegation-events → this queue) is provisioned in
# iam-delegation's init-localstack.sh, which owns that topic.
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

echo "LocalStack initialisation complete."
