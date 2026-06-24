#!/usr/bin/env python3
"""
Bridge real event publish activity to lifecycle enforcement in api/asyncapi.yaml.

check-event-usage.py classifies each event as ACTIVE / COLD / NEVER_SEEN but
exits 0 regardless — it is purely informational.  This script promotes those
observations into hard governance rules by connecting the usage signal to the
x-lifecycle annotation, closing the loop between what is observed in production
and what the spec declares.

──────────────────────────────────────────────────────────────────────────────
Rule 1 — NEVER_SEEN requires deprecated (or retired)
──────────────────────────────────────────────────────────────────────────────
If an event has zero publish activity in the full usage-lookback window AND its
x-lifecycle.status is "active" (or absent), CI fails.

  Why: a schema that has never been observed in N days cannot be considered
  "active".  It may be a producer bug, a feature that was shipped but never
  activated, or a genuine retirement candidate.  Forcing the "deprecated"
  annotation surfaces it to the team without requiring immediate cleanup.

  Fix: add x-lifecycle: {status: deprecated, deprecated-by: <replacement>}
  to the message in api/asyncapi.yaml.  If this schema is being retired with no
  replacement, use deprecated-by: <this-event-name> as a self-reference.

──────────────────────────────────────────────────────────────────────────────
Rule 2 — deprecated + NEVER_SEEN requires retired
──────────────────────────────────────────────────────────────────────────────
If an event is already "deprecated" AND is NEVER_SEEN in the lookback window,
the schema must be advanced to "retired".  A deprecation window exists to give
consumers time to migrate.  Zero traffic means there are no active consumers to
wait for — the migration window can close immediately.

  Why: "deprecated + no traffic" is indefinitely parked in limbo.  Advancing
  to "retired" triggers the cleanup enforcement in check-schema-lifecycle.py
  (Pass 4), which prints the Glue delete commands and fails CI until they are
  executed.  This forces the schema through the full lifecycle exit.

  Fix: change x-lifecycle.status to "retired" in api/asyncapi.yaml, then
  follow the cleanup steps that check-schema-lifecycle.py prints.

──────────────────────────────────────────────────────────────────────────────
Skipped silently when:
  • Usage file is absent — USAGE_METRIC_NAMESPACE is not configured; bridge
    enforcement is opt-in.
  • Event status is UNKNOWN — CloudWatch error; insufficient data to enforce.
  • Event has no asyncapi.yaml entry — cannot determine lifecycle; skipped
    with a warning (a missing entry is already surfaced by other checks).

Usage:
  python3 scripts/check-usage-lifecycle-bridge.py \\
      --usage-file  /path/to/schema-usage-metrics.json \\
      --asyncapi    api/asyncapi.yaml

Exit codes:
  0 — no violations (or usage file absent)
  1 — one or more rule violations
  2 — argument / parse error
"""
import json
import sys
from datetime import date

try:
    import yaml
except ImportError:
    print("pyyaml is required: pip install pyyaml", file=sys.stderr)
    sys.exit(2)


# ── Helpers ───────────────────────────────────────────────────────────────────

def _load_json(path):
    with open(path) as f:
        return json.load(f)


def _load_yaml(path):
    with open(path) as f:
        return yaml.safe_load(f)


def _glue_name(msg_name, msg):
    """Return the SNS event_type binding value (== Glue schema name)."""
    return (
        msg.get("bindings", {})
           .get("sns", {})
           .get("messageAttributes", {})
           .get("event_type", {})
           .get("value", msg_name)
    )


def extract_lifecycle_map(spec):
    """Return {glue_schema_name: x-lifecycle dict} for every asyncapi message."""
    result = {}
    messages = spec.get("components", {}).get("messages", {})
    for msg_name, msg in messages.items():
        if not isinstance(msg, dict):
            continue
        name = _glue_name(msg_name, msg)
        result[name] = msg.get("x-lifecycle") or {}
    return result


def extract_owner_map(spec):
    """Return {glue_schema_name: x-owner dict} for every asyncapi message."""
    result = {}
    messages = spec.get("components", {}).get("messages", {})
    for msg_name, msg in messages.items():
        if not isinstance(msg, dict):
            continue
        name = _glue_name(msg_name, msg)
        owner = msg.get("x-owner") or {}
        if owner:
            result[name] = owner
    return result


def extract_override_map(spec):
    """Return {glue_schema_name: x-usage-override dict} for every asyncapi message."""
    result = {}
    messages = spec.get("components", {}).get("messages", {})
    for msg_name, msg in messages.items():
        if not isinstance(msg, dict):
            continue
        name = _glue_name(msg_name, msg)
        override = msg.get("x-usage-override") or {}
        if override:
            result[name] = override
    return result


def check_usage_override(override: dict, today: date):
    """
    Evaluate an x-usage-override annotation.

    Returns (active: bool, note: str).
      active=True  → override is in effect; NEVER_SEEN enforcement is suppressed.
      active=False → override is not in effect (wrong status, missing, or expired).

    Format:
      x-usage-override:
        status: active-override
        reason: "CloudWatch namespace migration — lookback window covers transition"
        until:  YYYY-MM-DD
    """
    if override.get("status") != "active-override":
        return False, ""

    until_str = override.get("until", "")
    reason    = override.get("reason", "no reason given")

    if not until_str:
        return True, f"x-usage-override active (no until date) — {reason}"

    try:
        until = date.fromisoformat(str(until_str))
    except ValueError:
        return False, (
            f"x-usage-override.until={until_str!r} is not a valid ISO-8601 date"
            f" — override ignored (enforcement applies)"
        )

    if until >= today:
        days_left = (until - today).days
        return True, f"x-usage-override active until {until_str} ({days_left}d remaining) — {reason}"

    days_ago = (today - until).days
    return False, (
        f"x-usage-override.until={until_str} expired {days_ago}d ago"
        f" — override no longer applies; enforcement resumes"
    )


# ── CLI ───────────────────────────────────────────────────────────────────────

def _arg(flag):
    """Return the value following --flag in sys.argv, or None."""
    for i, a in enumerate(sys.argv[1:], 1):
        if a == flag and i < len(sys.argv) - 1:
            return sys.argv[i + 1]
    return None


# ── Main ──────────────────────────────────────────────────────────────────────

def main():
    usage_file = _arg("--usage-file")
    asyncapi   = _arg("--asyncapi")

    if not usage_file or not asyncapi:
        print(
            f"Usage: {sys.argv[0]} --usage-file FILE --asyncapi FILE",
            file=sys.stderr,
        )
        return 2

    # ── Load usage data ───────────────────────────────────────────────────────
    try:
        usage = _load_json(usage_file)
    except FileNotFoundError:
        print(
            "  ·  Usage file absent — bridge enforcement skipped"
            " (opt-in: set USAGE_METRIC_NAMESPACE to enable)"
        )
        return 0
    except (json.JSONDecodeError, OSError) as exc:
        print(f"ERROR reading {usage_file}: {exc}", file=sys.stderr)
        return 2

    # ── Load asyncapi spec ────────────────────────────────────────────────────
    try:
        spec = _load_yaml(asyncapi)
    except (FileNotFoundError, yaml.YAMLError, OSError) as exc:
        print(f"ERROR reading {asyncapi}: {exc}", file=sys.stderr)
        return 2

    # Respect usage_status: "unavailable" means CloudWatch could not be reached
    # for this run — no data ≠ no usage.  Silently skip enforcement so a CW
    # outage does not block deploys or produce false deprecation pressure.
    usage_status = usage.get("usage_status", "ok")
    if usage_status == "unavailable":
        print(
            "  ·  usage_status=unavailable — CloudWatch data was unreachable for this run.\n"
            "  ·  Bridge enforcement skipped to avoid misinterpreting missing data as no usage."
        )
        return 0

    if usage_status == "partial":
        print(
            "  ⚠  usage_status=partial — some CloudWatch queries failed.\n"
            "  ·  Enforcement proceeds on events with available data; UNKNOWN events are skipped."
        )

    today        = date.today()
    lc_map       = extract_lifecycle_map(spec)
    override_map = extract_override_map(spec)
    owner_map    = extract_owner_map(spec)
    events       = usage.get("events", [])

    if not events:
        print("  ·  No events in usage file — nothing to check.")
        return 0

    # ── Evaluate rules ────────────────────────────────────────────────────────

    _W         = 38
    divider    = "─" * 64
    violations = []   # list of (event_name, rule_id, detail_string)

    for ev in events:
        name      = ev.get("name", "")
        usage_st  = ev.get("status", "")

        if usage_st in ("UNKNOWN", "NEVER_SEEN_UNCERTAIN"):
            label = "UNKNOWN" if usage_st == "UNKNOWN" else "NEVER_SEEN_UNCERTAIN"
            print(f"  ·  {name:<{_W}}  {label}  (insufficient confidence — skipped)")
            continue

        if usage_st == "ACTIVE":
            print(f"  ✔  {name:<{_W}}  ACTIVE")
            continue

        if usage_st == "COLD":
            last = ev.get("last_seen_days_ago")
            suffix = f"last seen {last}d ago" if last is not None else "recent"
            print(f"  ~  {name:<{_W}}  COLD     ({suffix})")
            continue

        # usage_st == "NEVER_SEEN_CONFIRMED" ─────────────────────────────────

        # x-usage-override: team-declared escape hatch for CW false negatives.
        override = override_map.get(name, {})
        if override:
            active, note = check_usage_override(override, today)
            if active:
                print(f"  ·  {name:<{_W}}  NEVER_SEEN  override: {note}")
                continue
            else:
                # Override exists but is expired/invalid — continue to enforce.
                print(f"  ·  {name:<{_W}}  NEVER_SEEN  override expired: {note}")

        lc        = lc_map.get(name)
        if lc is None:
            # No asyncapi.yaml entry — cannot resolve lifecycle; skip with notice.
            print(
                f"  ·  {name:<{_W}}  NEVER_SEEN"
                f"  (not found in asyncapi.yaml — ensure it is registered under"
                f" components/messages with an x-lifecycle annotation)"
            )
            continue

        lc_status = lc.get("status")

        if lc_status == "retired":
            # Terminal state — check-schema-lifecycle.py (Pass 4) handles cleanup.
            print(
                f"  ✔  {name:<{_W}}  NEVER_SEEN  lifecycle=retired"
                f"  (cleanup enforced by Pass 4)"
            )
            continue

        if lc_status in ("active", None):
            # Rule 1: NEVER_SEEN with no lifecycle signal or with active declared.
            violations.append((name, "rule-1",
                "x-lifecycle.status is {!r}  but no publish activity was observed in the"
                " lookback window.\n"
                "  Since there are no observed consumers, this schema is a retirement"
                " candidate.\n"
                "  Required fix:\n"
                "    api/asyncapi.yaml → {msg_name}:\n"
                "      x-lifecycle:\n"
                "        status: deprecated\n"
                "        deprecated-by: <replacement-event-type>   # or self if retiring\n"
                "        retire-after:  YYYY-MM-DD\n"
                "  If you are certain the schema is intentionally active but temporarily\n"
                "  silent, configure USAGE_LOOKBACK_DAYS to a larger window.".format(
                    lc_status or "absent"
                )
            ))

        elif lc_status == "deprecated":
            # Rule 2: NEVER_SEEN + deprecated → advance to retired immediately.
            # Zero traffic means no consumers to wait for; the deprecation window
            # is already satisfied.
            violations.append((name, "rule-2",
                "x-lifecycle.status is 'deprecated' and no publish activity was observed.\n"
                "  Zero traffic means there are no active consumers waiting to migrate —\n"
                "  the deprecation window can close now.\n"
                "  Required fix:\n"
                "    api/asyncapi.yaml → {msg_name}:\n"
                "      x-lifecycle:\n"
                "        status: retired\n"
                "  Pass 4 (check-schema-lifecycle.py) will then print the exact Glue delete\n"
                "  commands and fail CI until the schema file and Glue entry are removed."
            ))

    # ── Report ────────────────────────────────────────────────────────────────

    if not violations:
        print(f"  ✓  all NEVER_SEEN events have compliant lifecycle annotations")
        return 0

    print(f"\n{divider}")
    print(f"  Usage → Lifecycle bridge: {len(violations)} violation(s)")
    print(divider)
    print()
    print("  Events with no observed publish activity must have their lifecycle")
    print("  annotation updated to match their real operational state.")
    print()

    for event_name, rule_id, detail in violations:
        label = "Rule 1 — requires deprecated" if rule_id == "rule-1" \
                else "Rule 2 — requires retired"
        owner = owner_map.get(event_name, {})
        owner_tag = ""
        if owner:
            team  = owner.get("team", "")
            slack = owner.get("slack", "")
            owner_tag = f"  [owner: {team}{' · ' + slack if slack else ''}]"
        print(f"  ✘  {event_name}{owner_tag}")
        print(f"     {label}")
        for line in detail.splitlines():
            print(f"     {line}")
        print()

    print(divider)
    print()
    print("  Fix the x-lifecycle annotations above, then re-push.")
    print("  Pass 4 (check-schema-lifecycle.py) will enforce downstream cleanup")
    print("  (Glue delete + file removal) once a schema reaches 'retired'.")
    print()

    return 1


if __name__ == "__main__":
    sys.exit(main())
