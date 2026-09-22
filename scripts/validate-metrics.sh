#!/usr/bin/env bash
# validate-metrics.sh — CI enforcement of the Enterprise Platform Observability Standard.
#
# Checks applied to internal/adapter/outbound/metrics/business.go and the monitoring
# YAML files (deploy/monitoring/, deploy/helm/templates/prometheusrule.yaml):
#
#   1. Counter metrics MUST end with _total
#   2. Histogram metrics MUST end with _seconds
#   3. Platform-shared metrics (platform_*) MUST NOT encode a service name in
#      the metric name — differentiate via the `domain`, `service`, `environment`
#      const labels only. Approved Tier 1 names are listed in PLATFORM_APPROVED.
#   4. Platform-shared metrics MUST carry a `domain` const label (centrally
#      injected via platformLabels() — this check ensures it stays wired).
#   5. Domain-shared IAM metrics (iam_*) MUST NOT encode a service name
#      EXCEPT for Tier 3 service-specific metrics (iam_user_profile_*)
#   6. No banned high-cardinality label names in metric registrations
#   7. No legacy unprefixed metric names (iam_users_*, iam_signatures_*, etc.)
#      that violate the Tier 3 iam_user_profile_* naming standard
#   8. Alert expressions in YAML must use the current metric names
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

# ── 3. Platform-shared metric names: no service encoding + approved-list check ─
# platform_* metrics must not contain service identifiers in the metric name.
if grep -E '"platform_[a-z_]*(user_profile|iam_user_profile|user_profile_iam)[a-z_]*"' "$METRICS_FILE"; then
  err "platform_* metric encodes a service name — use labels for differentiation"
fi

# Approved Tier 1 platform_* names for this service (registry-ratified or
# registry-proposed; expand this list only after observability governance
# approval — see CONTRIBUTING.md Observability section).
PLATFORM_APPROVED=(
  '"platform_messages_received_total"'
  '"platform_messages_processed_total"'
  '"platform_messages_failed_total"'
  '"platform_duplicate_messages_total"'
)
# Extract every platform_* Name: value actually used in the metrics file and
# verify each one appears in PLATFORM_APPROVED.
while IFS= read -r name; do
  found=false
  for approved in "${PLATFORM_APPROVED[@]}"; do
    if [ "\"$name\"" = "$approved" ]; then
      found=true; break
    fi
  done
  if ! $found; then
    err "platform_* metric \"$name\" is not in the approved registry list — submit for governance approval before adoption"
  fi
done < <(awk '
  /prometheus\.NewCounter(Vec)?[^{]*\{/ { in_block=1 }
  /prometheus\.NewHistogram(Vec)?[^{]*\{/ { in_block=1 }
  /prometheus\.NewGauge[^{]*\{/ { in_block=1 }
  in_block && /Name:/ {
    match($0, /"platform_[^"]+"/);
    if (RLENGTH > 0) {
      print substr($0, RSTART+1, RLENGTH-2)
    }
    in_block=0
  }
  /^\}/ { in_block=0 }
' "$METRICS_FILE")

# ── 4. platform_* metrics must carry a `domain` const label ───────────────────
# platformLabels() is the central injector; verify the function and the
# "domain" key are still present so a refactor does not silently drop it.
if ! grep -q 'platformLabels' "$METRICS_FILE"; then
  err "platformLabels() function not found in $METRICS_FILE — platform_* metrics require a centrally-injected 'domain' label"
fi
if ! grep -q '"domain"' "$METRICS_FILE"; then
  err "\"domain\" label not found in $METRICS_FILE — required for Tier 1 platform_* metrics ({domain, service, environment})"
fi

# ── 5. Legacy unprefixed Tier 3 metric names ──────────────────────────────────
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

# ── 6. High-cardinality label names ───────────────────────────────────────────
BANNED_LABELS=("user_id" "email" "tenant_id" "request_id" "event_id" "session_id")
for label in "${BANNED_LABELS[@]}"; do
  if grep -E "\"$label\"" "$METRICS_FILE" | grep -qE '\[\]string\{|WithLabelValues'; then
    err "High-cardinality label \"$label\" found in metric registration (prohibited by observability standard)"
  fi
done

# ── 7. Required labels present ────────────────────────────────────────────────
# environment label must be present in gincommonLabels (centrally injected).
if ! grep -q '"environment"' "$METRICS_FILE"; then
  err "\"environment\" const label not found in $METRICS_FILE — required for Tier 2/3 metrics"
fi

# ── 8. Monitoring YAML: legacy metric names in alert expressions ───────────────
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
