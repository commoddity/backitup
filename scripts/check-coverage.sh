#!/usr/bin/env bash
# Fails when statement coverage across the module is below the given percent.
set -euo pipefail

min="${1:-60}"
profile="$(mktemp)"
trap 'rm -f "${profile}"' EXIT

go test ./... -coverpkg=./... -coverprofile="${profile}" -covermode=atomic >/dev/null
total="$(go tool cover -func="${profile}" | awk '/^total:/ { gsub("%", "", $3); print $3 }')"
awk -v total="${total}" -v min="${min}" 'BEGIN {
  if (total+0 < min+0) {
    printf "coverage %.1f%% is below %s%%\n", total, min
    exit 1
  }
  printf "coverage %.1f%%\n", total
}'
