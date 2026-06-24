#!/usr/bin/env python3
"""
Detect breaking and non-breaking changes between two JSON Schema documents.

Used by the CI schema-registry workflow to compare a proposed schema update
(internal/eventschema/*.json) against the version currently registered in the
AWS Glue Schema Registry, before any upload occurs.

Output format
─────────────
Each change is one line:  {symbol}  {name:<24}  {description}

  +  field            field added (optional)
  ~  field            non-breaking / relaxing change
  !  field            breaking change
  ⚠  field            non-breaking but consumer may need to handle this

Symbol key
──────────
  +  New optional field — consumers must tolerate unknown fields (Postel's law)
  ~  Non-breaking / relaxing — backward-compatible; new schema accepts a strict superset
  !  Breaking — consumers or producers that relied on the old contract will fail
  ⚠  Consumer impact — non-breaking for Glue, but downstream consumers may need updates:
       • New field (+): strict deserializers (Go json.Unmarshal with DisallowUnknownFields,
         Pydantic strict mode, Jackson FAIL_ON_UNKNOWN_PROPERTIES) will reject the payload
       • Field made optional (~): consumers that assumed the field is always present will
         panic / NPE / raise KeyError when it is absent
       • Enum widened (~): consumers with exhaustive switch/match will hit an unhandled case
       • Type constraint removed (~): consumers that relied on the type guarantee may need
         defensive checks for values they didn't previously handle

Breaking changes (!):
  • Field removed
  • Field added to required (optional → required)
  • Type changed or added where there was none (no constraint → specific type)
  • Enum value removed (narrowing)
  • Items enum value removed (e.g. changed_fields narrowed)
  • Format added (no constraint → specific format)
  • Format changed (one format to another — incompatible semantic)
  • Bounds tightened: minLength / minimum increased; maxLength / maximum decreased
  • Bounds added: any new min* or max* constraint
  • Pattern added or changed
  • additionalProperties: permissive → strict

Non-breaking changes (~):
  • Field removed from required (required → optional)
  • Type removed (specific type → any type)
  • Format removed
  • Bounds relaxed or removed
  • Pattern removed
  • Enum value added (widening)
  • additionalProperties: strict → permissive

Exit codes:
  0  — no breaking changes (identical or non-breaking changes only)
  1  — one or more breaking changes detected
  2  — usage error

Usage:
  python3 scripts/diff-glue-schemas.py <current.json> <proposed.json> --schema-name NAME
"""
import json
import os
import sys

# Width of the name column (field name or label) in formatted output lines.
_W = 24

# True when running inside a GitHub Actions workflow.
_IN_GHA = os.environ.get("GITHUB_ACTIONS") == "true"


def _gha(level: str, title: str, msg: str) -> None:
    """Emit a GitHub Actions workflow command (::warning:: / ::error::)."""
    if _IN_GHA:
        # Escape % CR LF colon in the message body per GHA docs.
        safe = msg.replace("%", "%25").replace("\r", "%0D").replace("\n", "%0A").replace(":", "%3A")
        print(f"::{level} title={title}::{safe}")


def load_json(path):
    with open(path) as f:
        return json.load(f)


# ── Per-constraint helpers ────────────────────────────────────────────────────

def _diff_type(cur, new, field):
    breaking, info = [], []
    if cur == new:
        return breaking, info
    if new is None:
        info.append(f"  ~  {field:<{_W}}  type removed  (was {cur!r})")
    elif cur is None:
        breaking.append(f"  !  {field:<{_W}}  type {new!r} added  (was unconstrained)")
    else:
        breaking.append(f"  !  {field:<{_W}}  type  {cur!r} → {new!r}")
    return breaking, info


def _diff_format(cur, new, field):
    breaking, info = [], []
    if cur == new:
        return breaking, info
    if new is None:
        info.append(f"  ~  {field:<{_W}}  format removed  (was {cur!r})")
    elif cur is None:
        breaking.append(f"  !  {field:<{_W}}  format {new!r} added")
    else:
        breaking.append(f"  !  {field:<{_W}}  format  {cur!r} → {new!r}")
    return breaking, info


def _diff_enum(cur_enum, new_enum, label):
    breaking, info = [], []
    removed = sorted(cur_enum - new_enum)
    added   = sorted(new_enum - cur_enum)
    if removed:
        breaking.append(f"  !  {label:<{_W}}  enum narrowed   removed: {removed}")
    if added:
        info.append(   f"  ~  {label:<{_W}}  enum widened    added: {added}")
    return breaking, info


def _diff_bound(cur, new, keyword, field, tighter_when_larger):
    """
    Compare a numeric/length bound.

    tighter_when_larger=True  → min* keywords: larger value = more restrictive
    tighter_when_larger=False → max* keywords: smaller value = more restrictive
    """
    breaking, info = [], []
    if cur == new:
        return breaking, info
    if new is None:
        info.append(   f"  ~  {field:<{_W}}  {keyword} removed  (was {cur})")
        return breaking, info
    if cur is None:
        breaking.append(f"  !  {field:<{_W}}  {keyword} {new} added")
        return breaking, info
    if tighter_when_larger:
        if new > cur:
            breaking.append(f"  !  {field:<{_W}}  {keyword}  {cur} → {new}  (tighter)")
        else:
            info.append(   f"  ~  {field:<{_W}}  {keyword}  {cur} → {new}  (looser)")
    else:
        if new < cur:
            breaking.append(f"  !  {field:<{_W}}  {keyword}  {cur} → {new}  (tighter)")
        else:
            info.append(   f"  ~  {field:<{_W}}  {keyword}  {cur} → {new}  (looser)")
    return breaking, info


def _diff_pattern(cur, new, field):
    breaking, info = [], []
    if cur == new:
        return breaking, info
    if new is None:
        info.append(   f"  ~  {field:<{_W}}  pattern removed")
    elif cur is None:
        breaking.append(f"  !  {field:<{_W}}  pattern added")
    else:
        breaking.append(f"  !  {field:<{_W}}  pattern changed")
    return breaking, info


def _diff_description(cur_prop: dict, new_prop: dict, field: str) -> list:
    """
    Detect description / title changes that signal semantic drift.

    Structural diff cannot catch meaning changes (units, range, encoding) — only
    the human-readable description reflects them.  When a description changes we
    add a score-2 consumer_note so the PR author must confirm whether the change
    is wording-only or a real semantic shift (→ .v2 required).

    Returns consumer_notes only (no breaking/info entries — description changes
    are never a Glue compatibility violation).
    """
    notes = []
    for key in ("description", "title"):
        cur_val = cur_prop.get(key)
        new_val = new_prop.get(key)
        if cur_val == new_val or cur_val is None:
            # Only flag when existing description *changes* — not when added fresh.
            continue
        if new_val is None:
            notes.append(
                f"  ⚠  {field:<{_W}}  {key} removed — confirm no consumer depends"
                f" on this field's documented semantic (units, range, encoding)"
            )
        else:
            notes.append(
                f"  ⚠  {field:<{_W}}  {key} changed [Pass B: semantic drift signal] —"
                f" confirm this is wording-only. If units/range/encoding changed: create .v2"
            )
    return notes


def _diff_additional_props(cur_schema, new_schema):
    breaking, info = [], []
    # JSON Schema default for additionalProperties is true (permissive).
    cur = cur_schema.get("additionalProperties", True)
    new = new_schema.get("additionalProperties", True)
    if cur == new:
        return breaking, info
    label = "(root)"
    if cur is True and new is False:
        breaking.append(f"  !  {label:<{_W}}  additionalProperties  permissive → strict")
    elif cur is False and new is True:
        info.append(   f"  ~  {label:<{_W}}  additionalProperties  strict → permissive")
    else:
        info.append(   f"  ~  {label:<{_W}}  additionalProperties  {cur!r} → {new!r}")
    return breaking, info


# ── Main diff ─────────────────────────────────────────────────────────────────

def diff_schemas(current, proposed):
    """
    Compare two JSON Schema dicts.

    Returns (breaking, info, consumer_notes) where each is a list[str]:
      breaking       — changes that violate Glue BACKWARD compatibility
      info           — non-breaking / relaxing changes (safe to register)
      consumer_notes — non-breaking changes that downstream consumers may
                       still need to handle (strict deserialization, exhaustive
                       match, null safety, etc.)
    """
    breaking, info, consumer_notes = [], [], []

    cur_props = current.get("properties", {})
    new_props  = proposed.get("properties", {})
    cur_req    = set(current.get("required", []))
    new_req    = set(proposed.get("required", []))

    # ── Property presence ─────────────────────────────────────────────────────
    for field in cur_props:
        if field not in new_props:
            breaking.append(f"  !  {field:<{_W}}  field removed")
    for field in new_props:
        if field not in cur_props:
            info.append(f"  +  {field:<{_W}}  field added (optional)")
            consumer_notes.append(
                f"  ⚠  {field:<{_W}}  new field — strict deserializers"
                f" (DisallowUnknownFields / FAIL_ON_UNKNOWN_PROPERTIES) will reject the payload"
            )

    # ── Required set ──────────────────────────────────────────────────────────
    for field in new_req - cur_req:
        breaking.append(f"  !  {field:<{_W}}  field made required  (was optional)")
    for field in cur_req - new_req:
        info.append(f"  ~  {field:<{_W}}  field made optional  (was required)")
        consumer_notes.append(
            f"  ⚠  {field:<{_W}}  now optional — consumers that assume this field is always"
            f" present will panic / NPE / raise KeyError when it is absent"
        )

    # ── Per-field structural diff ─────────────────────────────────────────────
    for field, cur_prop in cur_props.items():
        if field not in new_props:
            continue
        new_prop = new_props[field]

        b, i = _diff_type(cur_prop.get("type"), new_prop.get("type"), field)
        breaking.extend(b)
        info.extend(i)
        if i:
            # Type constraint was removed (any type now valid).
            consumer_notes.append(
                f"  ⚠  {field:<{_W}}  type constraint removed — consumers that relied on"
                f" the {cur_prop.get('type')!r} guarantee must add defensive type checks"
            )

        for b2, i2 in [
            _diff_format(cur_prop.get("format"), new_prop.get("format"), field),
            _diff_pattern(cur_prop.get("pattern"), new_prop.get("pattern"), field),
        ]:
            breaking.extend(b2)
            info.extend(i2)

        # Top-level enum
        cur_e = set(cur_prop.get("enum", []))
        new_e = set(new_prop.get("enum", []))
        if cur_e or new_e:
            b, i = _diff_enum(cur_e, new_e, field)
            breaking.extend(b); info.extend(i)
            added_vals = sorted(new_e - cur_e)
            if added_vals:
                consumer_notes.append(
                    f"  ⚠  {field:<{_W}}  enum widened {added_vals}"
                    f" — exhaustive switch/match will hit an unhandled case"
                )

        # items.enum (array fields — e.g. changed_fields)
        cur_ie = set(cur_prop.get("items", {}).get("enum", []))
        new_ie = set(new_prop.get("items", {}).get("enum", []))
        if cur_ie or new_ie:
            label = f"{field}.items"
            b, i = _diff_enum(cur_ie, new_ie, label)
            breaking.extend(b); info.extend(i)
            added_ie = sorted(new_ie - cur_ie)
            if added_ie:
                consumer_notes.append(
                    f"  ⚠  {label:<{_W}}  enum widened {added_ie}"
                    f" — exhaustive switch/match will hit an unhandled case"
                )

        # Description / title — semantic drift signal (Pass B)
        consumer_notes.extend(_diff_description(cur_prop, new_prop, field))

        # Numeric / length bounds
        for kw, tighter_when_larger in [
            ("minLength",        True),
            ("minimum",          True),
            ("exclusiveMinimum", True),
            ("maxLength",        False),
            ("maximum",          False),
            ("exclusiveMaximum", False),
        ]:
            b, i = _diff_bound(
                cur_prop.get(kw), new_prop.get(kw), kw, field, tighter_when_larger
            )
            breaking.extend(b); info.extend(i)

    # ── Root-level additionalProperties ──────────────────────────────────────
    b, i = _diff_additional_props(current, proposed)
    breaking.extend(b); info.extend(i)

    return breaking, info, consumer_notes


# ── Entry point ───────────────────────────────────────────────────────────────

def main():
    positional = [a for a in sys.argv[1:] if not a.startswith("--")]
    schema_name = "schema"
    for idx, a in enumerate(sys.argv):
        if a == "--schema-name" and idx + 1 < len(sys.argv):
            schema_name = sys.argv[idx + 1]

    if len(positional) < 2:
        print(
            f"Usage: {sys.argv[0]} <current.json> <proposed.json> --schema-name NAME",
            file=sys.stderr,
        )
        sys.exit(2)

    try:
        current  = load_json(positional[0])
    except (FileNotFoundError, json.JSONDecodeError) as e:
        print(f"ERROR: cannot read current schema '{positional[0]}': {e}", file=sys.stderr)
        sys.exit(2)

    try:
        proposed = load_json(positional[1])
    except (FileNotFoundError, json.JSONDecodeError) as e:
        print(f"ERROR: cannot read proposed schema '{positional[1]}': {e}", file=sys.stderr)
        sys.exit(2)

    if current == proposed:
        print(f"  ·  {schema_name}: unchanged [UNCHANGED]")
        sys.exit(0)

    breaking, info, consumer_notes = diff_schemas(current, proposed)

    # ── Change list ───────────────────────────────────────────────────────────
    divider = "─" * 50
    print(f"\n{divider}")
    print(f"  {schema_name}")
    print(f"  {'symbol  ' + 'field':<{_W + 9}}  change")
    print(divider)

    # Severity-tagged output: [INFO] additive/relaxing, [WARN] consumer-impacting,
    # [FAIL] breaking.  The underlying list values stay unchanged so that
    # update-schema-changelog.py's format_line() continues to parse them correctly.
    consumer_fields = {
        line.strip().split()[1]
        for line in consumer_notes
        if len(line.strip().split()) > 1
    }
    for msg in info:
        field = msg.strip().split()[1] if len(msg.strip().split()) > 1 else ""
        sev = "[WARN]" if field in consumer_fields else "[INFO]"
        print(f"  {sev}  {msg.lstrip()}")
    for msg in breaking:
        print(f"  [FAIL]  {msg.lstrip()}")

    if not breaking and not info:
        print("  (no structural changes detected)")

    # ── Count summary ─────────────────────────────────────────────────────────
    n_b = len(breaking)
    n_i = len(info)
    parts = []
    if n_b:
        parts.append(f"{n_b} breaking")
    if n_i:
        parts.append(f"{n_i} non-breaking")
    print(f"\n  {' · '.join(parts) if parts else 'no structural changes'}")

    # ── Consumer impact section ───────────────────────────────────────────────
    if consumer_notes and not breaking:
        # Only shown on the non-breaking path — when breaking changes are present
        # the registration will be blocked before consumers are affected.
        print(f"\n{divider}")
        print(f"  Consumer impact")
        print(divider)
        print(f"  These changes are safe for Glue but may require consumer updates:")
        print()
        for msg in consumer_notes:
            print(f"  [WARN]  {msg.lstrip()}")
        print()
        print(f"  Consumers using strict deserialization (DisallowUnknownFields ·")
        print(f"  FAIL_ON_UNKNOWN_PROPERTIES · extra='forbid') or exhaustive enum")
        print(f"  switch/match without a default branch are at risk.")
        print()
        print(f"  Required deploy order:")
        print(f"    1. Deploy consumers  (verify forward-compatible settings — see")
        print(f"       api/asyncapi.yaml § x-forward-compatibility)")
        print(f"    2. Register schema   (this step — Glue UUID rotates)")
        print(f"    3. Deploy producer   (starts emitting new fields / wider enums)")

        # Surface as a visible annotation in the GitHub PR check summary.
        # Consumers must update before the producer ships — make that impossible to miss.
        _categories = []
        if any("new field" in n for n in consumer_notes):
            _categories.append("new field(s) added")
        if any("now optional" in n for n in consumer_notes):
            _categories.append("field(s) made optional")
        if any("enum widened" in n for n in consumer_notes):
            _categories.append("enum widened")
        if any("type constraint removed" in n for n in consumer_notes):
            _categories.append("type constraint removed")
        if any("Pass B" in n for n in consumer_notes):
            _categories.append("description/title changed (Pass B: semantic drift — confirm wording-only)")
        _summary = "; ".join(_categories) if _categories else f"{len(consumer_notes)} change(s)"
        _gha("warning", f"Consumer impact · {schema_name}",
             f"{_summary}. "
             f"Deploy consumers BEFORE producer. "
             f"Required: no DisallowUnknownFields (Go) · FAIL_ON_UNKNOWN_PROPERTIES=false (Java) · "
             f"extra='ignore' (Python Pydantic) · ignoreUnknownKeys=true (Kotlin). "
             f"All switch/match on enums need a default branch. "
             f"See api/asyncapi.yaml § x-forward-compatibility.")

    # ── Final verdict ─────────────────────────────────────────────────────────
    if breaking:
        print(f"\n  ✗  Breaking changes require a new event type: {schema_name}.v2")
        print("     See api/asyncapi.yaml § 'Schema Evolution Rules' for the migration protocol.")
        _gha("error", f"Breaking schema change · {schema_name}",
             f"{len(breaking)} breaking change(s) block registration. "
             f"Create a versioned event type ({schema_name}.v2) and dual-publish for one "
             f"release cycle before retiring the old type.")
        sys.exit(1)

    print(f"\n  ✓  safe to register")
    sys.exit(0)


if __name__ == "__main__":
    main()
