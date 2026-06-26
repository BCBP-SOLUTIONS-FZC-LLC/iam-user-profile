#!/usr/bin/env bash
# Copies the built binary to a versioned release asset name and writes its checksum.
# Naming convention: iam-user-profile_{version}_{os}_{arch}[.exe]
set -euo pipefail

: "${RELEASE_TAG:?RELEASE_TAG is required}"

test -f bin/iam-user-profile || {
  echo "::error file=bin/iam-user-profile::Release binary missing"
  exit 1
}

GOOS=$(go env GOOS)
GOARCH=$(go env GOARCH)
EXT=""
[ "${GOOS}" = "windows" ] && EXT=".exe"
ASSET_NAME="iam-user-profile_${RELEASE_TAG}_${GOOS}_${GOARCH}${EXT}"

cp bin/iam-user-profile "${ASSET_NAME}"
chmod +x "${ASSET_NAME}"
sha256sum "${ASSET_NAME}" > "${ASSET_NAME}.sha256"

echo "  ✔  prepared release asset ${ASSET_NAME}"
echo "${ASSET_NAME}" > release-asset.name
