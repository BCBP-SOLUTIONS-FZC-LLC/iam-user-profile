#!/bin/bash
set -e

# ── S3 ────────────────────────────────────────────────────────────────────────
awslocal s3 mb s3://user-profile-signatures
echo "Bucket user-profile-signatures created"

# ── Glue Schema Registry ──────────────────────────────────────────────────────
# Best-effort: Glue requires a LocalStack Pro license tier that includes it.
# If unavailable the script continues so SNS/SQS are always created.
# Registry used by the eventbus GlueCodec to prefix each outbox payload with an
# 18-byte Glue wire-format header containing the schema version UUID.
if awslocal glue create-registry --registry-name iam-events 2>/dev/null; then
  echo "Glue registry iam-events created"

  SCHEMA_DEF='{"$schema":"http://json-schema.org/draft-07/schema#","type":"object"}'
  for SCHEMA in UserProvisioned UserUpdated UserAvailabilityChanged UserDeleted; do
    awslocal glue create-schema \
      --registry-id "RegistryName=iam-events" \
      --schema-name "$SCHEMA" \
      --data-format JSON \
      --compatibility NONE \
      --schema-definition "$SCHEMA_DEF"
    echo "Glue schema $SCHEMA created"
  done
else
  echo "Glue not available in this LocalStack license — skipping registry setup (GLUE_REGISTRY_NAME must remain empty)"
fi

# ── SNS topic ─────────────────────────────────────────────────────────────────
# The outbox runner publishes domain events to this topic after reading from the
# outbox_events table. Downstream services subscribe to filtered queues.
TOPIC_ARN=$(awslocal sns create-topic --name iam-user-events --query TopicArn --output text)
echo "SNS topic iam-user-events created: $TOPIC_ARN"

# ── SQS queue ─────────────────────────────────────────────────────────────────
# General-purpose queue for local development and smoke tests.
QUEUE_URL=$(awslocal sqs create-queue --queue-name iam-user-events-dev --query QueueUrl --output text)
echo "SQS queue iam-user-events-dev created: $QUEUE_URL"

QUEUE_ARN=$(awslocal sqs get-queue-attributes \
  --queue-url "$QUEUE_URL" \
  --attribute-names QueueArn \
  --query 'Attributes.QueueArn' --output text)

# Subscribe the queue to the topic with RawMessageDelivery=true so SQS message
# bodies are the raw envelope JSON and not wrapped in an SNS notification envelope.
awslocal sns subscribe \
  --topic-arn "$TOPIC_ARN" \
  --protocol sqs \
  --notification-endpoint "$QUEUE_ARN" \
  --attributes '{"RawMessageDelivery":"true"}'
echo "SQS queue subscribed to SNS topic"
