#!/usr/bin/env bash
# Idempotently registers iam-user-events JSON schemas in AWS Glue Schema Registry.
# Creates the registry if it does not exist, then creates or updates each schema.
# Re-running is always safe — Glue deduplicates identical definitions and returns
# the existing version UUID rather than creating a duplicate.
#
# Usage:
#   REGISTRY_NAME=iam-events \
#   AWS_REGION=ap-south-1 \
#   bash scripts/register-glue-schemas.sh
#
# Required env:
#   REGISTRY_NAME   — Glue registry name (e.g. iam-events, iam-events-prod)
#   AWS credentials — AWS_ACCESS_KEY_ID + AWS_SECRET_ACCESS_KEY, AWS_PROFILE,
#                     or IRSA / ECS task role (caller's responsibility)
#
# Optional env:
#   AWS_REGION      — defaults to ap-south-1

set -euo pipefail

REGISTRY_NAME="${REGISTRY_NAME:?REGISTRY_NAME env var is required}"
AWS_REGION="${AWS_REGION:-ap-south-1}"
export AWS_DEFAULT_REGION="$AWS_REGION"

# Schema directory — every *.json file here is registered automatically.
# Adding a new event type only requires creating the file; no list to update.
SCHEMA_DIR="internal/eventschema"

# Capture the triggering commit SHA once at startup so every registration is
# stamped with the exact source-control state that produced the schema files.
# This gives the full traceability chain:
#   schema name → Glue version UUID → CI run → git commit → PR / code review
GIT_COMMIT=$(git rev-parse --short HEAD 2>/dev/null || echo "unknown")
GIT_COMMIT_FULL=$(git rev-parse HEAD 2>/dev/null || echo "unknown")

# ── Colour helpers (no-op when not a TTY or CI strips colours) ────────────────
RED='\033[0;31m'; YELLOW='\033[0;33m'; GREEN='\033[0;32m'
CYAN='\033[0;36m'; BOLD='\033[1m'; RESET='\033[0m'
if [ "${NO_COLOR:-}" != "" ] || [ ! -t 1 ]; then
  RED=''; YELLOW=''; GREEN=''; CYAN=''; BOLD=''; RESET=''
fi

log_ok()    { echo -e "  ${GREEN}✔${RESET}  $*"; }
log_info()  { echo -e "  ${CYAN}·${RESET}  $*"; }
log_warn()  { echo -e "  ${YELLOW}⚠${RESET}  $*" >&2; }
log_error() { echo -e "  ${RED}✘${RESET}  $*" >&2; }

# die <schema_name> <operation> <aws_stderr>
# Prints a structured failure block and exits 1.
die() {
  local name="$1" op="$2" stderr_file="$3"
  echo "" >&2
  log_error "${BOLD}${name}${RESET} — ${op} failed"
  echo "" >&2
  if [ -s "$stderr_file" ]; then
    echo -e "  ${RED}AWS error:${RESET}" >&2
    sed 's/^/    /' "$stderr_file" >&2
    echo "" >&2
  fi
  echo -e "  ${YELLOW}Possible causes:${RESET}" >&2
  echo    "    • Schema definition is incompatible with the BACKWARD compatibility rule" >&2
  echo    "    • Registry '${REGISTRY_NAME}' does not exist or IAM access is denied" >&2
  echo    "    • Schema definition contains invalid JSON" >&2
  echo    "    • Glue schema version limit reached for this schema" >&2
  echo "" >&2
  echo    "  Run locally to inspect:" >&2
  echo    "    aws glue get-schema --schema-id 'RegistryName=${REGISTRY_NAME},SchemaName=${name}'" >&2
  rm -f "$stderr_file"
  exit 1
}

# wait_available <schema_name> <version_id>
# Polls every 3 s until the version reaches AVAILABLE (max 30 s).
# On FAILURE: fetches ErrorDetails from Glue and surfaces them before exiting.
wait_available() {
  local name="$1" vid="$2"
  for _ in $(seq 1 10); do
    local raw
    raw=$(aws glue get-schema-version \
      --schema-version-id "$vid" \
      --output json 2>/dev/null || echo '{"Status":"UNKNOWN"}')
    local status
    status=$(echo "$raw" | jq -r '.Status')
    case "$status" in
      AVAILABLE)
        return 0
        ;;
      FAILURE)
        local detail
        detail=$(echo "$raw" | jq -r '.ErrorDetails // "no details returned by Glue"')
        echo "" >&2
        log_error "${BOLD}${name}${RESET} — version ${vid} reached FAILURE state"
        echo "" >&2
        echo -e "  ${RED}Glue error detail:${RESET}" >&2
        echo    "    ${detail}" >&2
        echo "" >&2
        echo    "  This indicates the schema definition was rejected by Glue after submission." >&2
        echo    "  Check that the JSON is valid and conforms to the declared compatibility mode." >&2
        echo    "  Full version record:" >&2
        echo "$raw" | jq . | sed 's/^/    /' >&2
        return 1
        ;;
      UNKNOWN)
        log_warn "${name}: GetSchemaVersion returned no response — retrying..."
        ;;
      *)
        log_info "${name}: status=${status} — waiting..."
        ;;
    esac
    sleep 3
  done
  echo "" >&2
  log_error "${BOLD}${name}${RESET} — version ${vid} did not reach AVAILABLE in 30 s (last status: ${status})"
  echo    "  Check the Glue console or run:" >&2
  echo    "    aws glue get-schema-version --schema-version-id ${vid}" >&2
  return 1
}

# validate_schema_file <schema_name> <file_path>
# Pre-upload validation: JSON syntax + required structural invariants.
# Called per-schema before compacting and before any AWS API call.
#
# Checks:
#   1. JSON syntax       — jq empty (malformed JSON crashes Glue API calls)
#   2. type = "object"  — Glue event payload schemas must be root-object schemas
#   3. has "properties" — a schema without properties accepts any JSON, almost
#                         certainly unintentional for a typed event payload
#   4. $schema URI       — advisory warning; Glue doesn't require it but its
#                          absence causes check-jsonschema to skip meta-validation
#
# Returns non-zero on any structural violation; $STDERR_FILE holds jq error output.
validate_schema_file() {
  local name="$1" file="$2"

  # Pass 1: JSON syntax — must succeed before any jq queries.
  if ! jq empty < "$file" 2>"$STDERR_FILE"; then
    log_error "${name}: '${file}' is not valid JSON:"
    sed 's/^/    /' "$STDERR_FILE" >&2
    return 1
  fi

  # Pass 2: structural invariants.
  local schema_type has_properties schema_uri ok=true
  schema_type=$(jq -r '.type // "MISSING"' < "$file")
  has_properties=$(jq 'has("properties")' < "$file")
  schema_uri=$(jq -r '.["$schema"] // "MISSING"' < "$file")

  if [ "$schema_type" != "object" ]; then
    log_error "${name}: root 'type' must be \"object\" — got: \"${schema_type}\""
    ok=false
  fi
  if [ "$has_properties" != "true" ]; then
    log_error "${name}: missing required top-level keyword 'properties'"
    ok=false
  fi

  [ "$ok" = "true" ] || return 1

  # Advisory: missing $schema silently skips meta-schema validation in tooling.
  if [ "$schema_uri" = "MISSING" ]; then
    log_warn "${name}: no '\$schema' URI — expected \"http://json-schema.org/draft-07/schema#\""
  fi

  log_ok "${name}: JSON syntax and structure valid"
}

# ── Summary tracking ──────────────────────────────────────────────────────────
# Each entry: "<schema_name>|<label>|<version>|<version_id>"
SUMMARY=()

record() { SUMMARY+=("$1|$2|$3|$4"); }

# ── Header ────────────────────────────────────────────────────────────────────
echo ""
echo -e "${BOLD}=== Glue Schema Registry: ${REGISTRY_NAME} (${AWS_REGION}) ===${RESET}"
echo ""

# ── Verify registry is reachable ─────────────────────────────────────────────
# The workflow's "Ensure registry exists" step is the primary creation guard.
# This check is a fast-fail safety net for direct script invocations (local use,
# manual pipeline runs) where the workflow step does not run first.
echo -e "${BOLD}Registry${RESET}"
REGISTRY_ARN=$(aws glue get-registry \
  --registry-id "RegistryName=${REGISTRY_NAME}" \
  --query 'RegistryArn' --output text 2>/dev/null || echo "")
if [ -n "$REGISTRY_ARN" ]; then
  log_info "'${REGISTRY_NAME}' confirmed: ${REGISTRY_ARN}"
else
  log_warn "'${REGISTRY_NAME}' not found — attempting creation (run via CI for the primary guard)..."
  STDERR_FILE_REG=$(mktemp)
  if ! REGISTRY_ARN=$(aws glue create-registry \
      --registry-name "${REGISTRY_NAME}" \
      --query 'RegistryArn' --output text \
      2>"$STDERR_FILE_REG"); then
    if grep -q "AlreadyExistsException" "$STDERR_FILE_REG"; then
      log_info "'${REGISTRY_NAME}' already exists (concurrent creation)."
    else
      log_error "Failed to create registry '${REGISTRY_NAME}':"
      cat "$STDERR_FILE_REG" >&2
      rm -f "$STDERR_FILE_REG"
      exit 1
    fi
  else
    log_ok "'${REGISTRY_NAME}' created: ${REGISTRY_ARN}"
  fi
  rm -f "$STDERR_FILE_REG"
fi
echo ""

# check_schema_churn <schema_name>
# Warns if a schema has had too many versions in a short time window.
# Advisory only — exits 0 always, never blocks registration.
# Reads SCHEMA_ID and AWS_REGION from the outer loop scope.
#
# Required IAM: glue:ListSchemaVersions (covered by any glue:* grant)
#
# Configurable via env (set before calling the script):
#   CHURN_WINDOW_DAYS  — look-back period in days         (default: 7)
#   CHURN_THRESHOLD    — versions in window to warn        (default: 3)
check_schema_churn() {
  local name="$1"
  local window="${CHURN_WINDOW_DAYS:-7}"
  local threshold="${CHURN_THRESHOLD:-3}"

  # Compute cutoff date — GNU date (-d) on Linux/CI; BSD date (-v) on macOS.
  local cutoff
  cutoff=$(date -d "-${window} days" +%Y-%m-%d 2>/dev/null || \
           date -v"-${window}d"      +%Y-%m-%d 2>/dev/null || echo "")
  if [ -z "$cutoff" ]; then
    log_warn "${name}: churn check skipped (could not compute cutoff date)"
    return 0
  fi

  # Fetch up to 100 recent version records. Pagination is intentionally omitted:
  # >100 versions in any 7-day window is itself an extreme churn signal, and
  # querying beyond 100 adds latency for a check that is advisory-only.
  local raw
  raw=$(aws glue list-schema-versions \
    --schema-id "$SCHEMA_ID" \
    --max-results 100 \
    --output json \
    --region "${AWS_REGION}" 2>/dev/null || echo '{"SchemaVersions":[]}')

  local total recent
  total=$(echo "$raw" | jq \
    '[.SchemaVersions[] | select(.Status == "AVAILABLE")] | length' \
    2>/dev/null || echo "0")
  # ISO 8601 strings sort lexicographically, so >= with a YYYY-MM-DD cutoff is correct.
  recent=$(echo "$raw" | jq --arg cutoff "$cutoff" \
    '[.SchemaVersions[] | select(.Status == "AVAILABLE" and .CreatedTime >= $cutoff)] | length' \
    2>/dev/null || echo "0")

  if [ "$recent" -ge "$threshold" ] 2>/dev/null; then
    echo "" >&2
    log_warn "${name}:  ⚠  schema churn detected"
    log_warn "  ${recent} AVAILABLE version(s) registered in the last ${window} day(s)  (threshold: ${threshold})"
    log_warn "  Total AVAILABLE versions: ${total}"
    log_warn ""
    log_warn "  Frequent schema changes can indicate:"
    log_warn "    • Iterative fixes that could be batched into fewer releases"
    log_warn "    • A schema design still in flux — consider stabilising before promoting"
    log_warn "    • Consider creating '${name}.v2' as a clean-slate replacement"
    log_warn ""
    log_warn "  Override thresholds:  CHURN_WINDOW_DAYS=${window}  CHURN_THRESHOLD=${threshold}"
    log_warn "  This is advisory — registration succeeded and consumers are unaffected."
    echo "" >&2
  fi
  return 0
}

# ── Schemas ───────────────────────────────────────────────────────────────────
echo -e "${BOLD}Schemas${RESET}"
STDERR_FILE=$(mktemp)
trap 'rm -f "$STDERR_FILE"' EXIT

for FILE in "${SCHEMA_DIR}"/*.json; do
  SCHEMA_NAME=$(basename "$FILE" .json)

  if [ ! -f "$FILE" ]; then
    log_error "Schema file '${FILE}' not found. Run from the repo root."
    exit 1
  fi

  # Validate syntax and structure before any AWS API call.
  # Failing here is cheap — failing inside create-schema leaves no partial state
  # but wastes a round-trip and produces a less clear error message.
  validate_schema_file "$SCHEMA_NAME" "$FILE" || exit 1

  # Compact to a single line — AWS Glue API requires a JSON string, not a document.
  SCHEMA_DEF=$(jq -c . < "$FILE")
  SCHEMA_ID="RegistryName=${REGISTRY_NAME},SchemaName=${SCHEMA_NAME}"

  if ! aws glue get-schema --schema-id "$SCHEMA_ID" &>/dev/null; then
    # ── First registration ────────────────────────────────────────────────────
    if ! RESULT=$(aws glue create-schema \
        --registry-id "RegistryName=${REGISTRY_NAME}" \
        --schema-name "${SCHEMA_NAME}" \
        --data-format JSON \
        --compatibility BACKWARD \
        --schema-definition "${SCHEMA_DEF}" \
        --output json \
        2>"$STDERR_FILE"); then
      die "$SCHEMA_NAME" "create-schema" "$STDERR_FILE"
    fi

    VID=$(echo "$RESULT" | jq -r '.SchemaVersionId')
    VSTATUS=$(echo "$RESULT" | jq -r '.SchemaVersionStatus')

    if [ "$VSTATUS" != "AVAILABLE" ]; then
      log_info "${SCHEMA_NAME}: waiting for version 1 to become AVAILABLE..."
      wait_available "$SCHEMA_NAME" "$VID"
    fi

    log_ok "${SCHEMA_NAME}  ${GREEN}[CREATED]${RESET}  version=1  id=${VID}  commit=${GIT_COMMIT}"
    record "$SCHEMA_NAME" "CREATED" "1" "$VID"

  else
    # ── Update: register new version (noop if definition unchanged) ───────────
    # Glue returns Status=AVAILABLE immediately when the definition is a duplicate
    # of an existing version. Status=PENDING means a genuinely new version was
    # submitted and is awaiting validation.

    # Capture the current version UUID before registering so we can log the
    # old → new transition and give operators a concrete rollback reference.
    PREV_VID=$(aws glue get-schema \
      --schema-id "$SCHEMA_ID" \
      --query 'SchemaVersionId' --output text \
      2>/dev/null || echo "")

    if ! RESULT=$(aws glue register-schema-version \
        --schema-id "$SCHEMA_ID" \
        --schema-definition "${SCHEMA_DEF}" \
        --output json \
        2>"$STDERR_FILE"); then
      die "$SCHEMA_NAME" "register-schema-version" "$STDERR_FILE"
    fi

    VID=$(echo "$RESULT" | jq -r '.SchemaVersionId')
    VNUM=$(echo "$RESULT" | jq -r '.VersionNumber')
    STATUS=$(echo "$RESULT" | jq -r '.Status')

    if [ "$STATUS" = "AVAILABLE" ]; then
      # Dedup: Glue confirmed this definition already exists — no new version.
      log_ok "${SCHEMA_NAME}  ${CYAN}[UNCHANGED]${RESET}  version=${VNUM}  id=${VID}"
      record "$SCHEMA_NAME" "UNCHANGED" "$VNUM" "$VID"
    else
      # New version submitted — wait for Glue to validate it.
      log_info "${SCHEMA_NAME}: new version ${VNUM} submitted (${STATUS}) — waiting..."
      if ! wait_available "$SCHEMA_NAME" "$VID"; then
        log_error "${SCHEMA_NAME}: version ${VNUM} (${VID}) failed validation."
        echo "" >&2
        echo    "  The previous schema version is still active and consumers are unaffected." >&2
        echo    "  Fix the schema definition and re-run this script." >&2
        exit 1
      fi
      log_ok "${SCHEMA_NAME}  ${GREEN}[NEW VERSION]${RESET}  version=${VNUM}  id=${VID}  commit=${GIT_COMMIT}"
      if [ -n "$PREV_VID" ] && [ "$PREV_VID" != "None" ]; then
        log_info "  version transition:"
        log_info "    previous  ${PREV_VID}"
        log_info "    new       ${VID}"
      fi
      check_schema_churn "$SCHEMA_NAME"
      record "$SCHEMA_NAME" "NEW VERSION" "$VNUM" "${PREV_VID:0:8}...→${VID}"
    fi
  fi
done

# ── Summary table ─────────────────────────────────────────────────────────────
echo ""
echo -e "${BOLD}Summary${RESET}"
printf "  %-35s %-13s %-8s %s\n" "Schema" "Status" "Version" "Version ID"
printf "  %-35s %-13s %-8s %s\n" "------" "------" "-------" "----------"
for ROW in "${SUMMARY[@]}"; do
  IFS='|' read -r S_NAME S_LABEL S_VER S_VID <<< "$ROW"
  case "$S_LABEL" in
    CREATED)     COLOUR="$GREEN" ;;
    "NEW VERSION") COLOUR="$GREEN" ;;
    UNCHANGED)   COLOUR="$CYAN" ;;
    *)           COLOUR="$RESET" ;;
  esac
  printf "  %-35s ${COLOUR}%-13s${RESET} %-8s %s\n" "$S_NAME" "$S_LABEL" "$S_VER" "$S_VID"
done
echo ""
echo -e "  ${CYAN}·${RESET}  NEW VERSION entries show prev[0:8]...→new-uuid for rollback reference."
echo -e "  ${CYAN}·${RESET}  Commit: ${GIT_COMMIT_FULL}  (all schemas stamped with this SHA)"

echo ""
echo -e "${BOLD}=== All schemas registered in '${REGISTRY_NAME}'. ===${RESET}"
echo ""

# ── GitHub Actions job summary ────────────────────────────────────────────────
# Writes a markdown table to the job-summary tab in the GitHub Actions UI.
# Shows schema name → status → version number → full version UUID so operators
# can link a deployment run to the exact Glue version IDs that were registered.
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  {
    printf '## Glue Schema Registry: `%s` (%s)\n\n' "${REGISTRY_NAME}" "${AWS_REGION}"
    echo "| Schema | Status | Version | Version ID |"
    echo "|--------|--------|---------|------------|"
    for ROW in "${SUMMARY[@]}"; do
      IFS='|' read -r S_NAME S_LABEL S_VER S_VID <<< "$ROW"
      # For NEW VERSION, S_VID is "prev[0:8]...→<full-vid>" — extract the new VID only.
      case "$S_LABEL" in
        "NEW VERSION") S_VID_FULL="${S_VID##*→}" ;;
        *)             S_VID_FULL="$S_VID" ;;
      esac
      printf '| `%s` | %s | %s | `%s` |\n' "$S_NAME" "$S_LABEL" "$S_VER" "$S_VID_FULL"
    done
    echo ""
    echo "_Registry \`${REGISTRY_NAME}\` · Region \`${AWS_REGION}\` · Commit \`${GIT_COMMIT}\`_"
  } >> "$GITHUB_STEP_SUMMARY"
fi

# ── Metrics file ──────────────────────────────────────────────────────────────
# Written to ${RUNNER_TEMP} when running inside GitHub Actions so the workflow's
# "Emit metrics" step can forward counts to CloudWatch and Prometheus.
if [ -n "${RUNNER_TEMP:-}" ]; then
  _M_CREATED=0; _M_NEW=0; _M_UNCHANGED=0
  for _ROW in "${SUMMARY[@]}"; do
    IFS='|' read -r _ _LABEL _ _ <<< "$_ROW"
    case "$_LABEL" in
      CREATED)      _M_CREATED=$((_M_CREATED + 1)) ;;
      "NEW VERSION") _M_NEW=$((_M_NEW + 1)) ;;
      UNCHANGED)    _M_UNCHANGED=$((_M_UNCHANGED + 1)) ;;
    esac
  done
  printf '{"created":%d,"new_versions":%d,"unchanged":%d}\n' \
    "$_M_CREATED" "$_M_NEW" "$_M_UNCHANGED" \
    > "${RUNNER_TEMP}/schema-register-metrics.json"

  # Write a schema → VID map for deployment traceability.
  # Downstream jobs (e.g. a release-tag workflow) can read this to record which
  # exact Glue version IDs were active for a given deploy.
  {
    printf '{"registry":"%s","region":"%s","commit":"%s","schemas":[' "${REGISTRY_NAME}" "${AWS_REGION}" "${GIT_COMMIT_FULL}"
    _SEP=""
    for _ROW in "${SUMMARY[@]}"; do
      IFS='|' read -r _S_NAME _S_LABEL _S_VER _S_VID <<< "$_ROW"
      case "$_S_LABEL" in
        "NEW VERSION") _VID_J="${_S_VID##*→}" ;;
        *)             _VID_J="${_S_VID}" ;;
      esac
      printf '%s{"name":"%s","status":"%s","version":%s,"vid":"%s"}' \
        "$_SEP" "$_S_NAME" "$_S_LABEL" "$_S_VER" "$_VID_J"
      _SEP=","
    done
    printf ']}\n'
  } > "${RUNNER_TEMP}/schema-versions.json"
fi
