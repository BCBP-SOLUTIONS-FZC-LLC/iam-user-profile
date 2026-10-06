#!/usr/bin/env python3
"""
Inject x-rateLimit and x-events extensions into the three generated swagger
files after `make swag` runs.  Swaggo does not support top-level extensions
via annotations, so this script is the single source of truth for them.

Run: python3 scripts/patch-swagger-extensions.py
     (the Makefile swag target calls this automatically)

Idempotent: existing extensions are replaced in-place, not duplicated.
"""

import json
import sys
from pathlib import Path

ROOT = Path(__file__).parent.parent

# ---------------------------------------------------------------------------
# Extension definitions — edit here, re-run `make swag` to propagate
# ---------------------------------------------------------------------------

X_RATE_LIMIT = {
    "default": "100 req/min",
    "burst": 5,
    "scope": "per-process (shared across connections on the same replica)",
    "headers": {
        "X-RateLimit-Limit": "Maximum requests per burst window",
        "X-RateLimit-Remaining": "Remaining requests in the current window",
        "X-RateLimit-Reset": "Unix timestamp when the limit fully resets",
    },
    "notes": (
        "POST /users/batch enforces an additional 20 req/s token-bucket limit "
        "per process. Rate-limited requests return HTTP 429."
    ),
}

X_EVENTS = {
    "topic": "iam-user-events",
    "transport": "AWS SNS → SQS (fan-out via subscription filter on event_type MessageAttribute)",
    "wireFormat": "18-byte AWS Glue header + JSON payload (see api/asyncapi.yaml for full schema)",
    "filterAttribute": "event_type",
    "seeAlso": "api/asyncapi.yaml",
    "envelope": {
        "id": "uuid — event_id (RFC 4122 UUID v7, time-ordered, 128-bit, monotonically ordered at publish time; use as idempotency key and primary sort key)",
        "type": "string (event type — see events[].type)",
        "subject": "uuid (user_id this event is about)",
        "source": "string (always 'iam-user-profile')",
        "tenant_id": "uuid",
        "time": "date-time (emitted_at — UTC time envelope was created; use for ordering and replay windowing; CloudEvents 'time' field)",
        "actor": "string (user_id of the authenticated caller, or 'iam-system' for background workers)",
        "trace_id": "string (OTel W3C trace ID — links event to originating request across all services; omitted for background workers)",
        "correlation_id": "string (OTel span ID of the producing handler — use with trace_id to pin the exact span; omitted for background workers)",
        "specversion": "string (always '1' — message format semantic version; CloudEvents 'specversion' field)",
        "dataschema": "uuid (Glue schema version UUID — omitted when NoopCodec is active; CloudEvents 'dataschema' field)",
        "ip_address": "string (client IP — available via platform-events WithIPAddress; NOT set by this service — GDPR)",
        "user_agent": "string (HTTP User-Agent — available via platform-events WithUserAgent; NOT set by this service — GDPR)",
    },
    "replayGuidance": {
        "delivery": "at-least-once — SNS → SQS guarantees at-least-once delivery; duplicate messages will occur",
        "idempotency": "Consumers MUST use envelope.id (RFC 4122 UUID v7) as an idempotency key — record processed IDs before committing side-effects and discard any message whose id has already been processed",
        "ordering": "No global ordering guarantee across subjects. Within a subject (user_id): use envelope.id (RFC 4122 UUID v7, time-ordered, 128-bit — monotonically ordered by creation time) as the primary sort key; use envelope.time as a human-readable secondary tiebreaker. If a stored id > incoming id for the same subject, the incoming message is stale — discard it.",
        "replay": {
            "1_dlq_redrive": "SQS DLQ redrive (broker-level, recent failures only) — move failed messages back via SQS StartMessageMoveTask API; covers delivery/processing failures within the SQS retention window (default 4 days)",
            "2_outbox_replay": "Outbox-based replay (within 7-day retention window) — contact the IAM team with scope (id, subject, event_type + time range); they re-enqueue from the outbox with new ids so consumer idempotency keys are not bypassed",
            "3_rest_backfill": "State-based backfill (recommended for new consumers or full recovery) — bootstrap from GET /internal/users?tenant_id={id} or GET /users/{id} snapshots, then subscribe to future events; no synthetic events are published during backfill",
            "4_no_event_store": "No event store / time-travel — arbitrary historical replay is not supported; consumers requiring durable event history should archive received events in their own store (e.g. S3 + Athena)",
        },
        "seeAlso": "api/asyncapi.yaml — full ordering, idempotency, DLQ, and replay guidance in the iam-user-events channel description",
    },
    "events": [
        {
            "type": "UserProvisioned",
            "trigger": "POST /internal/users — first-time user row creation",
            "payload": {
                "user_id": "uuid",
                "email": "string",
                "username": "string (omitempty)",
                "source": "string (keycloak | manual)",
                "created_at": "date-time",
            },
            "consumers": [
                {"queue": "user-audit-q", "dlq": "user-audit-q-dlq", "service": "Audit Log Service", "filter": "all event types"},
            ],
        },
        {
            "type": "UserUpdated",
            "trigger": "PATCH /users/{id} or PATCH /internal/users/{id} — any profile field changed",
            "payload": {
                "user_id": "uuid",
                "changed_fields": (
                    "array — values: display_name, job_title, timezone, locale, phone, credentials, "
                    "email, username, signature_key, signature_image_hash, preferred_model, "
                    "writing_tone, templates, context_documents, notification_preferences"
                ),
                "email": "string (omitempty — present only when changed_fields contains email)",
            },
            "consumers": [
                {"queue": "user-audit-q", "dlq": "user-audit-q-dlq", "service": "Audit Log Service", "filter": "all event types"},
                {"queue": "user-authz-q", "dlq": "user-authz-q-dlq", "service": "AuthZ Enrichment", "filter": "event_type IN [UserUpdated, UserAvailabilityChanged, UserDeleted]"},
            ],
        },
        {
            "type": "UserStatusChanged",
            "trigger": (
                "PATCH /internal/users/{id} with a status change (active <-> disabled; alongside UserUpdated) "
                "or DELETE /internal/users/{id} (-> deleted; alongside UserDeleted, also per user of a TenantOffboarded scrub)"
            ),
            "payload": {
                "user_id": "uuid",
                "previous_status": "active | disabled | deleted",
                "new_status": "active | disabled | deleted",
            },
            "consumers": [
                {"queue": "user-audit-q", "dlq": "user-audit-q-dlq", "service": "Audit Log Service", "filter": "all event types"},
                {"queue": "delegation-cascade-q", "dlq": "delegation-cascade-q-dlq", "service": "Delegation Service", "filter": "event_type IN [UserStatusChanged] — acts on new_status=disabled"},
            ],
        },
        {
            "type": "UserAvailabilityChanged",
            "trigger": "PUT /users/{id}/availability — availability status or OOO window changed",
            "payload": {
                "user_id": "uuid",
                "status": "available | busy | ooo",
                "ooo_from": "date-time (omitempty)",
                "ooo_until": "date-time (omitempty)",
                "delegate_user_id": "uuid (omitempty)",
            },
            "consumers": [
                {"queue": "user-audit-q", "dlq": "user-audit-q-dlq", "service": "Audit Log Service", "filter": "all event types"},
                {"queue": "user-authz-q", "dlq": "user-authz-q-dlq", "service": "AuthZ Enrichment", "filter": "event_type IN [UserUpdated, UserAvailabilityChanged, UserDeleted]"},
                {"queue": "user-wf-q", "dlq": "user-wf-q-dlq", "service": "Workflow Service", "filter": "event_type IN [UserAvailabilityChanged, UserDeleted]"},
            ],
        },
        {
            "type": "UserDeleted",
            "trigger": "DELETE /internal/users/{id} — user soft-deleted",
            "payload": {
                "user_id": "uuid",
                "deleted_at": "date-time",
            },
            "consumers": [
                {"queue": "user-audit-q", "dlq": "user-audit-q-dlq", "service": "Audit Log Service", "filter": "all event types"},
                {"queue": "user-authz-q", "dlq": "user-authz-q-dlq", "service": "AuthZ Enrichment", "filter": "event_type IN [UserUpdated, UserAvailabilityChanged, UserDeleted]"},
                {"queue": "user-wf-q", "dlq": "user-wf-q-dlq", "service": "Workflow Service", "filter": "event_type IN [UserAvailabilityChanged, UserDeleted]"},
            ],
        },
    ],
}

EXTENSIONS = {
    "x-rateLimit": X_RATE_LIMIT,
    "x-events": X_EVENTS,
}

# ---------------------------------------------------------------------------
# Patch swagger.json
# ---------------------------------------------------------------------------

def patch_json(path: Path) -> None:
    spec = json.loads(path.read_text())
    # Remove stale copies first (idempotent)
    for key in EXTENSIONS:
        spec.pop(key, None)
    # Insert after "swagger" key by rebuilding the dict with desired order
    ordered = {"swagger": spec.pop("swagger")}
    ordered.update(EXTENSIONS)
    ordered.update(spec)
    path.write_text(json.dumps(ordered, indent=4, ensure_ascii=False) + "\n")
    print(f"  patched {path.relative_to(ROOT)}")


# ---------------------------------------------------------------------------
# Patch swagger.yaml  (simple line-based insertion — avoids PyYAML dep)
# ---------------------------------------------------------------------------

def _ext_as_yaml(data, indent: int = 0) -> list[str]:
    """Minimal YAML serialiser for the extension structures (no aliases, no anchors)."""
    lines = []
    pad = " " * indent
    if isinstance(data, dict):
        for k, v in data.items():
            if isinstance(v, (dict, list)):
                lines.append(f"{pad}{k}:")
                lines.extend(_ext_as_yaml(v, indent + 2))
            else:
                lines.append(f"{pad}{k}: {_yaml_scalar(v)}")
    elif isinstance(data, list):
        for item in data:
            if isinstance(item, dict):
                first = True
                for k, v in item.items():
                    bullet = "- " if first else "  "
                    first = False
                    if isinstance(v, (dict, list)):
                        lines.append(f"{pad}{bullet}{k}:")
                        lines.extend(_ext_as_yaml(v, indent + 4))
                    else:
                        lines.append(f"{pad}{bullet}{k}: {_yaml_scalar(v)}")
            else:
                lines.append(f"{pad}- {_yaml_scalar(item)}")
    return lines


def _yaml_scalar(v) -> str:
    if isinstance(v, bool):
        return "true" if v else "false"
    if isinstance(v, (int, float)):
        return str(v)
    # Quote strings that contain special YAML characters
    needs_quote = any(c in str(v) for c in (':', '#', '[', ']', '{', '}', '&', '*', '!', '|', '>', "'", '"', '%', '@', '`', '\n'))
    if needs_quote:
        escaped = str(v).replace('"', '\\"')
        return f'"{escaped}"'
    return str(v)


def patch_yaml(path: Path) -> None:
    lines = path.read_text().splitlines()
    # Remove existing extension blocks (lines starting with "x-rateLimit:" or "x-events:")
    ext_keys = {f"{k}:" for k in EXTENSIONS}
    cleaned: list[str] = []
    skip = False
    for line in lines:
        stripped = line.lstrip()
        if any(stripped.startswith(k) for k in ext_keys):
            skip = True
        elif skip and (stripped == "" or not line.startswith(" ")):
            skip = False
        if not skip:
            cleaned.append(line)

    # Find the "swagger: " line and insert extensions after it
    insert_at = next(
        (i for i, l in enumerate(cleaned) if l.startswith("swagger:")), len(cleaned)
    )
    insert_at += 1  # insert after the swagger: line

    ext_lines: list[str] = []
    for key, val in EXTENSIONS.items():
        ext_lines.append(f"{key}:")
        ext_lines.extend(_ext_as_yaml(val, indent=2))

    result = cleaned[:insert_at] + ext_lines + cleaned[insert_at:]
    path.write_text("\n".join(result) + "\n")
    print(f"  patched {path.relative_to(ROOT)}")


# ---------------------------------------------------------------------------
# Patch docs.go  (JSON is embedded as a raw template string)
# ---------------------------------------------------------------------------

def patch_docs_go(path: Path) -> None:
    text = path.read_text()
    anchor = '"swagger": "2.0",'
    if anchor not in text:
        print(f"  WARN: anchor not found in {path.relative_to(ROOT)}, skipping", file=sys.stderr)
        return

    # Build the JSON fragment to inject (4-space indent matching swaggo output)
    ext_json = json.dumps(EXTENSIONS, indent=4, ensure_ascii=False)
    # Indent each line by 4 spaces to match the docTemplate indentation
    ext_lines = []
    for line in ext_json.splitlines()[1:-1]:  # strip outer { }
        ext_lines.append("    " + line)
    ext_fragment = "\n".join(ext_lines) + ","

    # Remove any previously injected extensions block
    marker_start = '    "x-rateLimit"'
    marker_end_candidates = ['    "info":', '    "host":', '    "basePath":']
    lines = text.splitlines()
    cleaned_lines: list[str] = []
    in_ext = False
    for line in lines:
        if any(line.startswith(m) for m in [f'    "x-{k.split("-", 1)[-1]}"' for k in EXTENSIONS] + ['    "x-rateLimit"', '    "x-events"']):
            in_ext = True
        elif in_ext and any(line.startswith(m) for m in marker_end_candidates):
            in_ext = False
        if not in_ext:
            cleaned_lines.append(line)

    cleaned = "\n".join(cleaned_lines)

    # Insert after the swagger anchor
    patched = cleaned.replace(
        f'    {anchor}',
        f'    {anchor}\n{ext_fragment}',
        1,
    )
    if not patched.endswith("\n"):
        patched += "\n"
    path.write_text(patched)
    print(f"  patched {path.relative_to(ROOT)}")


# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------

if __name__ == "__main__":
    print("Patching swagger extensions...")
    patch_json(ROOT / "docs/swagger/swagger.json")
    patch_yaml(ROOT / "docs/swagger/swagger.yaml")
    patch_docs_go(ROOT / "docs/swagger/docs.go")
    print("Done.")
