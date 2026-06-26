#!/usr/bin/env bash
# Thin wrapper around the platform-schemagov Docker image.
#
# Usage:
#   scripts/schema-gov.sh validate --asyncapi api/asyncapi.yaml --schema-dir internal/eventschema
#   scripts/schema-gov.sh diff --current a.json --proposed b.json
#   scripts/schema-gov.sh register --registry my-registry --schema-dir internal/eventschema
#
# The IMAGE variable is read from the environment, falling back to the pinned version.
# Override locally: IMAGE=ghcr.io/bcbp-solutions-fzc-llc/platform-schemagov:latest ./scripts/schema-gov.sh ...
#
# AWS credentials (AWS_ACCESS_KEY_ID, AWS_SECRET_ACCESS_KEY, AWS_SESSION_TOKEN, AWS_REGION)
# are forwarded from the current environment when present.

set -euo pipefail

IMAGE="${SCHEMA_GOV_IMAGE:-ghcr.io/bcbp-solutions-fzc-llc/platform-schemagov:v0.1.0}"

exec docker run --rm \
  -v "${PWD}:/workspace" \
  -e AWS_ACCESS_KEY_ID="${AWS_ACCESS_KEY_ID:-}" \
  -e AWS_SECRET_ACCESS_KEY="${AWS_SECRET_ACCESS_KEY:-}" \
  -e AWS_SESSION_TOKEN="${AWS_SESSION_TOKEN:-}" \
  -e AWS_REGION="${AWS_REGION:-}" \
  -e AWS_ENDPOINT_URL="${AWS_ENDPOINT_URL:-}" \
  -e GITHUB_ACTIONS="${GITHUB_ACTIONS:-}" \
  "$IMAGE" "$@"
