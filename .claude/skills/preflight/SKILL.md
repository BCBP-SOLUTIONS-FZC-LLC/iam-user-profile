---
name: preflight
description: Run the full local quality gate before pushing (fmt-check, vet, lint, arch-lint, metrics-lint)
disable-model-invocation: true
---

Run these checks in order and stop on first failure, reporting the output of the failed step:

1. `make fmt-check` — verify gofmt formatting (mirrors CI)
2. `make vet` — go vet across all build tags (unit, integration, e2e)
3. `make lint` — golangci-lint across all build tags
4. `make arch-lint` — go-arch-lint layer dependency rules (.go-arch-lint.yml)
5. `make metrics-lint` — observability standard: collector naming, ratification lint, platform-gincommon metricslint, inventory drift

Print a pass/fail line for each step. If a step fails, print its output and stop — do not run subsequent steps. If all five pass, print "All checks passed — branch is ready to push."
