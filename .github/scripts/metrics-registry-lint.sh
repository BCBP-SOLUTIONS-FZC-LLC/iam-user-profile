#!/usr/bin/env bash
# Enforces the Enterprise Platform Observability Standard's governance rules
# 11/12 ("services SHALL NOT invent new platform_*/domain-shared metrics
# unilaterally"; "require observability governance approval before
# adoption"): a Proposed Tier 1 candidate that this service also records
# under a Tier 3 predecessor must never be the live query target of a
# Prometheus alert, recording rule or SLO expression in this repo — the
# Tier 3 predecessor is the alerting source until the registry ratifies the
# Tier 1 name. Mentioning a Proposed name in a comment is fine; using it in
# an expression is not.
#
# The pairs are listed below (docs/observability/README.md, "Proposed Tier 1
# candidates and their Tier 3 predecessors"). When the registry ratifies one,
# drop it here and migrate alerts/recording rules together.
set -euo pipefail

cd "$(dirname "$0")/../.."

# proposed Tier 1 name => authoritative Tier 3 predecessor
PROPOSED_WITH_PREDECESSOR=(
  "platform_duplicate_messages_total=iam_user_profile_processed_events_duplicates_total"
)
RULE_FILES=(
  deploy/monitoring/app-alerts.yml
  deploy/helm/templates/prometheusrule.yaml
)

fail=0
for pair in "${PROPOSED_WITH_PREDECESSOR[@]}"; do
  name=${pair%%=*}
  predecessor=${pair#*=}
  for f in "${RULE_FILES[@]}"; do
    [ -f "$f" ] || continue
    # Drop comment lines (grep -n prefixes "N:"; a comment's content starts
    # with '#' after optional whitespace).
    matches=$(grep -n "$name" "$f" 2>/dev/null | grep -vE '^[0-9]+:[[:space:]]*#' || true)
    [ -z "$matches" ] && continue
    live=$(echo "$matches" | grep -E '\{|_count|_bucket|rate\(|increase\(' || true)
    if [ -n "$live" ]; then
      echo "FAIL: $f queries Proposed metric '$name' (use '$predecessor' until it is ratified):"
      echo "$live" | sed 's/^/  /'
      fail=1
    fi
  done
done

if [ "$fail" -ne 0 ]; then
  echo
  echo "A Proposed platform_* metric may not source a production alert, recording rule or SLO (Enterprise Platform Observability Standard, rules 11/12). Point the rule at its Tier 3 predecessor."
  exit 1
fi
echo "OK: no Proposed Tier 1 candidate is used as a live query target in ${RULE_FILES[*]}"
