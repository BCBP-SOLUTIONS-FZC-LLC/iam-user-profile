#!/usr/bin/env python3
"""
Detect semantic breaking changes in asyncapi.yaml.

Structural schema diff (diff-glue-schemas.py) catches field removal, type changes,
and enum narrowing. This script catches two additional classes of breakage:

Pass A — Enum description drift (exit 1):
  An existing enum value whose DOCUMENTED MEANING (x-enum-descriptions) changed.
  Such changes are breaking for consumers that branch on documented semantics even
  when the JSON Schema is structurally identical.

  Example:
    status.ooo  (before): "User is on leave; no delegation required."
    status.ooo  (after):  "User is out of office; delegate_user_id will be populated."
    → Consumer that didn't set a delegate will route to the wrong person.

Pass B — Property description drift (informational, exit 0):
  A non-enum scalar field whose description changed. This is informational only
  because description changes are often legitimate documentation improvements.
  However, a description change can signal a semantic contract change — e.g. a
  field whose valid range, units, or encoding changed without a type change:

    score (before): "Engagement score in range 1–100."
    score (after):  "Engagement score in range 0–1 (normalised)."
    → Consumers that interpret the value as an integer percentage will break.

  CI surfaces these changes so developers can confirm in the PR review whether
  the change is documentation-only or a semantic contract change requiring .v2.

What triggers exit 1 (semantic breaking change):
  • An enum value present in BOTH base and current has a changed x-enum-descriptions entry.

What does NOT trigger exit 1 (but may print informational output):
  • A non-enum property's description field changed — informational, see Pass B above.
  • A new enum value added (structural diff handles this separately).
  • x-enum-descriptions added for a value that had no description previously.
  • x-enum-descriptions removed entirely from a schema (loses documentation, not a break).
  • Enum value removed (structural diff catches this as a breaking change).

Escape hatch:
  Include [skip-semantic-check] in the commit message to bypass both passes. Requires
  deliberate opt-in — not silently skipped. Use only when the description change is a
  wording clarification that does not change the operational meaning of the field.

Usage:
  python3 scripts/check-enum-semantics.py <base.yaml> <current.yaml> [--schema-name NAME]

Exit codes:
  0 — no semantic breaking changes (or escape hatch active)
  1 — one or more semantic breaking changes detected
  2 — usage / parse error
"""
import subprocess
import sys

try:
    import yaml
except ImportError:
    print("pyyaml is required: pip install pyyaml", file=sys.stderr)
    sys.exit(2)


def load(path: str) -> dict:
    with open(path) as f:
        return yaml.safe_load(f)


def extract_enum_descriptions(spec: dict) -> dict:
    """
    Walk all component schemas and return a mapping of:
      {schema_name}.{property_path} → {value: description, ...}

    property_path is dot-joined, e.g.:
      UserProvisionedPayload.source
      EventEnvelopeBase.type
      UserUpdatedPayload.changed_fields.items
    """
    result = {}
    schemas = spec.get("components", {}).get("schemas", {})
    for schema_name, schema in schemas.items():
        _walk_schema(schema_name, schema, result)
    return result


def _walk_schema(path: str, schema: dict, result: dict) -> None:
    if not isinstance(schema, dict):
        return
    props = schema.get("properties", {})
    for prop_name, prop_schema in props.items():
        prop_path = f"{path}.{prop_name}"
        xd = prop_schema.get("x-enum-descriptions")
        if xd and isinstance(xd, dict):
            result[prop_path] = xd
        # Check items (for array properties like changed_fields)
        items = prop_schema.get("items", {})
        if isinstance(items, dict):
            items_xd = items.get("x-enum-descriptions")
            if items_xd and isinstance(items_xd, dict):
                result[f"{prop_path}.items"] = items_xd
    # Recurse into allOf / anyOf / oneOf schemas
    for combiner in ("allOf", "anyOf", "oneOf"):
        for sub in schema.get(combiner, []):
            _walk_schema(path, sub, result)


def extract_property_descriptions(spec: dict) -> dict:
    """
    Walk all component schemas and return a mapping of:
      {schema_name}.{property_path} → description string

    Only includes non-enum properties that carry a description field. Enum
    properties are handled by extract_enum_descriptions — skipping them here
    avoids duplicate reporting.
    """
    result = {}
    schemas = spec.get("components", {}).get("schemas", {})
    for schema_name, schema in schemas.items():
        _walk_prop_descriptions(schema_name, schema, result)
    return result


def _walk_prop_descriptions(path: str, schema: dict, result: dict) -> None:
    if not isinstance(schema, dict):
        return
    for prop_name, prop_schema in schema.get("properties", {}).items():
        if not isinstance(prop_schema, dict):
            continue
        prop_path = f"{path}.{prop_name}"
        desc = prop_schema.get("description")
        # Skip enum properties — their semantics are governed by x-enum-descriptions.
        is_enum_prop = bool(
            prop_schema.get("enum")
            or prop_schema.get("x-enum-descriptions")
            or (isinstance(prop_schema.get("items"), dict)
                and prop_schema["items"].get("x-enum-descriptions"))
        )
        if desc and not is_enum_prop:
            result[prop_path] = desc
    for combiner in ("allOf", "anyOf", "oneOf"):
        for sub in schema.get(combiner, []):
            _walk_prop_descriptions(path, sub, result)


def escape_hatch_active() -> bool:
    """Return True if the last commit message contains [skip-semantic-check]."""
    try:
        msg = subprocess.run(
            ["git", "log", "--format=%B", "-n", "1", "HEAD"],
            capture_output=True, text=True, check=False
        ).stdout
        return "[skip-semantic-check]" in msg
    except OSError:
        return False


def main() -> int:
    positional = [a for a in sys.argv[1:] if not a.startswith("--")]
    if len(positional) < 2:
        print(
            f"Usage: {sys.argv[0]} <base.yaml> <current.yaml>",
            file=sys.stderr,
        )
        return 2

    try:
        base    = load(positional[0])
        current = load(positional[1])
    except (FileNotFoundError, yaml.YAMLError, OSError) as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 2

    base_descs    = extract_enum_descriptions(base)
    current_descs = extract_enum_descriptions(current)

    _W = 30
    divider = "─" * 60
    breaking = []

    for path, base_map in base_descs.items():
        cur_map = current_descs.get(path)
        if cur_map is None:
            # x-enum-descriptions removed — no operational meaning change detectable.
            continue
        for value, base_desc in base_map.items():
            cur_desc = cur_map.get(value)
            if cur_desc is None:
                # Description removed for an existing value — warn but don't fail.
                print(f"  ·  {path}.{value:<{_W}}  description removed (consider restoring)")
                continue
            if base_desc.strip() != cur_desc.strip():
                breaking.append((path, value, base_desc.strip(), cur_desc.strip()))

    # ── Pass B: property description drift (informational) ───────────────────
    # Walk all non-enum scalar properties and flag descriptions that changed.
    # This catches semantic contract changes that are invisible to structural diff:
    #   score (before): "Engagement score in range 1–100."
    #   score (after):  "Engagement score in range 0–1 (normalised)."
    # Always exits 0 — property descriptions change often for documentation
    # improvements. The output surfaces in the CI log; the PR checklist requires
    # the developer to confirm the change is wording-only or acknowledge .v2 is needed.
    base_prop_descs    = extract_property_descriptions(base)
    current_prop_descs = extract_property_descriptions(current)

    prop_changes = []
    for prop_path, base_desc in base_prop_descs.items():
        cur_desc = current_prop_descs.get(prop_path)
        if cur_desc is not None and cur_desc.strip() != base_desc.strip():
            prop_changes.append((prop_path, base_desc.strip(), cur_desc.strip()))

    _hatch = escape_hatch_active()

    if not breaking and not prop_changes:
        print("  ✓  no semantic changes detected (enum descriptions + property descriptions)")
        return 0

    if not breaking:
        print("  ✓  no semantic breaking changes in enum descriptions")

    # ── Pass A result ─────────────────────────────────────────────────────────
    if breaking:
        if _hatch:
            print(f"  ·  [skip-semantic-check] active — {len(breaking)} potential semantic change(s) bypassed")
            print("     Ensure this is a wording clarification, not a meaning change.")
            for path, value, _old, _new in breaking:
                print(f"       {path}.{value}")
        else:
            print(f"\n{divider}")
            print(f"  Pass A: Enum semantic breaking changes detected")
            print(divider)
            print()
            print("  These enum values exist in both base and current but their documented")
            print("  meanings differ. Consumers that branch on enum semantics will break.")
            print()

            for path, value, old_desc, new_desc in breaking:
                print(f"  ⚠  {path}")
                print(f"       value   : {value!r}")
                print(f"       before  : {old_desc[:120]!r}")
                print(f"       after   : {new_desc[:120]!r}")
                print()

            print(divider)
            print()
            print("  If the meaning genuinely changed, this is a breaking contract change.")
            print("  Required action: create a new versioned event type (e.g. user.availability.changed.v2).")
            print()
            print("  If this is a wording clarification with no operational meaning change,")
            print("  add [skip-semantic-check] to the commit message to bypass this check.")
            print()

    # ── Pass B result (informational — never raises exit code) ────────────────
    if prop_changes and not _hatch:
        _snip = lambda s: (s[:90] + "…") if len(s) > 90 else s
        print()
        print(f"  ── Pass B: property description changes ({len(prop_changes)} field(s)) ─────────────")
        print()
        print("  Non-enum field descriptions changed. Verify each is a wording clarification")
        print("  and NOT a semantic contract change (different valid range, units, encoding,")
        print("  or business meaning). A semantic change requires a new versioned event type.")
        print()
        for prop_path, old_desc, new_desc in prop_changes:
            print(f"  ·  {prop_path}")
            print(f"       before : {_snip(old_desc)!r}")
            print(f"       after  : {_snip(new_desc)!r}")
            print()
        print("  If ALL changes are documentation-only: check the PR template's")
        print("  'Event Schema Semantic Evolution' section and proceed.")
        print("  If ANY field's meaning changed: create a .v2 event type.")
        print("  To suppress this notice: add [skip-semantic-check] to the commit message.")
        print()

    if breaking and not _hatch:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
