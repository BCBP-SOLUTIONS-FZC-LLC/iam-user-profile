#!/usr/bin/env bash
# Copy this service's produced-event schema files into DEST, renamed to
# their PascalCase Glue schema name.
#
# schema-gov names each schema after its FILE STEM (usage-check, diff and
# register alike), but internal/eventschema/*.json are snake_case
# (user_provisioned.json, ...) while GlueCodec resolves the PascalCase
# event-type constants (UserProvisioned, ...) and the asyncapi message names
# / EventType metric label are PascalCase too. Registering the raw directory
# would create snake_case schemas the service never looks up (every pod would
# fail startup: NewGlueCodec "isn't registered yet"), diff would always see
# "first registration", and lifecycle enforcement would never match an
# event. schema-registry.yml's usage-check/diff/register steps and
# `make schema-register`/`make schema-verify` therefore all read this staged
# copy; only validate reads internal/eventschema directly.
#
# internal/eventschema also holds CONSUMED schemas (DelegationEnded from
# iam-delegation, TenantOffboarded from iam-realm-provisioner) — kept for
# validate's Pass 7 coverage and consumer-side validation. They are skipped
# by name so they are never registered in this service's registry; any file
# that is neither mapped nor listed as consumed fails the script, so a new
# schema can't slip through unregistered.
#
# A `case` statement (not a bash 4+ associative array) keeps this runnable
# under macOS's default /bin/bash 3.2 via make. A new schema needs one line.
#
# Usage: stage-produced-event-schemas.sh DEST
set -euo pipefail

DEST="${1:?destination directory required}"
SRC="${SCHEMA_SRC:-internal/eventschema}"

name_for() {
  case "$1" in
    # consumed (owned + registered by their producers) — never staged
    delegation_ended|tenant_offboarded) echo CONSUMED ;;
    user_provisioned)                   echo UserProvisioned ;;
    user_updated)                       echo UserUpdated ;;
    user_status_changed)                echo UserStatusChanged ;;
    user_availability_changed)          echo UserAvailabilityChanged ;;
    user_deleted)                       echo UserDeleted ;;
    *)                                  echo "" ;;
  esac
}

mkdir -p "$DEST"

shopt -s nullglob
copied=0
for file in "$SRC"/*.json; do
  stem=$(basename "$file" .json)
  name=$(name_for "$stem")
  if [ -z "$name" ]; then
    echo "no Glue name mapped for $file — add it to name_for in $0 (or to its consumed list)" >&2
    exit 1
  fi
  [ "$name" = CONSUMED ] && continue
  cp "$file" "$DEST/${name}.json"
  copied=$((copied + 1))
done

if [ "$copied" -eq 0 ]; then
  echo "no produced schemas staged into $DEST" >&2
  exit 1
fi
echo "staged $copied produced schema(s) into $DEST"
