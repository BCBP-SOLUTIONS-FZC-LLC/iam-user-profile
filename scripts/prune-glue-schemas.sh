#!/usr/bin/env bash
# Archive and prune orphaned schemas from the Glue Schema Registry.
#
# A schema is an orphan when it exists in Glue but has no corresponding file in
# internal/eventschema/.  This state indicates the schema has been retired and its
# JSON file removed from the repo (the standard lifecycle enforced by
# check-schema-lifecycle.py and the schema-registry CI workflow).
#
# Dry-run (default):
#   Prints each orphaned schema and its version count.  No AWS mutations.
#
# Execute mode (--execute):
#   For each orphaned schema —
#     1. Fetches every version definition from Glue.
#     2. Writes the raw JSON Schema to docs/schema-archive/{schema}/vN.json.
#     3. Writes _meta.json with provenance metadata.
#     4. Deletes the schema (all versions) from Glue via glue:DeleteSchema.
#   Caller is responsible for git-committing the archive dir.
#
# Archive layout:
#   docs/schema-archive/
#     {schema-name}/
#       _meta.json   — {schema, registry, environment, pruned_at, versions_archived}
#       v1.json      — raw JSON Schema as stored in Glue
#       v2.json
#       ...
#
# Usage:
#   scripts/prune-glue-schemas.sh \
#     --registry  iam-events            \
#     --region    ap-south-1            \
#     [--schema-dir  internal/eventschema]  \
#     [--archive-dir docs/schema-archive]   \
#     [--execute]
#
# Required IAM permissions (both modes):
#   glue:ListSchemas
#   glue:ListSchemaVersions
#
# Additional permissions (execute mode only):
#   glue:GetSchemaVersion
#   glue:DeleteSchema
#
# Outputs:
#   ${RUNNER_TEMP}/schema-prune-metrics.json  →  {candidates, pruned, archived, schemas:[]}
#   stdout                                    →  human-readable log
#
# Exit codes: always 0 (errors are logged and skipped).

set -uo pipefail

REGISTRY_NAME=""
AWS_REGION="${AWS_REGION:-ap-south-1}"
SCHEMA_DIR="internal/eventschema"
ARCHIVE_DIR="docs/schema-archive"
EXECUTE=0
METRICS_DIR="${RUNNER_TEMP:-/tmp}"
ENVIRONMENT="${ENVIRONMENT:-unknown}"
_W=38  # column width for schema names in output

# ── Argument parsing ──────────────────────────────────────────────────────────

_usage() {
  printf 'Usage: %s --registry NAME [--region R] [--schema-dir D] [--archive-dir D] [--execute]\n' "$0" >&2
  exit 2
}

while [ $# -gt 0 ]; do
  case "$1" in
    --registry)    REGISTRY_NAME="$2";  shift 2 ;;
    --region)      AWS_REGION="$2";     shift 2 ;;
    --schema-dir)  SCHEMA_DIR="$2";     shift 2 ;;
    --archive-dir) ARCHIVE_DIR="$2";    shift 2 ;;
    --execute)     EXECUTE=1;           shift   ;;
    *) _usage ;;
  esac
done

[ -z "${REGISTRY_NAME}" ] && { printf 'ERROR: --registry is required\n' >&2; exit 2; }

# ── Retry helper (matches schema-registry.yml pattern) ───────────────────────

retry() {
  local n=0 delay=1 _err
  _err=$(mktemp)
  until "$@" 2>"$_err"; do
    n=$((n + 1))
    if [ "$n" -ge 3 ]; then
      printf '  ✘  Glue API: all 3 attempts failed\n' >&2
      cat "$_err" >&2; rm -f "$_err"; return 1
    fi
    if grep -qiE "Throttl|TooManyRequests|Rate exceeded" "$_err" 2>/dev/null; then
      [ "$delay" -lt 10 ] && delay=10
    fi
    printf '  ⟳  attempt %d failed — retrying in %ds\n' "$n" "$delay" >&2
    sleep $(( delay + RANDOM % (delay / 2 + 1) ))
    delay=$(( delay * 2 > 60 ? 60 : delay * 2 ))
  done
  rm -f "$_err"
}

# ── Header ────────────────────────────────────────────────────────────────────

if [ "${EXECUTE}" -eq 1 ]; then
  echo "── Glue Schema Registry prune  [EXECUTE MODE] ───────────────────────────────"
else
  echo "── Glue Schema Registry prune  [DRY RUN — no mutations] ────────────────────"
fi
printf '   Registry  : %s\n' "${REGISTRY_NAME}"
printf '   Region    : %s\n' "${AWS_REGION}"
printf '   Schema dir: %s\n' "${SCHEMA_DIR}"
if [ "${EXECUTE}" -eq 1 ]; then
  printf '   Archive   : %s\n' "${ARCHIVE_DIR}"
fi
echo ""

# ── List schemas currently in Glue ───────────────────────────────────────────

GLUE_SCHEMAS=$(retry aws glue list-schemas \
  --registry-id "RegistryName=${REGISTRY_NAME}" \
  --query 'Schemas[].SchemaName' \
  --output text \
  --region "${AWS_REGION}" 2>/dev/null || echo "")

if [ -z "${GLUE_SCHEMAS}" ] || [ "${GLUE_SCHEMAS}" = "None" ]; then
  echo "  ·  Registry '${REGISTRY_NAME}' is empty or does not exist — nothing to prune."
  printf '{"candidates":0,"pruned":0,"archived":0,"schemas":[]}\n' \
    > "${METRICS_DIR}/schema-prune-metrics.json"
  exit 0
fi

# ── Identify orphans (in Glue, absent from schema-dir) ───────────────────────

CANDIDATES=()
while IFS= read -r _schema; do
  [ -z "$_schema" ] && continue
  if [ ! -f "${SCHEMA_DIR}/${_schema}.json" ]; then
    CANDIDATES+=("$_schema")
  fi
done <<< "${GLUE_SCHEMAS}"

if [ "${#CANDIDATES[@]}" -eq 0 ]; then
  echo "  ✔  No orphaned schemas — all Glue schemas have a corresponding repo file."
  printf '{"candidates":0,"pruned":0,"archived":0,"schemas":[]}\n' \
    > "${METRICS_DIR}/schema-prune-metrics.json"
  exit 0
fi

printf '  Found %d orphaned schema(s) (in Glue, no file in %s/):\n' \
  "${#CANDIDATES[@]}" "${SCHEMA_DIR}"
echo ""

# ── Process each candidate ────────────────────────────────────────────────────

PRUNED=0
ARCHIVED=0
METRICS_SCHEMAS="[]"

for _schema in "${CANDIDATES[@]}"; do

  # Count versions in Glue for this schema
  VERSION_JSON=$(retry aws glue list-schema-versions \
    --schema-id "RegistryName=${REGISTRY_NAME},SchemaName=${_schema}" \
    --query 'SchemaVersions[].{id:SchemaVersionId,num:VersionNumber}' \
    --output json \
    --region "${AWS_REGION}" 2>/dev/null || echo "[]")
  VERSION_COUNT=$(printf '%s' "${VERSION_JSON}" | jq 'length' 2>/dev/null || echo 0)

  printf '  ○  %-*s  %d version(s)\n' "${_W}" "${_schema}" "${VERSION_COUNT}"

  # ── Dry-run path ──────────────────────────────────────────────────────────

  if [ "${EXECUTE}" -eq 0 ]; then
    printf '     [DRY RUN] would archive %d version(s) → %s/%s/\n' \
      "${VERSION_COUNT}" "${ARCHIVE_DIR}" "${_schema}"
    printf '     [DRY RUN] would delete schema from Glue\n'
    METRICS_SCHEMAS=$(printf '%s' "${METRICS_SCHEMAS}" | \
      jq --arg s "${_schema}" --argjson v "${VERSION_COUNT}" \
      '. += [{"schema":$s,"versions":$v,"action":"dry-run"}]' 2>/dev/null || echo "${METRICS_SCHEMAS}")
    echo ""
    continue
  fi

  # ── Execute path: archive then delete ─────────────────────────────────────

  SCHEMA_ARCHIVE_DIR="${ARCHIVE_DIR}/${_schema}"
  mkdir -p "${SCHEMA_ARCHIVE_DIR}"

  VERSIONS_ARCHIVED=0
  while IFS= read -r _entry; do
    _vid=$(printf '%s'  "${_entry}" | jq -r '.id'  2>/dev/null || echo "")
    _vnum=$(printf '%s' "${_entry}" | jq -r '.num' 2>/dev/null || echo "0")
    [ -z "${_vid}" ] || [ "${_vid}" = "null" ] && continue

    DEF=$(retry aws glue get-schema-version \
      --schema-version-id "${_vid}" \
      --query 'SchemaDefinition' \
      --output text \
      --region "${AWS_REGION}" 2>/dev/null || echo "")

    if [ -n "${DEF}" ] && [ "${DEF}" != "None" ]; then
      # Pretty-print if valid JSON; store raw otherwise (guards against non-JSON formats)
      printf '%s' "${DEF}" | jq . > "${SCHEMA_ARCHIVE_DIR}/v${_vnum}.json" 2>/dev/null \
        || printf '%s\n' "${DEF}" > "${SCHEMA_ARCHIVE_DIR}/v${_vnum}.json"
      VERSIONS_ARCHIVED=$((VERSIONS_ARCHIVED + 1))
      printf '     ✔  archived v%s → %s/v%s.json\n' "${_vnum}" "${SCHEMA_ARCHIVE_DIR}" "${_vnum}"
    else
      printf '     ⚠  v%s definition unavailable (skipped)\n' "${_vnum}" >&2
    fi
  done < <(printf '%s' "${VERSION_JSON}" | jq -c '.[]' 2>/dev/null || true)

  # Provenance metadata — recorded before the Glue delete so it survives even if
  # delete fails; the archive is complete regardless of the delete outcome.
  NOW=$(date -u "+%Y-%m-%dT%H:%M:%SZ")
  jq -n \
    --arg schema    "${_schema}" \
    --arg registry  "${REGISTRY_NAME}" \
    --arg env       "${ENVIRONMENT}" \
    --arg pruned_at "${NOW}" \
    --argjson vers  "${VERSIONS_ARCHIVED}" \
    '{schema:$schema, registry:$registry, environment:$env, pruned_at:$pruned_at, versions_archived:$vers}' \
    > "${SCHEMA_ARCHIVE_DIR}/_meta.json"

  ARCHIVED=$((ARCHIVED + VERSIONS_ARCHIVED))

  # Delete schema from Glue (deletes all versions atomically)
  if retry aws glue delete-schema \
       --schema-id "RegistryName=${REGISTRY_NAME},SchemaName=${_schema}" \
       --region "${AWS_REGION}" > /dev/null; then
    printf '     ✔  deleted from Glue  (%d version(s) archived)\n' "${VERSIONS_ARCHIVED}"
    PRUNED=$((PRUNED + 1))
    METRICS_SCHEMAS=$(printf '%s' "${METRICS_SCHEMAS}" | \
      jq --arg s "${_schema}" --argjson v "${VERSIONS_ARCHIVED}" \
      '. += [{"schema":$s,"versions_archived":$v,"action":"pruned"}]' 2>/dev/null || echo "${METRICS_SCHEMAS}")
  else
    printf '     ✘  Glue delete failed — archive preserved at %s/\n' "${SCHEMA_ARCHIVE_DIR}" >&2
    METRICS_SCHEMAS=$(printf '%s' "${METRICS_SCHEMAS}" | \
      jq --arg s "${_schema}" --argjson v "${VERSIONS_ARCHIVED}" \
      '. += [{"schema":$s,"versions_archived":$v,"action":"delete-failed"}]' 2>/dev/null || echo "${METRICS_SCHEMAS}")
  fi
  echo ""
done

# ── Summary ───────────────────────────────────────────────────────────────────

echo "── Summary ────────────────────────────────────────────────────────────────────"
if [ "${EXECUTE}" -eq 1 ]; then
  printf '  Pruned  : %d schema(s) deleted from Glue\n' "${PRUNED}"
  printf '  Archived: %d version definition(s) → %s/\n' "${ARCHIVED}" "${ARCHIVE_DIR}"
  if [ "${PRUNED}" -lt "${#CANDIDATES[@]}" ]; then
    FAILED=$(( ${#CANDIDATES[@]} - PRUNED ))
    printf '  ⚠  %d schema(s) failed to delete — archives retained, Glue entry still present\n' \
      "${FAILED}" >&2
  fi
else
  printf '  %d orphaned schema(s) found. Re-run with --execute to archive and delete.\n' \
    "${#CANDIDATES[@]}"
fi

# ── Metrics file ──────────────────────────────────────────────────────────────

jq -n \
  --argjson candidates "${#CANDIDATES[@]}" \
  --argjson pruned     "${PRUNED}" \
  --argjson archived   "${ARCHIVED}" \
  --argjson schemas    "${METRICS_SCHEMAS}" \
  '{candidates:$candidates, pruned:$pruned, archived:$archived, schemas:$schemas}' \
  > "${METRICS_DIR}/schema-prune-metrics.json"
printf '  ·  metrics → %s/schema-prune-metrics.json\n' "${METRICS_DIR}"

exit 0
