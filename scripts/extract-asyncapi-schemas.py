#!/usr/bin/env python3
"""
Derive internal/eventschema/*.json from api/asyncapi.yaml.

asyncapi.yaml is the authoritative event contract. This script extracts each
payload schema from it and writes the producer-side JSON Schema validation
files that are embedded into the service binary via //go:embed.

The extraction applies three transformations:

  1. Strip documentation keywords (description, example, examples, $comment)
     so validation files contain only machine-actionable constraints. These
     fields live in asyncapi.yaml where human readers see them.

  2. Add producer-side strictness not appropriate for the consumer contract:
       $schema              — draft-07 URI, required by check-jsonschema and
                              the santhosh-tekuri/jsonschema/v6 compiler
       title                — schema name for Glue registry labelling
       additionalProperties — false: reject unknown fields at the producer;
                              consumers should tolerate extra fields (Postel's law),
                              but the producer should never emit undeclared ones
       uniqueItems          — true on any array whose items carry an enum;
                              duplicate enum values in a payload are a bug

  3. Produce deterministic output so `git diff` is a reliable sync check.

Usage
-----
  # Update files (run after editing api/asyncapi.yaml):
  python3 scripts/extract-asyncapi-schemas.py

  # Check-only (used in CI — exits 1 if files would change):
  python3 scripts/extract-asyncapi-schemas.py --check

Makefile target: make extract-schemas
"""
import copy
import json
import sys

try:
    import yaml
except ImportError:
    print("pyyaml is required: pip install pyyaml", file=sys.stderr)
    sys.exit(1)

SCHEMA_DIR = "internal/eventschema"


def event_type_to_schema_name(event_type):
    """
    Derive the asyncapi.yaml component schema name from the event-type slug.

    Convention: dot-separated words, each word capitalised, 'Payload' appended.
      user.provisioned          → UserProvisionedPayload
      user.updated              → UserUpdatedPayload
      user.availability.changed → UserAvailabilityChangedPayload
      user.deleted              → UserDeletedPayload

    A new event type only requires creating the *.json file with the correct
    asyncapi.yaml component schema entry — no list to update anywhere.
    """
    return "".join(word.capitalize() for word in event_type.split(".")) + "Payload"


def discover_schema_map(schema_dir=SCHEMA_DIR):
    """
    Return [(event_type, asyncapi_schema_name), ...] sorted by event_type,
    discovered from *.json files in schema_dir.
    """
    import os

    result = []
    for fname in sorted(os.listdir(schema_dir)):
        if fname.endswith(".json"):
            event_type = fname[: -len(".json")]
            result.append((event_type, event_type_to_schema_name(event_type)))
    return result

# Keywords that carry validation semantics — all others are stripped.
VALIDATION_KEYWORDS = frozenset({
    "$schema", "title", "type", "format", "enum", "const",
    "items", "prefixItems", "contains",
    "required", "properties", "patternProperties", "additionalProperties",
    "uniqueItems", "minItems", "maxItems",
    "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum",
    "minLength", "maxLength", "pattern",
    "allOf", "anyOf", "oneOf", "not",
    "$ref", "$defs", "definitions",
})

# Keywords whose dict values are maps of NAME → schema (not keyword → value).
# The keys are property names or pattern strings — not schema keywords — so the
# keyword filter must NOT be applied to them; only their values (the sub-schemas)
# should be recursively stripped.
_SCHEMA_MAP_KEYWORDS = frozenset({"properties", "patternProperties", "$defs", "definitions"})

# Keywords whose list values are schema objects (allOf, anyOf, etc.)
_SCHEMA_LIST_KEYWORDS = frozenset({"allOf", "anyOf", "oneOf", "prefixItems"})


def strip_docs(node, _is_schema=True):
    """
    Recursively remove documentation-only keywords from a schema node.

    At schema-object level (_is_schema=True): only keep keys in VALIDATION_KEYWORDS.
    Inside a schema-map (properties/patternProperties/$defs): the keys are names,
    not keywords — keep all of them and recurse into each value as a schema.
    """
    if isinstance(node, dict):
        result = {}
        for k, v in node.items():
            if _is_schema and k not in VALIDATION_KEYWORDS:
                continue  # strip description, example, examples, $comment, …
            if k in _SCHEMA_MAP_KEYWORDS:
                # v is {name: schema_object, …} — filter keyword from each value
                result[k] = {name: strip_docs(sub) for name, sub in v.items()}
            elif k in _SCHEMA_LIST_KEYWORDS:
                result[k] = [strip_docs(item) for item in v]
            else:
                result[k] = strip_docs(v)
        return result
    if isinstance(node, list):
        return [strip_docs(item) for item in node]
    return node


def apply_producer_constraints(schema):
    """
    Add uniqueItems: true to array properties whose items carry an enum.
    Duplicate enum values in a producer payload are invariably a bug.
    """
    for prop in schema.get("properties", {}).values():
        if prop.get("type") == "array" and "enum" in prop.get("items", {}):
            prop["uniqueItems"] = True
    return schema


def build_schema(asyncapi_schema, schema_name):
    """
    Return a fully-formed draft-07 JSON Schema dict from an asyncapi payload schema.
    Key order is canonical: $schema, title, type, required, additionalProperties, properties.
    """
    cleaned = strip_docs(copy.deepcopy(asyncapi_schema))

    out = {
        "$schema": "http://json-schema.org/draft-07/schema#",
        "title":   schema_name,
        "type":    cleaned.pop("type"),
    }
    if "required" in cleaned:
        out["required"] = cleaned.pop("required")
    out["additionalProperties"] = False
    out["properties"] = cleaned.pop("properties", {})
    # Carry any remaining validation keywords (allOf, anyOf, etc.)
    out.update(cleaned)

    apply_producer_constraints(out)
    return out


def to_json(obj):
    return json.dumps(obj, indent=2, ensure_ascii=False) + "\n"


def main():
    check_mode = "--check" in sys.argv

    with open("api/asyncapi.yaml") as f:
        spec = yaml.safe_load(f)

    schema_map = discover_schema_map()

    drifted = []
    for event_type, schema_name in schema_map:
        asyncapi_schema = spec["components"]["schemas"][schema_name]
        output = build_schema(asyncapi_schema, schema_name)
        content = to_json(output)
        path = f"internal/eventschema/{event_type}.json"

        if check_mode:
            try:
                with open(path) as f:
                    existing = f.read()
            except FileNotFoundError:
                existing = ""
            if existing != content:
                drifted.append(path)
                print(f"  DRIFT  {path}", file=sys.stderr)
            else:
                print(f"  ok     {path}")
        else:
            with open(path, "w") as f:
                f.write(content)
            print(f"  wrote  {path}")

    if drifted:
        print(
            "\nSchema files are out of sync with api/asyncapi.yaml.\n"
            "Run:  python3 scripts/extract-asyncapi-schemas.py\n"
            "Then: git add internal/eventschema/ && git commit",
            file=sys.stderr,
        )
        sys.exit(1)


if __name__ == "__main__":
    main()
