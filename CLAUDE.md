# Schema Governance Migration

This file governs how Claude should approach schema governance work in this repository.
Read it before touching anything in `scripts/`, `.github/workflows/schema-registry.yml`,
or any file related to Glue, CloudWatch, or event schema validation.

---

## Status

`scripts/` and `.github/workflows/schema-registry.yml` are in active migration to a shared
platform tool. The permanent home for all schema governance logic is:

```
github.com/BCBP-SOLUTIONS-FZC-LLC/platform-schemagov
  schemagov/core/       — pure validation and classification logic (no I/O, no AWS)
  schemagov/adapters/   — AWS + filesystem I/O (boto3, git, filesystem)
  schemagov/cli/        — CLI commands exposed as `schema-gov`
```

**Claude's role in this area: extract logic out, never add more in.**

When asked to add, extend, or fix schema governance behavior, the answer is always:
implement it in `platform-schemagov`, expose it as a CLI command, call it from the workflow
via `docker run schema-gov <command>`.

---

## Migration Status

### Scripts already replaced — safe to delete

| Script | Replaced by |
|---|---|
| `scripts/check-schema-lifecycle.py` | `schema-gov validate` (Pass 4) |
| `scripts/check-enum-semantics.py` | `schema-gov validate` (Pass 3) |
| `scripts/diff-glue-schemas.py` | `schema-gov diff` |
| `scripts/check-event-usage.py` | `schema-gov usage-check` |
| `scripts/check-usage-lifecycle-bridge.py` | `schema-gov enforce-lifecycle` |
| `scripts/register-glue-schemas.sh` | `schema-gov register` |
| `scripts/emit-schema-metrics.sh` | `schema-gov metrics` |
| `scripts/extract-asyncapi-schemas.py` | `schema-gov extract` |
| `scripts/update-schema-changelog.py` | `schema-gov changelog` |

These scripts must not be modified. If a bug is found in one of them, fix it in the
corresponding `platform-schemagov` module and update the CLI command — do not patch
the script.

### Service tooling — not schema governance, keep as-is

`scripts/init-localstack.sh`, `scripts/init-db.sql`,
`scripts/patch-swagger-extensions.py`, `scripts/merge_coverage.py` are local dev and
build tooling, not governance logic. They are not subject to this migration.

---

## Rules

### Do

- Implement new governance behavior in `platform-schemagov` and call it from the workflow
- Delete scripts from `scripts/` once their CLI replacement is confirmed working in CI
- When a script has a bug, fix the `platform-schemagov` module — not the script
- If `schema-gov` is missing a command you need, say so explicitly and implement the
  command in `platform-schemagov` before wiring it into the workflow

### Do Not

- Add new files to `scripts/` for governance logic
- Modify any script listed as "already replaced" above
- Add `pip install`, `python3 -c`, or inline Python governance logic to the workflow
- Add new `aws` CLI commands or `jq` pipelines inside workflow `run:` blocks
- Increase bash complexity in `scripts/*.sh` — those files are frozen pending deletion
- Copy validation logic from one place to another — if it exists in `platform-schemagov`,
  call it from there
- Add new bash functions to the workflow to work around a missing CLI command

---

## Adding New Governance Behavior

When governance logic is needed that `schema-gov` does not yet support, follow this
sequence. Do not skip steps.

**1. Core module** — pure logic, no side effects

```python
# platform-schemagov/schemagov/core/your_module.py
from dataclasses import dataclass, field

@dataclass
class YourResult:
    errors: list[str] = field(default_factory=list)
    warnings: list[str] = field(default_factory=list)

def check_something(spec: dict, ...) -> YourResult:
    result = YourResult()
    # no print(), no sys.exit(), no open(), no boto3
    return result
```

**2. Adapter** — I/O and AWS, injected client for testability

```python
# platform-schemagov/schemagov/adapters/your_adapter.py
class YourAdapter:
    def __init__(self, client):  # boto3 client injected by caller
        self._client = client

    def fetch_something(self, ...) -> dict:
        # returns structured data, never raw boto3 responses
        # raises exceptions on failure, never prints
```

**3. CLI command** — owns all output and exit codes

```python
# platform-schemagov/schemagov/cli/commands/your_command.py
from schemagov.core.your_module import check_something
from schemagov.cli.output import ok, err, gha_error

def add_parser(subparsers) -> None:
    p = subparsers.add_parser("your-command", ...)
    p.add_argument("--asyncapi", ...)

def run(args) -> int:
    result = check_something(spec, ...)       # pure core call
    for e in result.errors:
        err(e); gha_error("Title", e)
    return 1 if result.errors else 0          # caller sets exit code
```

Register the command in `platform-schemagov/schemagov/cli/main.py`.

**4. Workflow step** — call via docker run

```yaml
- name: Your governance step
  run: |
    docker run --rm \
      -v "${{ github.workspace }}":/workspace \
      -v "${{ runner.temp }}":/tmp \
      -e AWS_ACCESS_KEY_ID -e AWS_SECRET_ACCESS_KEY -e AWS_SESSION_TOKEN \
      -e AWS_REGION="${{ vars.AWS_REGION }}" \
      -e GITHUB_ACTIONS \
      "${{ env.SCHEMA_GOV_IMAGE }}" your-command \
      --asyncapi api/asyncapi.yaml
```

**5. Delete the old script** — if this replaces something in `scripts/`, remove it.

---

## Extraction Guidance

When asked to convert an existing `scripts/` file into a `platform-schemagov` module:

| Original pattern | Target pattern |
|---|---|
| `argparse` / `sys.argv` | Remove — CLI layer owns argument parsing |
| `print(...)` | Remove — CLI layer owns output via `cli/output.py` |
| `sys.exit(1)` | Remove — return a result object with `errors: list[str]` |
| `open(path)` / `json.load` | Remove — caller passes parsed dicts |
| `boto3.client(...)` inline | Remove — adapter receives client in `__init__` |
| `subprocess.run(["git", ...])` | Move to `adapters/git.py`, pass result as parameter |
| Inline counters mutated in a loop | Replace with `summarise(results)` post-loop |
| `exit 0` / `exit 1` in bash | Replace with return value inspection in CLI command |

The core module must be testable without Docker, AWS credentials, or filesystem access.

---

## Anti-patterns

These indicate the migration is moving in the wrong direction:

```bash
# ✘  pip install in the workflow — the image has all deps
pip install boto3 check-jsonschema pyyaml

# ✘  inline Python in the workflow
python3 - <<'EOF'
import yaml; spec = yaml.safe_load(open("api/asyncapi.yaml"))
# ... new governance logic ...
EOF

# ✘  new aws CLI command added to a workflow run: block
aws glue list-schemas --registry-id "RegistryName=${REGISTRY_NAME}" ...

# ✘  new file added to scripts/
scripts/check-new-lifecycle-rule.py

# ✘  modifying a script that has already been extracted
# (scripts/check-schema-lifecycle.py  ← DO NOT TOUCH, delete it)

# ✘  calling a replaced script instead of the CLI
python3 scripts/check-schema-lifecycle.py api/asyncapi.yaml
# correct:
docker run ... "$SCHEMA_GOV_IMAGE" validate --asyncapi api/asyncapi.yaml

# ✘  keeping a fully replaced script "just in case"
# delete it — dead scripts cause confusion in future sessions
```

---

## Docker Run Reference

All `schema-gov` commands share this base invocation. AWS credentials are forwarded
automatically from the runner environment after `configure-aws-credentials` runs.

```yaml
env:
  SCHEMA_GOV_IMAGE: ghcr.io/bcbp-solutions-fzc-llc/platform-schemagov:0.4
```

```bash
docker run --rm \
  -v "${{ github.workspace }}":/workspace \    # repo root → /workspace
  -v "${{ runner.temp }}":/tmp \               # metric JSON files shared between steps
  -e AWS_ACCESS_KEY_ID \
  -e AWS_SECRET_ACCESS_KEY \
  -e AWS_SESSION_TOKEN \
  -e AWS_REGION="${{ vars.AWS_REGION }}" \
  -e GITHUB_ACTIONS \                          # enables ::error:: / ::warning:: annotations
  "${{ env.SCHEMA_GOV_IMAGE }}" <command> [flags]
```

| Command | Fatal on failure | AWS required |
|---|---|---|
| `validate --asyncapi F --schema-dir D` | Yes | No — omit credential env vars |
| `diff --current F --proposed F --schema-name N` | Yes | No |
| `usage-check --source prometheus --prometheus-url URL ...` | No (always exits 0) | No |
| `usage-check --source disabled` | No (always exits 0) | No |
| `enforce-lifecycle --usage-file F --asyncapi F` | Yes | No |
| `register --registry R --schema-dir D` | Yes | Yes |
| `metrics --registry R --env E ...` | No (always exits 0) | Yes |

`usage-check` source selection: set `PROMETHEUS_URL` variable to use Prometheus (no AWS
credentials needed); leave it unset to use `--source disabled` (lifecycle enforcement is
skipped). CloudWatch (`--source cloudwatch --namespace NS ...`) is a supported `schema-gov`
flag but is deliberately not wired into this repo's workflow — CloudWatch usage metrics and
the `USAGE_METRIC_NAMESPACE` variable were dropped in favor of Prometheus-only.

The image is built and published from `platform-schemagov` CI. Pin to a digest for
production stability; use `:latest` for development.
