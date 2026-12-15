#!/usr/bin/env bash
# Runs the embedded dashboard and real Entra controller routes with a local,
# test-only OIDC provider.
set -euo pipefail
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$repo_root"
port="${APEXLOAD_E2E_PORT:-18083}"
base_url="https://127.0.0.1:${port}"
fixture_dir="$(mktemp -d "${TMPDIR:-/tmp}/apexload-entra-e2e.XXXXXX")"
fixture_pid=""
cleanup() {
  if [[ -n "$fixture_pid" ]]; then
    kill "$fixture_pid" 2>/dev/null || true
    wait "$fixture_pid" 2>/dev/null || true
  fi
  rm -rf "$fixture_dir"
}
trap cleanup EXIT
if ! test -f pkg/api/static/index.html; then
  echo "Build the embedded dashboard before running this profile." >&2
  exit 1
fi
if curl -ksf --max-time 1 "$base_url/api/v1/auth/me" >/dev/null; then
  echo "Entra fixture port is already occupied." >&2
  exit 1
fi
# Compile only the test group that owns the fixture: all of pkg/api's tests
# at once need more memory than a hosted runner has.
scripts/ci/go-test-api.sh --binary-for TestEntraBrowserFixture --output "$fixture_dir/api-test"
APEXLOAD_ENTRA_BROWSER_FIXTURE_ADDR="127.0.0.1:${port}" "$fixture_dir/api-test" -test.run '^TestEntraBrowserFixture$' -test.v >"$fixture_dir/fixture.log" 2>&1 &
fixture_pid=$!
ready=false
for ((attempt=0; attempt<100; attempt++)); do
  if ! kill -0 "$fixture_pid" 2>/dev/null; then break; fi
  if grep -Fq "Entra browser fixture ready at $base_url" "$fixture_dir/fixture.log" &&
     curl -ksf --max-time 1 "$base_url/api/v1/auth/me" | grep -q '"provider":"entra"'; then
    ready=true
    break
  fi
  sleep 0.2
done
if [[ "$ready" != true ]]; then
  cat "$fixture_dir/fixture.log" >&2
  exit 1
fi
cd dashboard
export APEXLOAD_E2E_PROFILE=oidc-entra APEXLOAD_E2E_BASE_URL="$base_url"
./node_modules/.bin/playwright test "$@"
