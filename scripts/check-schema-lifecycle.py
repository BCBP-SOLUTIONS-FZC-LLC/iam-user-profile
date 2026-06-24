#!/usr/bin/env python3
"""
Enforce schema lifecycle annotations in api/asyncapi.yaml.

Prevents schema explosion: every breaking change creates a .v2, .v3 that
accumulates indefinitely unless lifecycle is explicitly tracked and enforced.

Lifecycle states
────────────────
  active      Current version. Producers and consumers should use this schema.
  deprecated  A newer version exists. This version still works but consumers
              must migrate before the retire-after deadline. The Glue schema
              remains registered. CI warns as the deadline approaches.
  retired     Producers have stopped emitting. Consumers should have drained.
              The Glue schema and repo file must be deleted. CI fails and prints
              the cleanup commands until the entry is removed.

Enforcement windows
───────────────────
  WARN window  (--warn-days,  default: 30 days)  — warn as deadline approaches
  MAX window   (--max-window, default: 180 days) — warn if retire-after is set further
                                                   than this in the future; prevents
                                                   teams from setting 5-year deadlines
                                                   and calling the schema "governed"

What triggers exit 1 (lifecycle violation):
  • deprecated without a deprecated-by pointer (which replacement?)
  • deprecated with retire-after date in the past (overdue — must retire now)
  • retired schema present (prints Glue delete command + fails until cleaned up)
  • x-lifecycle.status is not one of: active | deprecated | retired

What prints a warning but does not fail (exit 0):
  • deprecated without a retire-after date (missing deadline — add one soon)
  • message with no x-lifecycle annotation (undocumented — add status: active)
  • deprecated with retire-after within warn-days of today (approaching deadline)
  • deprecated with retire-after beyond max-window days from today (window too large)

Escape hatch:
  None. Lifecycle annotations are mandatory governance. If a schema is genuinely
  in an exceptional state, add x-lifecycle with the closest matching status and
  file an issue to resolve the deviation.

Usage:
  python3 scripts/check-schema-lifecycle.py api/asyncapi.yaml \
      [--today YYYY-MM-DD] [--max-window DAYS] [--warn-days DAYS]

  --today        Override today's date for testing (ISO-8601, e.g. 2026-12-01).
  --max-window   Maximum allowed days between today and retire-after (default: 180).
                 Warn (not fail) when a deadline is set further out than this.
  --warn-days    Days before retire-after to start warning (default: 30).

Exit codes:
  0 — no lifecycle violations (warnings may be printed)
  1 — one or more violations
  2 — usage / parse error
"""
import sys
from datetime import date  # used for lifecycle date comparisons and x-usage-override stale check

try:
    import yaml
except ImportError:
    print("pyyaml is required: pip install pyyaml", file=sys.stderr)
    sys.exit(2)

_VALID_STATUSES    = {"active", "deprecated", "retired"}
_WARN_DAYS         = 30   # warn when retire-after is this many days away
_MAX_RETIRE_WINDOW = 180  # warn when retire-after is set this many days or more in the future


def _load(path):
    with open(path) as f:
        return yaml.safe_load(f)


def _today_from_args():
    """Return a date override from --today YYYY-MM-DD, or None."""
    for i, arg in enumerate(sys.argv):
        if arg == "--today" and i + 1 < len(sys.argv):
            try:
                return date.fromisoformat(sys.argv[i + 1])
            except ValueError:
                print(
                    f"ERROR: --today value is not a valid ISO date: {sys.argv[i + 1]}",
                    file=sys.stderr,
                )
                sys.exit(2)
    return None


def _int_arg(flag, default):
    """Return --flag N override as int, or default."""
    for i, arg in enumerate(sys.argv):
        if arg == flag and i + 1 < len(sys.argv):
            try:
                return int(sys.argv[i + 1])
            except ValueError:
                print(
                    f"ERROR: {flag} value is not an integer: {sys.argv[i + 1]}",
                    file=sys.stderr,
                )
                sys.exit(2)
    return default


def main():
    positional = [a for a in sys.argv[1:] if not a.startswith("--")]
    if not positional:
        print(
            f"Usage: {sys.argv[0]} <asyncapi.yaml>"
            f" [--today YYYY-MM-DD] [--max-window DAYS] [--warn-days DAYS]",
            file=sys.stderr,
        )
        return 2

    try:
        spec = _load(positional[0])
    except (FileNotFoundError, yaml.YAMLError, OSError) as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 2

    today      = _today_from_args() or date.today()
    warn_days  = _int_arg("--warn-days",  _WARN_DAYS)
    max_window = _int_arg("--max-window", _MAX_RETIRE_WINDOW)

    messages = spec.get("components", {}).get("messages", {})
    if not messages:
        print("  ·  No components/messages found — nothing to check.")
        return 0

    _W       = 28
    divider  = "─" * 60
    errors   = []
    warnings = []

    for msg_name, msg in messages.items():
        if not isinstance(msg, dict):
            continue

        # Glue schema name is the SNS event_type binding value (e.g. "user.updated").
        glue_name = (
            msg.get("bindings", {})
               .get("sns", {})
               .get("messageAttributes", {})
               .get("event_type", {})
               .get("value", msg_name)
        )

        # Owner tag — enriches warnings/errors so the right team is notified.
        _owner = msg.get("x-owner") or {}
        _owner_tag = ""
        if _owner:
            _team  = _owner.get("team", "")
            _slack = _owner.get("slack", "")
            _owner_tag = f"  [owner: {_team}{' · ' + _slack if _slack else ''}]"

        # ── Stale usage-override check ────────────────────────────────────────
        # x-usage-override is a temporary escape hatch for CloudWatch false
        # negatives (CW outage, namespace migration, delayed metrics).  If the
        # team forgot to remove it after the until date, we warn here so it
        # doesn't silently suppress NEVER_SEEN enforcement indefinitely.
        override = msg.get("x-usage-override") or {}
        if override and override.get("status") == "active-override":
            until_str = override.get("until", "")
            if until_str:
                try:
                    until = date.fromisoformat(str(until_str))
                    if until < today:
                        days_ago = (today - until).days
                        warnings.append(
                            f"  ·  {msg_name:<{_W}}  x-usage-override.until={until_str}"
                            f" expired {days_ago}d ago — remove the override or extend the date;"
                            f" NEVER_SEEN enforcement is no longer suppressed"
                        )
                except ValueError:
                    warnings.append(
                        f"  ·  {msg_name:<{_W}}  x-usage-override.until={until_str!r}"
                        f" is not a valid ISO-8601 date — override is ignored"
                    )
            else:
                warnings.append(
                    f"  ·  {msg_name:<{_W}}  x-usage-override has no until date"
                    f" — add 'until: YYYY-MM-DD' to bound how long the override applies"
                )

        lc = msg.get("x-lifecycle")
        if lc is None:
            warnings.append(
                f"  ·  {msg_name:<{_W}}  no x-lifecycle annotation"
                f" — add 'x-lifecycle: {{status: active}}'"
            )
            continue

        status = lc.get("status")
        if status not in _VALID_STATUSES:
            errors.append(
                f"  ✘  {msg_name:<{_W}}  unknown status {status!r}"
                f"  (must be: active | deprecated | retired)"
            )
            continue

        if status == "active":
            print(f"  ✔  {msg_name:<{_W}}  active{_owner_tag}")
            continue

        if status == "deprecated":
            deprecated_by = lc.get("deprecated-by")
            retire_after  = lc.get("retire-after")

            if not deprecated_by:
                errors.append(
                    f"  ✘  {msg_name:<{_W}}  deprecated but missing deprecated-by:"
                    f" <replacement-event-type>  (which schema replaces this one?){_owner_tag}"
                )
            else:
                print(f"  ~  {msg_name:<{_W}}  deprecated → {deprecated_by}{_owner_tag}")

            if not retire_after:
                warnings.append(
                    f"  ·  {msg_name:<{_W}}  deprecated but no retire-after date"
                    f" — add 'retire-after: YYYY-MM-DD' to set a migration deadline"
                )
            else:
                try:
                    retire_date = date.fromisoformat(str(retire_after))
                    delta = (retire_date - today).days
                    if delta < 0:
                        errors.append(
                            f"  ✘  {msg_name:<{_W}}  retire-after {retire_after} has passed"
                            f" ({-delta}d overdue) — move status to retired and run cleanup"
                        )
                    elif delta <= warn_days:
                        warnings.append(
                            f"  ⚠  {msg_name:<{_W}}  retire-after {retire_after}"
                            f" is in {delta} day(s) — verify all consumers have migrated"
                        )
                    elif delta > max_window:
                        warnings.append(
                            f"  ·  {msg_name:<{_W}}  retire-after {retire_after}"
                            f" is {delta}d away (enforcement window: {max_window}d)"
                            f" — shorten the deadline to prevent indefinite deprecation,"
                            f" or pass --max-window {delta} to acknowledge this window"
                        )
                    else:
                        print(f"       retire-after: {retire_after}  ({delta}d remaining)")
                except ValueError:
                    errors.append(
                        f"  ✘  {msg_name:<{_W}}  retire-after {retire_after!r}"
                        f" is not a valid ISO-8601 date"
                    )

        elif status == "retired":
            errors.append(
                f"  ✘  {msg_name:<{_W}}  status is retired — clean up now:\n"
                f"\n"
                f"       # 1. Delete from Glue (replace placeholders with real values):\n"
                f"       aws glue delete-schema \\\n"
                f"         --schema-id 'RegistryName=${{REGISTRY_NAME}},SchemaName={glue_name}' \\\n"
                f"         --region ${{AWS_REGION}}\n"
                f"\n"
                f"       # 2. Remove the schema file:\n"
                f"       git rm internal/eventschema/{glue_name}.json\n"
                f"\n"
                f"       # 3. Remove the '{msg_name}' entry from api/asyncapi.yaml\n"
                f"\n"
                f"       Once all three steps are done, re-push to clear this check."
            )

    # ── Summary ───────────────────────────────────────────────────────────────
    if warnings:
        print(f"\n{divider}")
        print(f"  Schema lifecycle warnings")
        print(divider)
        for w in warnings:
            print(w)

    if errors:
        print(f"\n{divider}")
        print(f"  Schema lifecycle violations  ({len(errors)} violation(s))")
        print(divider)
        for e in errors:
            print(e)
            print()
        return 1

    if not warnings:
        print(f"  ✓  all schema lifecycle annotations are valid")

    return 0


if __name__ == "__main__":
    sys.exit(main())
