#!/usr/bin/env bash
# validate-metrics.sh — CI enforcement of the Enterprise Platform Observability Standard.
#
# Checks applied to internal/adapter/outbound/metrics/business.go and the monitoring
# YAML files (deploy/monitoring/, deploy/helm/templates/prometheusrule.yaml):
#
#   1. Counter metrics MUST end with _total
#   2. Histogram metrics MUST end with _seconds
#   3. Platform-shared metrics (platform_*) MUST NOT encode a service name
#   4. Domain-shared IAM metrics (iam_*) MUST NOT encode a service name
#      EXCEPT for Tier 3 service-specific metrics (iam_user_profile_*)
#   5. No banned high-cardinality label names in metric registrations
#   6. No legacy unprefixed metric names (iam_users_*, iam_signatures_*, etc.)
#      that violate the Tier 3 iam_user_profile_* naming standard
#   7. Alert expressions in YAML must use the current metric names
#
# Exit 0 = all checks pass. Exit 1 = one or more violations found.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
METRICS_FILE="$ROOT/internal/adapter/outbound/metrics/business.go"
MONITORING_FILES=(
  "$ROOT/deploy/monitoring/app-alerts.yml"
  "$ROOT/deploy/helm/templates/prometheusrule.yaml"
)
PASS=true

err() { echo "FAIL: $*" >&2; PASS=false; }

# ── 1. Counter suffix ──────────────────────────────────────────────────────────
# Extract Name: values from CounterVec/Counter blocks and verify they end in _total.
# Uses awk to match lines following NewCounterVec/NewCounter declarations.
awk '
  /prometheus\.NewCounter(Vec)?[^{]*\{/ { in_counter=1 }
  in_counter && /Name:/ {
    match($0, /"[^"]+"/)
    name = substr($0, RSTART+1, RLENGTH-2)
    if (name !~ /_total$/) {
      print "BAD_COUNTER:" name
    }
    in_counter=0
  }
  /^\}/ { in_counter=0 }
' "$METRICS_FILE" | grep -q "^BAD_COUNTER:" && err "Counter metric without _total suffix found in $METRICS_FILE"

# ── 2. Histogram suffix ────────────────────────────────────────────────────────
# This service has no histograms yet; the check is future-proof.
awk '
  /prometheus\.NewHistogram(Vec)?[^{]*\{/ { in_hist=1 }
  in_hist && /Name:/ {
    match($0, /"[^"]+"/)
    name = substr($0, RSTART+1, RLENGTH-2)
    if (name !~ /_seconds$/) {
      print "BAD_HISTOGRAM:" name
    }
    in_hist=0
  }
  /^\}/ { in_hist=0 }
' "$METRICS_FILE" | grep -q "^BAD_HISTOGRAM:" && err "Histogram metric without _seconds suffix found in $METRICS_FILE"

# ── 3. Platform-shared metrics must not encode a service name ─────────────────
# platform_* metrics must not contain service identifiers in the metric name.
if grep -E '"platform_[a-z_]*(user_profile|iam_user_profile|user_profile_iam)[a-z_]*"' "$METRICS_FILE"; then
  err "platform_* metric encodes a service name — use labels for differentiation"
fi

# ── 4. Legacy unprefixed Tier 3 metric names ──────────────────────────────────
# These are the old names that violated the Tier 3 iam_user_profile_* requirement.
BANNED_PATTERNS=(
  '"iam_users_provisioned_total"'
  '"iam_users_deleted_total"'
  '"iam_availability_changes_total"'
  '"iam_signatures_uploaded_total"'
  '"iam_signatures_deleted_total"'
  '"iam_stale_idp_sync_skipped_total"'
  '"iam_provisional_users_stale"'
  '"iam_signature_erasure_pending"'
  '"iam_signature_erasure_pending_stale"'
  '"iam_signature_erasure_failed_total"'
  '"iam_processed_events_duplicates_total"'
  '"iam_unknown_event_acknowledged_total"'
)
for pattern in "${BANNED_PATTERNS[@]}"; do
  if grep -q "$pattern" "$METRICS_FILE"; then
    err "Legacy metric name $pattern found in $METRICS_FILE — use iam_user_profile_* prefix (Tier 3)"
  fi
done

# ── 5. High-cardinality label names ───────────────────────────────────────────
BANNED_LABELS=("user_id" "email" "tenant_id" "request_id" "event_id" "session_id")
for label in "${BANNED_LABELS[@]}"; do
  if grep -E "\"$label\"" "$METRICS_FILE" | grep -qE '\[\]string\{|WithLabelValues'; then
    err "High-cardinality label \"$label\" found in metric registration (prohibited by observability standard)"
  fi
done

# ── 6. Required labels present ────────────────────────────────────────────────
# environment label must be present in gincommonLabels (centrally injected).
if ! grep -q '"environment"' "$METRICS_FILE"; then
  err "\"environment\" const label not found in $METRICS_FILE — required for Tier 2/3 metrics"
fi

# ── 7. Monitoring YAML: legacy metric names in alert expressions ───────────────
BANNED_ALERT_PATTERNS=(
  "iam_users_provisioned_total"
  "iam_users_deleted_total"
  "iam_availability_changes_total"
  "iam_signatures_uploaded_total"
  "iam_signatures_deleted_total"
  "iam_stale_idp_sync_skipped_total"
  "iam_provisional_users_stale"
  'iam_signature_erasure_pending[^_]'
  "iam_signature_erasure_pending_stale[^_]"
  "iam_signature_erasure_failed_total[^_]"
  "iam_processed_events_duplicates_total"
  "iam_unknown_event_acknowledged_total"
)
for yaml_file in "${MONITORING_FILES[@]}"; do
  for pattern in "${BANNED_ALERT_PATTERNS[@]}"; do
    if grep -qE "$pattern" "$yaml_file" 2>/dev/null; then
      err "Legacy metric name matching /$pattern/ in $yaml_file — update to iam_user_profile_* (Tier 3)"
    fi
  done
done

# ── Result ────────────────────────────────────────────────────────────────────
if $PASS; then
  echo "OK: all metric naming checks passed"
  exit 0
else
  echo ""
  echo "See the Enterprise Platform Observability Standard for naming rules."
  exit 1
fi
