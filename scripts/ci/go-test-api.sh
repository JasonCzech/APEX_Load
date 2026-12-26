#!/usr/bin/env bash
# Run pkg/api's tests in compile groups that fit a hosted runner.
#
#   scripts/ci/go-test-api.sh [--lane I/N] [--run REGEXP] [--tags TAGS] [go test flags...]
#   scripts/ci/go-test-api.sh --binary-for TEST --output PATH [--tags TAGS] [go test flags...]
#
# Compiling pkg/api with all of its tests peaks near 20 GB, above a 16 GB
# hosted runner. cmd/apitestshards picks the tests, splits them into groups and
# writes, per group, a `go test -overlay` that leaves out every test file the
# group does not use; a group compiles in about 9-13 GB. Every selected test is
# in exactly one group and each group runs only its own tests, so each test
# runs once.
#
#   --lane I/N        run the I-th (1-based) of N even slices of all tests,
#                     planned as at least APITEST_GROUPS groups (default 8),
#                     more if a group's test source would pass the planner's cap
#   --run REGEXP      only tests whose name matches (go test -run syntax,
#                     top-level tests only), in as few groups as fit; fails
#                     when none does, or when the build leaves out all that do
#                     (a test behind a tag that --tags does not give)
#   --tags TAGS       build tags for go test (postgres_integration, ...)
#   --binary-for TEST compile the test binary holding TEST to --output
#
# Remaining arguments go to go test unchanged (not -run or -tags). A plain
# `go test ./pkg/api` still builds and runs everything.
set -euo pipefail

repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
cd "${repo_root}"

lane=
run_regex=
tags=
binary_for=
output=
go_flags=()
while (($# > 0)); do
  case "$1" in
    --lane) lane=${2:?--lane needs I/N}; shift 2 ;;
    --run) run_regex=${2?--run needs a pattern}; shift 2 ;;
    --tags) tags=${2?--tags needs a value}; shift 2 ;;
    --binary-for) binary_for=${2:?--binary-for needs a test name}; shift 2 ;;
    --output) output=${2:?--output needs a path}; shift 2 ;;
    -run | -run=* | --run=* | -test.run* | -tags | -tags=* | --tags=*)
      echo "pass a test filter or build tags as --run PATTERN or --tags TAGS, not $1" >&2
      exit 2
      ;;
    *) go_flags+=("$1"); shift ;;
  esac
done
if [[ -n "${binary_for}" && ( -z "${output}" || -n "${lane}${run_regex}" ) ]]; then
  echo "--binary-for needs --output and takes no --lane or --run" >&2
  exit 2
fi
if [[ -n "${lane}" && -n "${run_regex}" ]]; then
  echo "--lane and --run do not combine" >&2
  exit 2
fi
lane_index=1
lane_count=1
if [[ -n "${lane}" ]]; then
  if ! [[ "${lane}" =~ ^([1-9][0-9]*)/([1-9][0-9]*)$ ]] || ((BASH_REMATCH[1] > BASH_REMATCH[2])); then
    echo "--lane must be I/N with 1 <= I <= N, got ${lane}" >&2
    exit 2
  fi
  lane_index=${BASH_REMATCH[1]}
  lane_count=${BASH_REMATCH[2]}
fi

plan_dir=$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/apitest-plan.XXXXXX")
trap 'rm -rf -- "${plan_dir}"' EXIT
planner=(go run ./cmd/apitestshards -out "${plan_dir}")
if [[ -n "${binary_for}" ]]; then
  planner+=(-run "^${binary_for}\$" -groups 1)
elif [[ -n "${lane}" ]]; then
  planner+=(-groups "${APITEST_GROUPS:-8}")
elif [[ -n "${run_regex}" ]]; then
  planner+=(-run "${run_regex}")
fi
"${planner[@]}"

groups=()
for tests in "${plan_dir}"/group-*.tests; do
  [[ -e "${tests}" ]] || continue
  group=${tests##*/group-}
  groups+=("${group%.tests}")
done
if ((${#groups[@]} == 0)); then
  if [[ -n "${binary_for}" ]]; then
    echo "pkg/api has no test named ${binary_for}" >&2
    exit 1
  fi
  # A filter that matches nothing names tests that were renamed or removed.
  echo "pkg/api has no tests${run_regex:+ matching ${run_regex}}" >&2
  exit 1
fi
# Numeric order; no mapfile, which macOS's bash 3.2 lacks.
sorted=$(printf '%s\n' "${groups[@]}" | sort -n)
groups=()
while IFS= read -r group; do groups+=("${group}"); done <<<"${sorted}"

tag_flags=()
[[ -n "${tags}" ]] && tag_flags=(-tags "${tags}")

if [[ -n "${binary_for}" ]]; then
  if ((${#groups[@]} != 1)); then
    echo "${binary_for} needs ${#groups[@]} compile groups; it must fit one test binary" >&2
    exit 1
  fi
  go test -c -o "${output}" -overlay "${plan_dir}/group-1.overlay.json" \
    "${tag_flags[@]+"${tag_flags[@]}"}" "${go_flags[@]+"${go_flags[@]}"}" ./pkg/api
  exit 0
fi

# This lane's groups, dealt round-robin so lanes differ by at most one group.
mine=()
for ((i = lane_index - 1; i < ${#groups[@]}; i += lane_count)); do
  mine+=("${groups[i]}")
done
if ((${#mine[@]} == 0)); then
  echo "lane ${lane} of pkg/api has no groups"
  exit 0
fi

status=0
ran=
run_log="${plan_dir}/run.log"
for group in "${mine[@]}"; do
  # Stay well under Linux's 128 KiB limit for one argument; every batch of a
  # group reuses its cached test binary.
  batches=$(awk 'NF { if (n && len + length($0) + 1 > 60000) { print line; line = ""; len = 0; n = 0 }
                      line = n ? line "|" $0 : $0; len += length($0) + 1; n++ }
                 END { if (n) print line }' "${plan_dir}/group-${group}.tests")
  echo "::group::pkg/api compile group ${group} of ${#groups[@]}"
  while IFS= read -r pattern; do
    go test -overlay "${plan_dir}/group-${group}.overlay.json" \
      "${tag_flags[@]+"${tag_flags[@]}"}" "${go_flags[@]+"${go_flags[@]}"}" \
      -run "^(${pattern})\$" ./pkg/api | tee "${run_log}" || status=1
    # The plan lists a test whatever its build constraints; go test, which applies
    # them, passes when they leave none.
    grep -q -e '\[no tests to run\]' -e '\[no test files\]' "${run_log}" || ran=1
  done <<<"${batches}"
  echo "::endgroup::"
done
if [[ -n "${run_regex}" && -z "${ran}" ]]; then
  echo "none of pkg/api's tests matching ${run_regex} is in this build; check --tags and the platform" >&2
  exit 1
fi
exit "${status}"
