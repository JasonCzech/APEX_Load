#!/usr/bin/env bash
# Keep go list's export build within the same source budget as the API tests.
# The first pass covers every package. Later passes only need to revisit pkg/api.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/../.."
plan_dir=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/api-lint.XXXXXX")
trap 'rm -rf -- "$plan_dir"' EXIT
go run ./cmd/apitestshards -lint -out "$plan_dir"
target=./...
for overlay in "$plan_dir"/group-*.overlay.json; do
  [[ -f "$overlay" ]] || { echo "No API lint groups produced" >&2; exit 1; }
  echo "Linting $target with ${overlay##*/}"
  GOFLAGS="${GOFLAGS:-} '-gcflags=github.com/jasonczech/apexload/pkg/api=-N -l' '-overlay=$overlay'" \
    golangci-lint run --timeout=30m "$target"
  target=./pkg/api
done
