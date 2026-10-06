# Architecture diagrams

Standalone Mermaid source files for `ARCHITECTURE.md`. Each `.mmd` file is embedded **verbatim** as a fenced code block in the parent document with a `> Source:` back-reference — edit the `.mmd`, then copy it into the matching block so the two stay identical.

| File | Diagram | Embedded in |
|------|---------|------------|
| [`layer-model.mmd`](mermaid/layer-model.mmd) | Clean Architecture layer graph (both binaries, adapters, leaf packages incl. `api_spec`), annotated with the `.go-arch-lint.yml` component names | ARCHITECTURE.md §Layer model |
| [`package-dependencies.mmd`](mermaid/package-dependencies.mmd) | Go import graph (module-internal imports as `go list` reports them) | ARCHITECTURE.md §Package dependency graph |
| [`request-flow.mmd`](mermaid/request-flow.mmd) | Full HTTP request lifecycle | ARCHITECTURE.md §Request flow |
| [`write-flow.mmd`](mermaid/write-flow.mmd) | Transactional write (CAS on `record_version`, unpinned retry) + ordered outbox enqueue + post-commit tombstone | ARCHITECTURE.md §Write flow |
| [`provisioning-flow.mmd`](mermaid/provisioning-flow.mmd) | Keycloak event → user provision: `Insert` for a new user (only the inserter emits `UserProvisioned`), stub enrichment under `LockLive` (`UserUpdated`, status never written) | ARCHITECTURE.md §Provisioning flow |
| [`ooo-delegate-flow.mmd`](mermaid/ooo-delegate-flow.mmd) | OOO with delegation (Delegation Service): `LockLive` on the user, delegate `FOR SHARE` + active, future-window scheduling rules, activation sweep, inbound-delegate sweep | ARCHITECTURE.md §OOO with delegation |
| [`signature-flow.mmd`](mermaid/signature-flow.mmd) | Presign (owner-only, 30–900 s expiry) → S3 upload → confirm → Approver read → two-stage GDPR erasure (random-order reconciler) | ARCHITECTURE.md §Signature flow |
| [`cache-strategy.mmd`](mermaid/cache-strategy.mmd) | Cache keys, TTLs, `Fill`/`Refresh`/`Invalidate` (60 s tombstone), batch `MGET` fallback | ARCHITECTURE.md §Cache strategy |
| [`event-outbox-flow.mmd`](mermaid/event-outbox-flow.mmd) | Outbox → SNS → SQS → downstream consumer, plus this service's own inbound consumers (Glue decode, inbox dedup, DLQ forwarding) | ARCHITECTURE.md §Event and outbox flow |
| [`observability-stack.mmd`](mermaid/observability-stack.mmd) | Metrics by emitting library and tier, ServiceMonitor (`honorLabels`), Pushgateway for the CronJob, alerts → runbooks, OTel traces, structured logs (see also [`../observability/`](../observability/README.md)) | ARCHITECTURE.md §Observability stack |
| [`rls-guc-flow.mmd`](mermaid/rls-guc-flow.mmd) | Startup role-posture check, RLS GUC + statement/lock timeout injection per transaction, violation logging (exactly-once 1 m export), sysPool | ARCHITECTURE.md §Row-Level Security |

To render locally, open any `.mmd` file in a Mermaid-aware IDE (VS Code + Mermaid Preview, IntelliJ + Mermaid plugin) or paste into [mermaid.live](https://mermaid.live).
