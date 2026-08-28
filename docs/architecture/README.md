# Architecture diagrams

Standalone Mermaid source files for `ARCHITECTURE.md`. Each `.mmd` file is embedded as a fenced code block in the parent document with a `> Source:` back-reference.

| File | Diagram | Embedded in |
|------|---------|------------|
| [`layer-model.mmd`](mermaid/layer-model.mmd) | Clean Architecture layer graph | ARCHITECTURE.md §Layer model |
| [`package-dependencies.mmd`](mermaid/package-dependencies.mmd) | Go import graph | ARCHITECTURE.md §Package dependency graph |
| [`request-flow.mmd`](mermaid/request-flow.mmd) | Full HTTP request lifecycle | ARCHITECTURE.md §Request flow |
| [`write-flow.mmd`](mermaid/write-flow.mmd) | Transactional write + outbox enqueue | ARCHITECTURE.md §Write flow |
| [`provisioning-flow.mmd`](mermaid/provisioning-flow.mmd) | Keycloak event → user provision | ARCHITECTURE.md §Provisioning flow |
| [`ooo-delegate-flow.mmd`](mermaid/ooo-delegate-flow.mmd) | OOO with delegation (Delegation Service) | ARCHITECTURE.md §OOO with delegation |
| [`signature-flow.mmd`](mermaid/signature-flow.mmd) | Presign → S3 upload → confirm | ARCHITECTURE.md §Signature flow |
| [`cache-strategy.mmd`](mermaid/cache-strategy.mmd) | Cache keys, TTLs, read/write paths | ARCHITECTURE.md §Cache strategy |
| [`event-outbox-flow.mmd`](mermaid/event-outbox-flow.mmd) | Outbox → SNS → SQS → consumer | ARCHITECTURE.md §Event and outbox flow |
| [`observability-stack.mmd`](mermaid/observability-stack.mmd) | OTel + Prometheus + structured logs | ARCHITECTURE.md §Observability stack |
| [`rls-guc-flow.mmd`](mermaid/rls-guc-flow.mmd) | RLS GUC injection per request | ARCHITECTURE.md §Row-Level Security |

To render locally, open any `.mmd` file in a Mermaid-aware IDE (VS Code + Mermaid Preview, IntelliJ + Mermaid plugin) or paste into [mermaid.live](https://mermaid.live).
