#!/usr/bin/env bash
# PreToolUse guard (Edit|Write|MultiEdit): blocks edits that CI would reject
# later. Exit 2 = block; stderr is fed back to Claude as the reason.
#
#   UP-INV-1 — .env holds local config/secrets; edit .env-example instead.
#   UP-INV-2 — A migration already on origin/main is immutable; schema changes
#              go in a new additive NNNNNN_<name>.{up,down}.sql.
#   UP-INV-3 — Non-LOCAL SET app.tenant_id leaks tenant across PgBouncer
#              backends (RLS violation).
#   UP-INV-4 — database/sql or raw pgxpool/pgx construction bypasses the
#              pgcommon pool, GUC binding, and tracing.
#   UP-INV-5 — SQS/SNS SDK imported outside cmd/server/main.go bypasses
#              platform-events wiring (S3 is allowed in the s3 adapter).
#   UP-INV-6 — outbox.Enqueue* outside internal/adapter/outbound/eventbus/
#              publisher.go bypasses the validating codec and ordering logic.
#   UP-INV-7 — internal/core/* importing an adapter breaks Clean Architecture
#              (service layer may import only internal/adapter/outbound/metrics).
#   UP-INV-8 — "additionalProperties": false in internal/eventschema/*.json
#              breaks the open-schema contract (CI Pass 5).
#   UP-INV-9 — DisallowUnknownFields / sonic.ConfigStrict in consumer code
#              breaks forward-compatibility of SQS event decoding (CI Pass 6).
#
# Fails closed: any unexpected error (missing jq, bad JSON) blocks the edit.
# Best-effort only — file changes made via Bash are not seen; CI is the gate.
set -euo pipefail
trap 'echo "guard-invariants.sh failed unexpectedly (line $LINENO); edit blocked. Install jq or fix the hook." >&2; exit 2' ERR

command -v jq >/dev/null || { echo "guard-invariants.sh needs jq (brew install jq); edit blocked." >&2; exit 2; }

input=$(cat)
file=$(jq -r '.tool_input.file_path // empty' <<<"$input")
[ -z "$file" ] && exit 0

# Normalise to absolute path with symlinks resolved on the existing parent dir
# (the file itself may not exist yet), so /var vs /private/var paths match.
case "$file" in /*) ;; *) file="${CLAUDE_PROJECT_DIR:-$PWD}/$file" ;; esac
dir=$(dirname "$file")
while [ ! -d "$dir" ]; do dir=$(dirname "$dir"); done
file="$(cd "$dir" && pwd -P)${file#"$dir"}"
path="/${file#/}"
base=$(basename "$path")

content=$(jq -r '[.tool_input.content, .tool_input.new_string, (.tool_input.edits // [] | .[].new_string)] | map(select(. != null)) | join("\n")' <<<"$input")

block() { echo "Blocked ($1): $2" >&2; exit 2; }

# UP-INV-1 — .env
[[ "$base" == ".env" ]] && block "UP-INV-1" ".env holds local config/secrets and is not edited by Claude. Edit .env-example instead, or ask the user to update .env directly."

# UP-INV-2 — immutable migrations (git-based: only blocks files already on origin/main)
if [[ "$path" == */internal/adapter/outbound/postgres/migrations/*.sql ]]; then
  if top=$(git -C "$dir" rev-parse --show-toplevel 2>/dev/null); then
    top=$(cd "$top" && pwd -P)
    rel="${file#"$top"/}"
    if git -C "$top" cat-file -e "origin/main:$rel" 2>/dev/null; then
      block "UP-INV-2" "$base is already on main; migrations are additive only. Add a new NNNNNN_<name>.{up,down}.sql (next number after the highest in the directory) instead of editing it."
    fi
  fi
fi

# Classify production Go files (excludes tests and the test/ tree)
is_prod_go=false
if [[ "$path" == *.go && "$path" != *_test.go \
   && ( "$path" == */cmd/* || "$path" == */internal/* || "$path" == */pkg/* ) \
   && "$path" != */test/* ]]; then
  is_prod_go=true
fi

# UP-INV-3 — non-LOCAL SET app.tenant_id (RLS GUC must be SET LOCAL via pgcommon)
if [[ ( "$path" == *.go || "$path" == *.sql ) \
   && ( "$path" == */cmd/* || "$path" == */internal/* ) ]] \
  && grep -E '\bSET[[:space:]]+("?app\.tenant_id"?)[[:space:]]*=' <<<"$content" \
     | grep -v 'SET LOCAL' | grep -qv 'set_config'; then
  block "UP-INV-3" "a session-level SET app.tenant_id leaks the tenant across PgBouncer backends. Bind the GUC with pgcommon (SET LOCAL) via requestctx.WithTenant inside RunInTx."
fi

if $is_prod_go; then
  # UP-INV-4 — direct database/sql or pgxpool/pgx construction
  if grep -q '"database/sql"' <<<"$content"; then
    block "UP-INV-4" "database/sql bypasses the pgcommon pool, GUC binding and tracing. Use pgx through pgcommon (internal/adapter/outbound/postgres)."
  fi
  if grep -Eq '\bpgxpool\.(New|NewWithConfig|Connect)[[:space:]]*\(|\bpgx\.Connect(Config)?[[:space:]]*\(' <<<"$content"; then
    block "UP-INV-4" "construct pools only via pgcommon.NewPool (internal/adapter/outbound/postgres). Direct pgxpool/pgx construction bypasses GUC binding."
  fi

  # UP-INV-5 — SQS/SNS SDK outside cmd/server/main.go (S3 is allowed in its adapter)
  if [[ "$path" != */cmd/server/main.go ]] \
    && grep -Eq '"github\.com/aws/aws-sdk-go-v2/service/(sns|sqs)(/[a-z0-9]+)*"' <<<"$content"; then
    block "UP-INV-5" "only cmd/server/main.go may import the SQS/SNS SDK (to hand clients to platform-events). Publish via port.EventPublisher; consume via the registered platform-events handler."
  fi

  # UP-INV-6 — outbox.Enqueue* outside the eventbus publisher
  if [[ "$path" != */internal/adapter/outbound/eventbus/publisher.go ]] \
    && grep -v '^[[:space:]]*//' <<<"$content" \
       | grep -Eq '\boutbox\.(Enqueue|EnqueueOrdered)[[:space:]]*\('; then
    block "UP-INV-6" "outbox writes go only through eventbus.Publisher (internal/adapter/outbound/eventbus/publisher.go). Use port.EventPublisher from the service layer."
  fi

  # UP-INV-7 — Clean Architecture: internal/core/* must not import adapters
  if [[ "$path" == */internal/core/* ]]; then
    hits=$(grep -Eo '"github\.com/BCBP-SOLUTIONS-FZC-LLC/iam-user-profile/internal/adapter/[^"]*"' <<<"$content" || true)
    # Service layer may import the observability package (metrics recording)
    if [[ "$path" == */internal/core/service/* ]]; then
      hits=$(grep -v '/internal/adapter/outbound/metrics"' <<<"$hits" || true)
    fi
    if [ -n "$hits" ]; then
      block "UP-INV-7" "internal/core must not import adapters ($(tr '\n' ' ' <<<"$hits")). Add a port interface in internal/core/port and implement it in the adapter."
    fi
  fi
fi

# UP-INV-8 — open-schema contract: no additionalProperties: false in event schemas
if [[ "$path" == */internal/eventschema/*.json ]] \
  && grep -q '"additionalProperties"[[:space:]]*:[[:space:]]*false' <<<"$content"; then
  block "UP-INV-8" 'event schemas must declare "additionalProperties": true (open-schema contract). CI Pass 5 enforces this — use true, not false.'
fi

# UP-INV-9 — forward-compatible SQS event decoding in consumer code
if [[ "$path" == */internal/adapter/inbound/consumer/*.go && "$path" != *_test.go ]] \
  && grep -qE 'DisallowUnknownFields|sonic\.ConfigStrict' <<<"$content"; then
  block "UP-INV-9" "inbound SQS event decoders must be forward-compatible. DisallowUnknownFields and sonic.ConfigStrict crash on new fields added by producers. CI Pass 6 warns on this."
fi

exit 0
