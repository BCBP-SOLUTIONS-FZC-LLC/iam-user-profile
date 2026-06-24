#!/usr/bin/env bash
# Emit Glue Schema Registry operational metrics to CloudWatch, Prometheus, and logs.
#
# Reads JSON metric files written by prior workflow steps:
#   ${RUNNER_TEMP}/schema-diff-metrics.json     — {"breaking_count": N}
#   ${RUNNER_TEMP}/schema-orphan-metrics.json   — {"orphan_count": N}
#   ${RUNNER_TEMP}/schema-register-metrics.json — {"created": N, "new_versions": N, "unchanged": N}
#   ${RUNNER_TEMP}/schema-versions.json         — per-schema {name, status, version, vid}
#
# Missing files default to zero / empty — safe when a step was skipped or did not run
# (e.g. register metrics and schema-versions.json are absent in the pr-check job).
#
# Outputs (all best-effort — script always exits 0):
#   stdout      — Prometheus text exposition format + structured log line
#   CloudWatch  — aws cloudwatch put-metric-data (one call per metric)
#   Pushgateway — curl POST to PUSHGATEWAY_URL (only when that env var is set)
#
# Prometheus metrics emitted:
#   glue_schema_registry_breaking_changes_blocked  — breaking changes blocked this run
#   glue_schema_registry_orphaned_schemas          — schemas in Glue with no repo file
#   glue_schema_registry_registrations_total       — schemas processed this run (created+new+unchanged)
#   glue_schema_registry_schemas_registered        — breakdown by result label
#   glue_schema_registry_job_succeeded             — 1 if job.status == success, 0 otherwise
#   glue_schema_version                            — current version number per schema (churn tracking)
#
# Required env:
#   REGISTRY_NAME  — Glue registry name (e.g. iam-events)
#   AWS_REGION     — AWS region
#   ENVIRONMENT    — staging | production
#   JOB_STATUS     — GitHub Actions ${{ job.status }}: success | failure | cancelled
#
# Optional env:
#   PUSHGATEWAY_URL                — Prometheus Pushgateway endpoint, e.g. http://pushgateway:9091
#                                    Leave unset to skip Pushgateway emission entirely.
#   METRICS_NAMESPACE              — CloudWatch namespace (default: BCBP/SchemaRegistry)
#   ORPHAN_ALERT_THRESHOLD         — orphan count that triggers a ::warning:: annotation and
#                                    sets the CloudWatch alarm threshold (default: 5)
#   REGISTRATIONS_SPIKE_THRESHOLD  — total registrations per run that triggers a spike warning
#                                    and sets the CloudWatch alarm threshold (default: 10)
#   UNUSED_EVENTS_ALERT_THRESHOLD  — unused event count that triggers a ::warning:: annotation
#                                    and sets the UnusedEvents-High alarm threshold (default: 1)
#                                    An event is "unused" when check-event-usage.py reports it
#                                    as NEVER_SEEN in the configured USAGE_LOOKBACK_DAYS window.
#                                    Only meaningful when the "Assess event usage" step ran.
#   ALARM_SNS_ARN                  — SNS topic ARN for CloudWatch alarm notifications; if set,
#                                    creates/updates up to four alarms idempotently each run:
#                                      {registry}-{env}-BreakingChangesBlocked
#                                      {registry}-{env}-OrphanedSchemas-High
#                                      {registry}-{env}-RegistrationsSpike
#                                      {registry}-{env}-UnusedEvents-High  (only when usage data present)
#                                    Requires cloudwatch:PutMetricAlarm in the IAM policy.
#                                    Leave unset to skip alarm creation entirely.
#
# CloudWatch dimensions emitted (all metrics):
#   Name=Environment,Value={staging|production}
#   Name=RegistryName,Value={REGISTRY_NAME}
#
# SchemaName is intentionally NOT used as a CloudWatch dimension.  Per-schema
# detail (SchemaVersion, EventLastSeenDays) is emitted to Prometheus/Pushgateway
# only, where label cardinality is cheap.  Adding SchemaName to CloudWatch would
# multiply the number of custom metric streams by the schema count, increasing
# CloudWatch costs and complicating alarm management.

set -uo pipefail

REGISTRY_NAME="${REGISTRY_NAME:-unknown}"
AWS_REGION="${AWS_REGION:-ap-south-1}"
ENVIRONMENT="${ENVIRONMENT:-staging}"
METRICS_DIR="${RUNNER_TEMP:-/tmp}"
NAMESPACE="${METRICS_NAMESPACE:-BCBP/SchemaRegistry}"
PUSHGATEWAY_URL="${PUSHGATEWAY_URL:-}"
ORPHAN_ALERT_THRESHOLD="${ORPHAN_ALERT_THRESHOLD:-5}"
REGISTRATIONS_SPIKE_THRESHOLD="${REGISTRATIONS_SPIKE_THRESHOLD:-10}"
UNUSED_EVENTS_ALERT_THRESHOLD="${UNUSED_EVENTS_ALERT_THRESHOLD:-1}"
SCHEMA_VERSIONS_ALERT_THRESHOLD="${SCHEMA_VERSIONS_ALERT_THRESHOLD:-10}"
ALARM_SNS_ARN="${ALARM_SNS_ARN:-}"
JOB_STATUS="${JOB_STATUS:-unknown}"
JOB_SUCCEEDED=0
[ "${JOB_STATUS}" = "success" ] && JOB_SUCCEEDED=1

# ── Read aggregate metric files ───────────────────────────────────────────────

_read() {
  local file="${METRICS_DIR}/${1}" field="$2"
  [ -f "$file" ] && jq -r ".${field} // 0" "$file" 2>/dev/null || echo 0
}

BREAKING_COUNT=$(_read schema-diff-metrics.json     breaking_count)
ORPHAN_COUNT=$(  _read schema-orphan-metrics.json   orphan_count)
CREATED=$(       _read schema-register-metrics.json created)
NEW_VERSIONS=$(  _read schema-register-metrics.json new_versions)
UNCHANGED=$(     _read schema-register-metrics.json unchanged)
REGISTRATIONS_TOTAL=$((CREATED + NEW_VERSIONS + UNCHANGED))
USAGE_UNUSED=$(     _read schema-usage-metrics.json     unused_count)
USAGE_COLD=$(       _read schema-usage-metrics.json     cold_count)
USAGE_UNCERTAIN=$(  _read schema-usage-metrics.json     uncertain_count)
MAX_IMPACT_SCORE=$( _read schema-changelog-metrics.json max_impact_score)

# Determine CloudWatch availability for this run.  "unavailable" means the CW
# client or all queries failed — no data ≠ no usage.  Threshold checks and the
# UnusedEvents-High alarm are suppressed when unavailable to prevent false signals.
_USAGE_FILE="${METRICS_DIR}/schema-usage-metrics.json"
if [ -f "${_USAGE_FILE}" ]; then
  USAGE_STATUS=$(jq -r '.usage_status // "ok"' "${_USAGE_FILE}" 2>/dev/null || echo "ok")
else
  USAGE_STATUS="absent"
fi
USAGE_AVAILABLE=1
[ "${USAGE_STATUS}" = "unavailable" ] && USAGE_AVAILABLE=0
unset _USAGE_FILE

# Compute max schema version number across all registered schemas.
# A high version number on a single schema indicates version accumulation —
# the team keeps adding Glue versions instead of creating a clean .v2.
# Absent (0) when schema-versions.json does not exist (pr-check job).
MAX_SCHEMA_VER=0
MAX_SCHEMA_VER_NAME=""
if [ -f "${METRICS_DIR}/schema-versions.json" ]; then
  while IFS='|' read -r _name _ver; do
    if [ "${_ver:-0}" -gt "$MAX_SCHEMA_VER" ] 2>/dev/null; then
      MAX_SCHEMA_VER=$_ver
      MAX_SCHEMA_VER_NAME=$_name
    fi
  done < <(jq -r '.schemas[] | "\(.name)|\(.version)"' \
    "${METRICS_DIR}/schema-versions.json" 2>/dev/null)
fi

# ── Per-schema data ───────────────────────────────────────────────────────────
# Read from schema-versions.json written by register-glue-schemas.sh.
# Absent when register step did not run (pr-check job) — silently skipped.
SCHEMA_VERSIONS_FILE="${METRICS_DIR}/schema-versions.json"

# ── Prometheus text exposition format ─────────────────────────────────────────
# Written to stdout — parseable by Prometheus Pushgateway, mtail, promtail with
# metric-extraction rules, or any log-based Prometheus scraper.

LABELS="environment=\"${ENVIRONMENT}\",registry=\"${REGISTRY_NAME}\""

STATUS_LABELS="${LABELS},job_status=\"${JOB_STATUS}\""

cat <<PROM
# HELP glue_schema_registry_job_succeeded 1 if the workflow job succeeded, 0 for failure or cancellation
# TYPE glue_schema_registry_job_succeeded gauge
glue_schema_registry_job_succeeded{${STATUS_LABELS}} ${JOB_SUCCEEDED}
# HELP glue_schema_registry_breaking_changes_blocked Breaking schema changes blocked by CI diff (requires versioning)
# TYPE glue_schema_registry_breaking_changes_blocked gauge
glue_schema_registry_breaking_changes_blocked{${STATUS_LABELS}} ${BREAKING_COUNT}
# HELP glue_schema_registry_orphaned_schemas Schemas in Glue registry with no corresponding repo file
# TYPE glue_schema_registry_orphaned_schemas gauge
glue_schema_registry_orphaned_schemas{${STATUS_LABELS}} ${ORPHAN_COUNT}
# HELP glue_schema_registry_registrations_total Total schemas processed (created + new versions + unchanged) in this run
# TYPE glue_schema_registry_registrations_total gauge
glue_schema_registry_registrations_total{${STATUS_LABELS}} ${REGISTRATIONS_TOTAL}
# HELP glue_schema_registry_schemas_registered Schema registration operations by result label
# TYPE glue_schema_registry_schemas_registered gauge
glue_schema_registry_schemas_registered{${STATUS_LABELS},result="created"}     ${CREATED}
glue_schema_registry_schemas_registered{${STATUS_LABELS},result="new_version"} ${NEW_VERSIONS}
glue_schema_registry_schemas_registered{${STATUS_LABELS},result="unchanged"}   ${UNCHANGED}
# HELP glue_schema_event_unused_count Events with no publish activity in the usage lookback window (NEVER_SEEN)
# TYPE glue_schema_event_unused_count gauge
glue_schema_event_unused_count{${STATUS_LABELS}} ${USAGE_UNUSED}
# HELP glue_schema_event_cold_count Events published but not seen recently (COLD)
# TYPE glue_schema_event_cold_count gauge
glue_schema_event_cold_count{${STATUS_LABELS}} ${USAGE_COLD}
# HELP glue_schema_event_uncertain_count Events with NEVER_SEEN_UNCERTAIN status (metric series absent from CloudWatch catalogue — ambiguous)
# TYPE glue_schema_event_uncertain_count gauge
glue_schema_event_uncertain_count{${STATUS_LABELS}} ${USAGE_UNCERTAIN}
# HELP glue_schema_max_impact_score Highest consumer impact score in this run (0=no change 1=additive 2=behavioral 3=breaking)
# TYPE glue_schema_max_impact_score gauge
glue_schema_max_impact_score{${STATUS_LABELS}} ${MAX_IMPACT_SCORE}
# HELP glue_schema_event_usage_available 1 if CloudWatch usage data was reachable this run (ok or partial), 0 if unavailable
# TYPE glue_schema_event_usage_available gauge
glue_schema_event_usage_available{${STATUS_LABELS},usage_status="${USAGE_STATUS}"} ${USAGE_AVAILABLE}
# HELP glue_schema_max_version_number Highest Glue version number across all schemas this run (version accumulation signal)
# TYPE glue_schema_max_version_number gauge
glue_schema_max_version_number{${STATUS_LABELS},schema="${MAX_SCHEMA_VER_NAME}"} ${MAX_SCHEMA_VER}
PROM

# Per-schema version gauge — emitted only when schema-versions.json exists.
# Value is the current version NUMBER (not 0/1), so a Prometheus graph of this
# metric over time directly visualises schema churn for each event type.
if [ -f "${SCHEMA_VERSIONS_FILE}" ]; then
  echo "# HELP glue_schema_version Current Glue version number per schema (increases with each new version registered)"
  echo "# TYPE glue_schema_version gauge"
  # jq outputs one "name status version" triple per line; read into the while loop.
  jq -r '.schemas[] | "\(.name)|\(.status)|\(.version)"' "${SCHEMA_VERSIONS_FILE}" 2>/dev/null | \
  while IFS='|' read -r _schema _status _ver; do
    _status_label=$(printf '%s' "$_status" | tr '[:upper:] ' '[:lower:]_')
    printf 'glue_schema_version{%s,schema="%s",status="%s"} %s\n' \
      "${LABELS}" "$_schema" "$_status_label" "$_ver"
  done
fi

# Per-schema last-seen-days gauge — emitted only when schema-usage-metrics.json exists.
# Absent for events classified as NEVER_SEEN or UNKNOWN (no meaningful last-seen date).
SCHEMA_USAGE_FILE="${METRICS_DIR}/schema-usage-metrics.json"
if [ -f "${SCHEMA_USAGE_FILE}" ]; then
  echo "# HELP glue_schema_event_last_seen_days Days since the event was last published (absent for NEVER_SEEN or UNKNOWN events)"
  echo "# TYPE glue_schema_event_last_seen_days gauge"
  jq -r '.events[] | select(.last_seen_days_ago != null) | "\(.name)|\(.last_seen_days_ago)|\(.status)"' \
    "${SCHEMA_USAGE_FILE}" 2>/dev/null | \
  while IFS='|' read -r _schema _days _status; do
    _status_label=$(printf '%s' "$_status" | tr '[:upper:] ' '[:lower:]_')
    printf 'glue_schema_event_last_seen_days{%s,schema="%s",usage_status="%s"} %s\n' \
      "${LABELS}" "$_schema" "$_status_label" "$_days"
  done
fi

# ── Structured log line ───────────────────────────────────────────────────────
# One line, key=value pairs — compatible with log aggregators (Datadog, Loki, etc.).
printf 'schema_registry_metrics: env=%s registry=%s job_status=%s breaking_blocked=%s orphaned=%s registrations_total=%s created=%s new_versions=%s unchanged=%s unused_events=%s cold_events=%s uncertain_events=%s max_impact_score=%s usage_status=%s max_schema_version=%s\n' \
  "${ENVIRONMENT}" "${REGISTRY_NAME}" "${JOB_STATUS}" \
  "${BREAKING_COUNT}" "${ORPHAN_COUNT}" "${REGISTRATIONS_TOTAL}" \
  "${CREATED}" "${NEW_VERSIONS}" "${UNCHANGED}" \
  "${USAGE_UNUSED}" "${USAGE_COLD}" "${USAGE_UNCERTAIN}" "${MAX_IMPACT_SCORE}" "${USAGE_STATUS}" \
  "${MAX_SCHEMA_VER}"

# ── CloudWatch ────────────────────────────────────────────────────────────────
# Each metric is a separate put-metric-data call. Never blocks the pipeline.

DIMS="Name=Environment,Value=${ENVIRONMENT} Name=RegistryName,Value=${REGISTRY_NAME}"

_cw() {
  local name="$1" value="$2" extra_dims="${3:-}"
  local dims="${DIMS}${extra_dims:+ ${extra_dims}}"
  local label="${4:-${name}}"
  if aws cloudwatch put-metric-data \
       --namespace "${NAMESPACE}" \
       --metric-name "$name" \
       --value "$value" \
       --unit Count \
       --dimensions ${dims} \
       --region "${AWS_REGION}" 2>/dev/null; then
    printf '  ✔  CloudWatch %-40s = %s\n' "${label}" "${value}"
  else
    printf '  ⚠  CloudWatch %-40s   emit failed (non-fatal)\n' "${label}" >&2
  fi
}

echo ""
echo "── CloudWatch (${NAMESPACE}) ──────────────────────────────────────────────────"
_cw "JobSucceeded"             "${JOB_SUCCEEDED}"
_cw "BreakingChangesBlocked"   "${BREAKING_COUNT}"
_cw "OrphanedSchemas"          "${ORPHAN_COUNT}"
_cw "RegistrationsTotal"       "${REGISTRATIONS_TOTAL}"
_cw "SchemasCreated"           "${CREATED}"
_cw "SchemaVersionsRegistered" "${NEW_VERSIONS}"
_cw "SchemasUnchanged"         "${UNCHANGED}"
_cw "EventUsageUnused"         "${USAGE_UNUSED}"
_cw "EventUsageCold"           "${USAGE_COLD}"
_cw "EventUsageUncertain"      "${USAGE_UNCERTAIN}"
_cw "MaxImpactScore"           "${MAX_IMPACT_SCORE}"
_cw "EventUsageAvailable"      "${USAGE_AVAILABLE}"
_cw "MaxSchemaVersionNumber"   "${MAX_SCHEMA_VER}"
# Per-schema SchemaVersion and EventLastSeenDays are NOT emitted to CloudWatch:
# SchemaName as a dimension creates high-cardinality metric streams (one per event
# type) that inflate CloudWatch costs and complicate alarm management.  That detail
# is available in Prometheus (stdout / Pushgateway) where label cardinality is free.

# ── Threshold checks → GitHub Actions annotations ─────────────────────────────
# Annotations appear inline in the PR / workflow run summary without opening full logs.
# breaking_count > 0 is already surfaced as an exit-1 failure in the diff step; the
# annotation here provides a count line in the always-running emit step for visibility.
echo ""
echo "── Threshold checks ──────────────────────────────────────────────────────────"
if [ "${BREAKING_COUNT}" -gt 0 ] 2>/dev/null; then
  printf '::warning title=Breaking Schema Change::%d breaking change(s) in %s/%s — the diff step blocked registration. Apply a versioned event type (e.g. user.updated.v2) to proceed.\n' \
    "${BREAKING_COUNT}" "${REGISTRY_NAME}" "${ENVIRONMENT}"
  printf '  ⚠  breaking_count=%s (registration blocked by diff step)\n' "${BREAKING_COUNT}"
fi
if [ "${ORPHAN_COUNT}" -gt "${ORPHAN_ALERT_THRESHOLD}" ] 2>/dev/null; then
  printf '::warning title=Schema Orphan Threshold::%d orphaned schemas exceed threshold %d in %s/%s. Review the detect-orphaned step output and retire schemas consumers have fully migrated away from.\n' \
    "${ORPHAN_COUNT}" "${ORPHAN_ALERT_THRESHOLD}" "${REGISTRY_NAME}" "${ENVIRONMENT}"
  printf '  ⚠  orphan_count=%s exceeds threshold %s\n' "${ORPHAN_COUNT}" "${ORPHAN_ALERT_THRESHOLD}"
fi
if [ "${REGISTRATIONS_TOTAL}" -gt "${REGISTRATIONS_SPIKE_THRESHOLD}" ] 2>/dev/null; then
  printf '::warning title=Registration Spike::%d schemas processed in one run exceed threshold %d in %s/%s. Verify this volume of changes is intentional — unexpected spikes may indicate a bulk import or schema reset.\n' \
    "${REGISTRATIONS_TOTAL}" "${REGISTRATIONS_SPIKE_THRESHOLD}" "${REGISTRY_NAME}" "${ENVIRONMENT}"
  printf '  ⚠  registrations_total=%s exceeds spike threshold %s\n' "${REGISTRATIONS_TOTAL}" "${REGISTRATIONS_SPIKE_THRESHOLD}"
fi
if [ "${USAGE_STATUS}" = "unavailable" ]; then
  printf '::notice title=Event Usage Unavailable::CloudWatch usage data was unreachable for %s/%s — unused_events count is not reliable. Bridge enforcement was skipped for this run.\n' \
    "${REGISTRY_NAME}" "${ENVIRONMENT}"
  printf '  ·  event_usage_status=unavailable — unused_events threshold check suppressed\n'
elif [ "${USAGE_UNUSED}" -gt "${UNUSED_EVENTS_ALERT_THRESHOLD}" ] 2>/dev/null; then
  printf '::warning title=Unused Events::%d event(s) with no publish activity in %s/%s exceed threshold %d. Review the "Assess event usage" step and consider deprecating unused events.\n' \
    "${USAGE_UNUSED}" "${REGISTRY_NAME}" "${ENVIRONMENT}" "${UNUSED_EVENTS_ALERT_THRESHOLD}"
  printf '  ⚠  unused_events=%s exceeds threshold %s\n' "${USAGE_UNUSED}" "${UNUSED_EVENTS_ALERT_THRESHOLD}"
elif [ "${USAGE_UNUSED}" -gt 0 ] 2>/dev/null; then
  printf '::notice title=Unused Events::%d event(s) with no publish activity in %s/%s. Run check-event-usage to review — consider deprecating events that are no longer needed.\n' \
    "${USAGE_UNUSED}" "${REGISTRY_NAME}" "${ENVIRONMENT}"
  printf '  ·  unused_events=%s (within threshold %s)\n' "${USAGE_UNUSED}" "${UNUSED_EVENTS_ALERT_THRESHOLD}"
fi
if [ "${MAX_SCHEMA_VER}" -gt "${SCHEMA_VERSIONS_ALERT_THRESHOLD}" ] 2>/dev/null; then
  printf '::warning title=Schema Version Accumulation::%s has reached Glue version %d in %s/%s (threshold: %d). High version counts indicate repeated in-place evolution. Consider creating %s.v2 as a clean-slate replacement to reset the version counter and signal a deliberate API revision.\n' \
    "${MAX_SCHEMA_VER_NAME}" "${MAX_SCHEMA_VER}" "${REGISTRY_NAME}" "${ENVIRONMENT}" \
    "${SCHEMA_VERSIONS_ALERT_THRESHOLD}" "${MAX_SCHEMA_VER_NAME}"
  printf '  ⚠  max_schema_version=%s (%s) exceeds threshold %s\n' \
    "${MAX_SCHEMA_VER}" "${MAX_SCHEMA_VER_NAME}" "${SCHEMA_VERSIONS_ALERT_THRESHOLD}"
elif [ "${MAX_SCHEMA_VER}" -gt 0 ] 2>/dev/null; then
  printf '  ✓  max_schema_version=%s (%s) within threshold %s\n' \
    "${MAX_SCHEMA_VER}" "${MAX_SCHEMA_VER_NAME}" "${SCHEMA_VERSIONS_ALERT_THRESHOLD}"
fi
if [ "${MAX_IMPACT_SCORE}" -ge 2 ] 2>/dev/null; then
  if [ "${MAX_IMPACT_SCORE}" -ge 3 ]; then
    printf '::warning title=Breaking Schema Change::Impact score %s (breaking) in %s/%s — this run had breaking changes blocked by CI diff step. Review diff output.\n' \
      "${MAX_IMPACT_SCORE}" "${REGISTRY_NAME}" "${ENVIRONMENT}"
    printf '  ⚠  max_impact_score=%s (breaking)\n' "${MAX_IMPACT_SCORE}"
  else
    printf '::notice title=Behavioral Schema Change::Impact score %s (behavioral) in %s/%s — consumers may need deserialization or enum-handling updates. Review changelog entry.\n' \
      "${MAX_IMPACT_SCORE}" "${REGISTRY_NAME}" "${ENVIRONMENT}"
    printf '  ·  max_impact_score=%s (behavioral — consumer code review recommended)\n' "${MAX_IMPACT_SCORE}"
  fi
else
  printf '  ✓  max_impact_score=%s (%s)\n' "${MAX_IMPACT_SCORE}" "${MAX_IMPACT_SCORE:+$([ "${MAX_IMPACT_SCORE}" -eq 1 ] 2>/dev/null && echo additive || echo no-change)}"
fi
if [ "${BREAKING_COUNT}" -le 0 ] && [ "${ORPHAN_COUNT}" -le "${ORPHAN_ALERT_THRESHOLD}" ] && [ "${REGISTRATIONS_TOTAL}" -le "${REGISTRATIONS_SPIKE_THRESHOLD}" ] && [ "${USAGE_UNUSED}" -le "${UNUSED_EVENTS_ALERT_THRESHOLD}" ] 2>/dev/null; then
  printf '  ✓  all thresholds within bounds  (orphans=%s ≤ %s, registrations=%s ≤ %s, unused_events=%s ≤ %s)\n' \
    "${ORPHAN_COUNT}" "${ORPHAN_ALERT_THRESHOLD}" "${REGISTRATIONS_TOTAL}" "${REGISTRATIONS_SPIKE_THRESHOLD}" \
    "${USAGE_UNUSED}" "${UNUSED_EVENTS_ALERT_THRESHOLD}"
fi

# ── CloudWatch alarms (opt-in via ALARM_SNS_ARN) ──────────────────────────────
# Creates / updates three alarms idempotently on every run (put-metric-alarm is upsert).
# All use Maximum statistic over 5-minute periods: any single run that exceeds the
# threshold triggers the alarm immediately without waiting for aggregation.
# Requires cloudwatch:PutMetricAlarm in addition to cloudwatch:PutMetricData.
# Set ALARM_SNS_ARN to an SNS topic ARN to enable; leave unset to skip entirely.
if [ -n "${ALARM_SNS_ARN}" ]; then
  echo ""
  echo "── CloudWatch alarms ─────────────────────────────────────────────────────────"

  _alarm() {
    local name="$1" metric="$2" threshold="$3" desc="$4"
    local alarm_name="${REGISTRY_NAME}-${ENVIRONMENT}-${name}"
    if aws cloudwatch put-metric-alarm \
         --alarm-name "${alarm_name}" \
         --alarm-description "${desc}" \
         --metric-name "${metric}" \
         --namespace "${NAMESPACE}" \
         --statistic Maximum \
         --period 300 \
         --evaluation-periods 1 \
         --threshold "${threshold}" \
         --comparison-operator GreaterThanThreshold \
         --dimensions ${DIMS} \
         --treat-missing-data notBreaching \
         --alarm-actions "${ALARM_SNS_ARN}" \
         --ok-actions "${ALARM_SNS_ARN}" \
         --region "${AWS_REGION}" 2>/dev/null; then
      printf '  ✔  alarm  %-52s threshold > %s\n' "${alarm_name}" "${threshold}"
    else
      printf '  ⚠  alarm  %-52s upsert failed (non-fatal)\n' "${alarm_name}" >&2
    fi
  }

  _alarm "BreakingChangesBlocked" "BreakingChangesBlocked" 0 \
    "Breaking schema change blocked in ${REGISTRY_NAME}/${ENVIRONMENT}. A developer attempted an incompatible change — versioning required."
  _alarm "OrphanedSchemas-High"   "OrphanedSchemas"         "${ORPHAN_ALERT_THRESHOLD}" \
    "Orphaned schema count in ${REGISTRY_NAME}/${ENVIRONMENT} exceeds ${ORPHAN_ALERT_THRESHOLD}. Schemas in Glue with no repo file should be reviewed and retired."
  _alarm "RegistrationsSpike"     "RegistrationsTotal"      "${REGISTRATIONS_SPIKE_THRESHOLD}" \
    "Registration spike in ${REGISTRY_NAME}/${ENVIRONMENT}: more than ${REGISTRATIONS_SPIKE_THRESHOLD} schemas processed in one run. Verify bulk changes are intentional."
  # UnusedEvents-High: only when usage data was reachable (skip on unavailable to avoid false alarms).
  if [ -f "${SCHEMA_USAGE_FILE}" ] && [ "${USAGE_STATUS}" != "unavailable" ]; then
    _alarm "UnusedEvents-High" "EventUsageUnused" "${UNUSED_EVENTS_ALERT_THRESHOLD}" \
      "Unused event count in ${REGISTRY_NAME}/${ENVIRONMENT} exceeds ${UNUSED_EVENTS_ALERT_THRESHOLD}. Events with no publish activity should be reviewed for deprecation."
  fi
  _alarm "SchemaVersionAccumulation" "MaxSchemaVersionNumber" "${SCHEMA_VERSIONS_ALERT_THRESHOLD}" \
    "A schema in ${REGISTRY_NAME}/${ENVIRONMENT} has exceeded version ${SCHEMA_VERSIONS_ALERT_THRESHOLD}. High Glue version counts indicate repeated in-place evolution — consider introducing a .v2 event type."
fi

# ── Prometheus Pushgateway (optional) ─────────────────────────────────────────
# Set PUSHGATEWAY_URL secret to enable. Skipped silently when unset.
# Example: http://prometheus-pushgateway.monitoring.svc:9091

if [ -n "${PUSHGATEWAY_URL}" ]; then
  echo ""
  echo "── Prometheus Pushgateway ────────────────────────────────────────────────────"
  JOB="schema_registry_${ENVIRONMENT}"
  INSTANCE="${REGISTRY_NAME}"

  # Build Prometheus text body — aggregate metrics first, then per-schema if available.
  PROM_BODY="glue_schema_registry_job_succeeded{${STATUS_LABELS}} ${JOB_SUCCEEDED}
glue_schema_registry_breaking_changes_blocked{${STATUS_LABELS}} ${BREAKING_COUNT}
glue_schema_registry_orphaned_schemas{${STATUS_LABELS}} ${ORPHAN_COUNT}
glue_schema_registry_registrations_total{${STATUS_LABELS}} ${REGISTRATIONS_TOTAL}
glue_schema_registry_schemas_registered{${STATUS_LABELS},result=\"created\"} ${CREATED}
glue_schema_registry_schemas_registered{${STATUS_LABELS},result=\"new_version\"} ${NEW_VERSIONS}
glue_schema_registry_schemas_registered{${STATUS_LABELS},result=\"unchanged\"} ${UNCHANGED}
glue_schema_event_unused_count{${STATUS_LABELS}} ${USAGE_UNUSED}
glue_schema_event_cold_count{${STATUS_LABELS}} ${USAGE_COLD}
glue_schema_event_uncertain_count{${STATUS_LABELS}} ${USAGE_UNCERTAIN}
glue_schema_max_impact_score{${STATUS_LABELS}} ${MAX_IMPACT_SCORE}
glue_schema_event_usage_available{${STATUS_LABELS},usage_status=\"${USAGE_STATUS}\"} ${USAGE_AVAILABLE}
glue_schema_max_version_number{${STATUS_LABELS},schema=\"${MAX_SCHEMA_VER_NAME}\"} ${MAX_SCHEMA_VER}"

  if [ -f "${SCHEMA_VERSIONS_FILE}" ]; then
    while IFS='|' read -r _schema _status _ver; do
      _status_label=$(printf '%s' "$_status" | tr '[:upper:] ' '[:lower:]_')
      PROM_BODY="${PROM_BODY}
glue_schema_version{${LABELS},schema=\"${_schema}\",status=\"${_status_label}\"} ${_ver}"
    done < <(jq -r '.schemas[] | "\(.name)|\(.status)|\(.version)"' "${SCHEMA_VERSIONS_FILE}" 2>/dev/null)
  fi

  if [ -f "${SCHEMA_USAGE_FILE}" ]; then
    while IFS='|' read -r _schema _days _status; do
      _status_label=$(printf '%s' "$_status" | tr '[:upper:] ' '[:lower:]_')
      PROM_BODY="${PROM_BODY}
glue_schema_event_last_seen_days{${LABELS},schema=\"${_schema}\",usage_status=\"${_status_label}\"} ${_days}"
    done < <(jq -r '.events[] | select(.last_seen_days_ago != null) | "\(.name)|\(.last_seen_days_ago)|\(.status)"' \
              "${SCHEMA_USAGE_FILE}" 2>/dev/null)
  fi

  if printf '%s\n' "${PROM_BODY}" | \
       curl -sf --data-binary @- \
         "${PUSHGATEWAY_URL}/metrics/job/${JOB}/instance/${INSTANCE}" 2>/dev/null; then
    echo "  ✔  pushed to ${PUSHGATEWAY_URL}/metrics/job/${JOB}/instance/${INSTANCE}"
  else
    echo "  ⚠  Pushgateway push failed (non-fatal)" >&2
  fi
fi

exit 0
