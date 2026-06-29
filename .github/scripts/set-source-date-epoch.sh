#!/usr/bin/env bash
set -euo pipefail
echo "SOURCE_DATE_EPOCH=$(git log -1 --format=%ct)" >> "$GITHUB_ENV"
