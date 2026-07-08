#!/usr/bin/env bash
# Regenerate Swagger docs and fail if committed artifacts are stale.
set -euo pipefail

echo "::group::Regenerate Swagger docs"
make swag
echo "::endgroup::"

if ! git diff --exit-code docs/swagger/; then
  echo "::error file=docs/swagger/swagger.yaml,title=Swagger stale::Swagger generation succeeded, but committed artifacts are stale."
  echo ""
  echo "Swagger docs changed and must be committed:"
  git diff --name-only docs/swagger/ | sed 's/^/ - /'
  echo ""
  echo "Run:"
  echo "  make swag"
  echo "  git add docs/swagger/docs.go docs/swagger/swagger.json docs/swagger/swagger.yaml"
  echo "  git commit -m \"docs: regenerate swagger artifacts\""
  exit 1
fi

echo "  ✔  Swagger artifacts are up to date"
