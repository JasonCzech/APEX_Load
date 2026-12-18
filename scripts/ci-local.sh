#!/usr/bin/env bash
# Local pre-submission CI runner for APEX Load.
#
# Runs all host-compatible CI gates locally using persistent local Go, npm,
# Playwright, and CLI tool caches (.bin/ci-tools/), so pull-request GitHub
# Actions only needs to run OS/Linux/GitHub-platform-bound checks.
#
# Usage:
#   ./scripts/ci-local.sh                   # Fast pre-push gate (quality, lint, builds, changed Go tests, dashboard unit+budget, IaC/Helm/Kustomize)
#   ./scripts/ci-local.sh --full            # Full gate (+ all Go tests, Docker Postgres integration, Playwright E2E, Recording E2E)
#   ./scripts/ci-local.sh --all-go          # Include full Go test suite (race + storage + api)
#   ./scripts/ci-local.sh --postgres        # Include ephemeral Docker PostgreSQL integration suite
#   ./scripts/ci-local.sh --e2e             # Include full Dashboard Playwright workflows (dev-admin + local-auth)
#   ./scripts/ci-local.sh --recording       # Include full Recording & Replay E2E suite
#   ./scripts/ci-local.sh --rebuild-static  # Rebuild tracked pkg/api/static/ in place before Go builds
#   ./scripts/ci-local.sh --offline         # Skip network-dependent checks (npm audit, remote CRD fetch if cached)
#   ./scripts/ci-local.sh --plan-only       # Print the gates missing tools would skip and the changed-Go-test selection, then exit
set -euo pipefail

# Never inherit a caller's repository selection (a git hook exports GIT_DIR,
# which in a linked worktree points at <repo>/.git/worktrees/<name>). Every git
# command below, and every temp-directory repository the Go tests create, must
# resolve its repository from its own working directory.
while IFS= read -r git_local_var; do
  [[ -n "${git_local_var}" ]] && unset "${git_local_var}"
done < <(git rev-parse --local-env-vars)

script_path="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/$(basename "${BASH_SOURCE[0]}")"
repo_root="$(cd "$(dirname "${script_path}")/.." && pwd)"
cd "${repo_root}"

run_all_go=0
run_postgres=0
run_e2e=0
run_recording=0
rebuild_static=0
pre_push=0
offline=0
check_static_only=0
plan_only=0

for arg in "$@"; do
  case "${arg}" in
    --full)
      run_all_go=1
      run_postgres=1
      run_e2e=1
      run_recording=1
      ;;
    --all-go) run_all_go=1 ;;
    --postgres) run_postgres=1 ;;
    --e2e) run_e2e=1 ;;
    --recording|--recording-e2e) run_recording=1 ;;
    --rebuild-static) rebuild_static=1 ;;
    --pre-push) pre_push=1 ;;
    --offline) offline=1 ;;
    --check-static-only) check_static_only=1 ;;
    --plan-only) plan_only=1 ;;
    -h|--help)
      sed -n '2,17p' "${script_path}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      printf 'Unknown argument: %s (try --help)\n' "${arg}" >&2
      exit 2
      ;;
  esac
done

tools_root="${repo_root}/.bin/ci-tools"
tools_bin="${tools_root}/bin"
mkdir -p "${tools_bin}" "${tools_root}/golangci-lint-cache" "${tools_root}/kubeconform-cache"
export PATH="${tools_bin}:${PATH}"
export GOLANGCI_LINT_CACHE="${tools_root}/golangci-lint-cache"

GOLANGCI_LINT_VERSION="2.12.2"
GOVULNCHECK_VERSION="v1.1.4"
KUBECONFORM_VERSION="0.8.0"
PROMETHEUS_IMAGE="prom/prometheus:v3.12.0@sha256:69f5241418838263316593f7274a304b095c40bcf22e57272865da91bd60a8ac"

tmp_build_dir=""
active_tmp_dir=""
pg_container=""
restore_clean_static=0

cleanup() {
  if [[ "${restore_clean_static}" -eq 1 ]]; then
    git checkout -- pkg/api/static >/dev/null 2>&1 || true
    git clean -fdx -q -- pkg/api/static/index.html pkg/api/static/assets >/dev/null 2>&1 || true
  fi
  if [[ -n "${pg_container}" ]]; then
    docker rm --force "${pg_container}" >/dev/null 2>&1 || true
  fi
  if [[ -n "${active_tmp_dir}" && -d "${active_tmp_dir}" ]]; then
    rm -rf "${active_tmp_dir}"
  fi
  if [[ -n "${tmp_build_dir}" && -d "${tmp_build_dir}" ]]; then
    rm -rf "${tmp_build_dir}"
  fi
  find "${tools_root}/crd-schemas" -name '*.partial' -delete 2>/dev/null || true
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

step() {
  printf '\n==> %s\n' "$1"
}

host_os() {
  case "$(uname -s)" in
    Darwin) printf 'darwin' ;;
    Linux) printf 'linux' ;;
    *)
      printf 'Unsupported host OS for local CI bootstrap: %s\n' "$(uname -s)" >&2
      exit 1
      ;;
  esac
}

host_arch() {
  case "$(uname -m)" in
    arm64|aarch64) printf 'arm64' ;;
    x86_64|amd64) printf 'amd64' ;;
    *)
      printf 'Unsupported CPU architecture for local CI bootstrap: %s\n' "$(uname -m)" >&2
      exit 1
      ;;
  esac
}

sha256_verify() {
  local expected="$1"
  local target="$2"
  local actual=""
  if command -v sha256sum >/dev/null 2>&1; then
    actual="$(sha256sum "${target}" | awk '{print $1}')"
  else
    actual="$(shasum -a 256 "${target}" | awk '{print $1}')"
  fi
  if [[ "${actual}" != "${expected}" ]]; then
    printf 'Checksum mismatch for %s: got %s, want %s\n' "${target}" "${actual}" "${expected}" >&2
    return 1
  fi
}

ensure_pinned_node() {
  local pinned_node
  pinned_node="$(tr -d '[:space:]' < "${repo_root}/.nvmrc" | sed 's/^v//')"
  local current_node=""
  if command -v node >/dev/null 2>&1; then
    current_node="$(node -p 'process.versions.node' 2>/dev/null || true)"
  fi
  if [[ "${current_node}" == "${pinned_node}" ]]; then
    return 0
  fi

  local os_name arch_name node_arch
  os_name="$(host_os)"
  arch_name="$(host_arch)"
  case "${arch_name}" in
    arm64) node_arch="arm64" ;;
    amd64) node_arch="x64" ;;
  esac

  local node_dir="${tools_root}/node-v${pinned_node}-${os_name}-${node_arch}"
  if [[ ! -x "${node_dir}/bin/node" ]]; then
    if [[ "${offline}" -eq 1 ]]; then
      printf 'ERROR: --offline set and Node.js v%s is not cached in %s\n' "${pinned_node}" "${tools_root}" >&2
      exit 1
    fi
    step "Bootstrapping pinned Node.js v${pinned_node} into .bin/ci-tools"
    local archive="node-v${pinned_node}-${os_name}-${node_arch}.tar.gz"
    active_tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/apexload-node.XXXXXX")"
    curl --fail --silent --show-error --location --retry 3 \
      --output "${active_tmp_dir}/SHASUMS256.txt" \
      "https://nodejs.org/dist/v${pinned_node}/SHASUMS256.txt"
    local expected_sha
    expected_sha="$(awk -v f="${archive}" '$2 == f {print $1}' "${active_tmp_dir}/SHASUMS256.txt")"
    if [[ -z "${expected_sha}" ]]; then
      printf 'Could not find %s in Node.js SHASUMS256.txt\n' "${archive}" >&2
      exit 1
    fi
    curl --fail --silent --show-error --location --retry 3 \
      --output "${active_tmp_dir}/${archive}" \
      "https://nodejs.org/dist/v${pinned_node}/${archive}"
    sha256_verify "${expected_sha}" "${active_tmp_dir}/${archive}"
    tar -xzf "${active_tmp_dir}/${archive}" -C "${tools_root}"
    rm -rf "${active_tmp_dir}"
    active_tmp_dir=""
  fi
  export PATH="${node_dir}/bin:${PATH}"
}

ensure_golangci_lint() {
  if command -v golangci-lint >/dev/null 2>&1; then
    if [[ "$(golangci-lint version 2>/dev/null || true)" == *"${GOLANGCI_LINT_VERSION}"* ]]; then
      return 0
    fi
  fi
  if [[ "${offline}" -eq 1 ]]; then
    printf 'ERROR: --offline set and golangci-lint v%s is not cached in %s\n' "${GOLANGCI_LINT_VERSION}" "${tools_bin}" >&2
    exit 1
  fi
  step "Bootstrapping golangci-lint v${GOLANGCI_LINT_VERSION} into .bin/ci-tools"
  local os_name arch_name archive base_url expected_sha
  os_name="$(host_os)"
  arch_name="$(host_arch)"
  archive="golangci-lint-${GOLANGCI_LINT_VERSION}-${os_name}-${arch_name}.tar.gz"
  base_url="https://github.com/golangci/golangci-lint/releases/download/v${GOLANGCI_LINT_VERSION}"
  active_tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/apexload-golangci.XXXXXX")"
  curl --fail --silent --show-error --location --retry 3 \
    --output "${active_tmp_dir}/checksums.txt" \
    "${base_url}/golangci-lint-${GOLANGCI_LINT_VERSION}-checksums.txt"
  expected_sha="$(awk -v f="${archive}" '$2 == f {print $1}' "${active_tmp_dir}/checksums.txt")"
  if [[ -z "${expected_sha}" ]]; then
    printf 'Could not find %s in golangci-lint checksums\n' "${archive}" >&2
    exit 1
  fi
  curl --fail --silent --show-error --location --retry 3 \
    --output "${active_tmp_dir}/${archive}" "${base_url}/${archive}"
  sha256_verify "${expected_sha}" "${active_tmp_dir}/${archive}"
  tar -xzf "${active_tmp_dir}/${archive}" -C "${active_tmp_dir}"
  install -m 0755 "${active_tmp_dir}/golangci-lint-${GOLANGCI_LINT_VERSION}-${os_name}-${arch_name}/golangci-lint" "${tools_bin}/golangci-lint"
  rm -rf "${active_tmp_dir}"
  active_tmp_dir=""
}

ensure_govulncheck() {
  if command -v govulncheck >/dev/null 2>&1; then
    if [[ "$(govulncheck -version 2>/dev/null || true)" == *"${GOVULNCHECK_VERSION}"* ]]; then
      return 0
    fi
  fi
  if [[ "${offline}" -eq 1 ]]; then
    printf 'ERROR: --offline set and govulncheck %s is not cached in %s\n' "${GOVULNCHECK_VERSION}" "${tools_bin}" >&2
    exit 1
  fi
  step "Bootstrapping govulncheck ${GOVULNCHECK_VERSION} into .bin/ci-tools"
  GOBIN="${tools_bin}" go install "golang.org/x/vuln/cmd/govulncheck@${GOVULNCHECK_VERSION}"
}

ensure_kubeconform() {
  if command -v kubeconform >/dev/null 2>&1; then
    if [[ "$(kubeconform -v 2>/dev/null || true)" == *"${KUBECONFORM_VERSION}"* ]]; then
      return 0
    fi
  fi
  if [[ "${offline}" -eq 1 ]]; then
    printf 'ERROR: --offline set and kubeconform v%s is not cached in %s\n' "${KUBECONFORM_VERSION}" "${tools_bin}" >&2
    exit 1
  fi
  step "Bootstrapping kubeconform v${KUBECONFORM_VERSION} into .bin/ci-tools"
  local os_name arch_name archive base_url expected_sha
  os_name="$(host_os)"
  arch_name="$(host_arch)"
  archive="kubeconform-${os_name}-${arch_name}.tar.gz"
  base_url="https://github.com/yannh/kubeconform/releases/download/v${KUBECONFORM_VERSION}"
  active_tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/apexload-kubeconform.XXXXXX")"
  curl --fail --silent --show-error --location --retry 3 \
    --output "${active_tmp_dir}/CHECKSUMS" "${base_url}/CHECKSUMS"
  expected_sha="$(awk -v f="${archive}" '$2 == f {print $1}' "${active_tmp_dir}/CHECKSUMS")"
  if [[ -z "${expected_sha}" ]]; then
    printf 'Could not find %s in kubeconform CHECKSUMS\n' "${archive}" >&2
    exit 1
  fi
  curl --fail --silent --show-error --location --retry 3 \
    --output "${active_tmp_dir}/${archive}" "${base_url}/${archive}"
  sha256_verify "${expected_sha}" "${active_tmp_dir}/${archive}"
  tar -xzf "${active_tmp_dir}/${archive}" -C "${active_tmp_dir}" kubeconform
  install -m 0755 "${active_tmp_dir}/kubeconform" "${tools_bin}/kubeconform"
  rm -rf "${active_tmp_dir}"
  active_tmp_dir=""
}

ensure_crd_schemas() {
  local schema_root="${tools_root}/crd-schemas"
  mkdir -p \
    "${schema_root}/keda.sh" \
    "${schema_root}/cert-manager.io" \
    "${schema_root}/monitoring.coreos.com"
  local base_url="${KUBERNETES_CRD_SCHEMA_BASE_URL:-https://raw.githubusercontent.com/datreeio/CRDs-catalog/34cef0fc2698bbb611f475515e555a2d7ca85b6c}"
  local entry remote_path local_path checksum dest
  for entry in \
    'keda.sh/scaledobject_v1alpha1.json|keda.sh/scaledobject_v1alpha1.json|f0e0801dd04d22c875ab14b2de908143d0b293430b8c2d5d71bafcf1a4e05b4e' \
    'keda.sh/triggerauthentication_v1alpha1.json|keda.sh/triggerauthentication_v1alpha1.json|6dc3be31e2517d33c178015e0a943c281ab9eedaa55701ef2eadddaf7b169c36' \
    'cert-manager.io/certificate_v1.json|cert-manager.io/certificate_v1.json|d3128cf7805dd289beb96e808e0e03294ef11affac7022fa955c370df1a767ac' \
    'cert-manager.io/issuer_v1.json|cert-manager.io/issuer_v1.json|d92fc87966a07c2315f3745a2072cb5b408d989e3b12028b4bdb6c3af0afe2a5' \
    'monitoring.coreos.com/servicemonitor_v1.json|monitoring.coreos.com/servicemonitor_v1.json|8978f86e2a7cb281a9ca7bc30d857e0553666658dfe062078c51e99d3f20cd14' \
    'monitoring.coreos.com/prometheusrule_v1.json|monitoring.coreos.com/prometheusrule_v1.json|9cd71d75b714b541a0be960b46bd961dbf1f0106071381cd88f54dfe80b8bd9d'
  do
    IFS='|' read -r remote_path local_path checksum <<<"${entry}"
    dest="${schema_root}/${local_path}"
    if [[ -f "${dest}" ]] && sha256_verify "${checksum}" "${dest}" >/dev/null 2>&1; then
      continue
    fi
    if [[ "${offline}" -eq 1 ]]; then
      printf 'ERROR: --offline set and CRD schema %s is not cached in %s\n' "${local_path}" "${schema_root}" >&2
      exit 1
    fi
    curl --fail --silent --show-error --location --retry 3 \
      --output "${dest}.partial" "${base_url%/}/${remote_path}"
    sha256_verify "${checksum}" "${dest}.partial"
    mv "${dest}.partial" "${dest}"
  done
}

worktree_fingerprint() {
  {
    git status --porcelain=v1 --untracked-files=all -- "$@"
    git diff -- "$@"
  } | python3 -c 'import hashlib, sys; print(hashlib.sha256(sys.stdin.buffer.read()).hexdigest())'
}

resolve_merge_base() {
  local head_sha
  head_sha="$(git rev-parse --verify HEAD 2>/dev/null || true)"
  if [[ -z "${head_sha}" ]]; then
    printf ''
    return 0
  fi
  local base_ref="${APEXLOAD_CI_LOCAL_BASE_REF:-origin/main}"
  if ! git rev-parse --verify "${base_ref}" >/dev/null 2>&1; then
    if git rev-parse --verify main >/dev/null 2>&1 && [[ "$(git rev-parse --verify main)" != "${head_sha}" ]]; then
      base_ref="main"
    else
      base_ref="HEAD~1"
    fi
  fi
  git merge-base "${base_ref}" HEAD 2>/dev/null || printf '%s' "${head_sha}"
}

# Files this branch and working tree change relative to the merge base
# (committed, staged, unstaged and untracked), one repository path per entry.
changed_files=()
load_changed_files() {
  changed_files=()
  local changed_file
  while IFS= read -r changed_file; do
    [[ -n "${changed_file}" ]] && changed_files+=("${changed_file}")
  done < <(
    {
      if [[ -n "${merge_base}" ]]; then
        git diff --name-only "${merge_base}...HEAD"
      fi
      git diff --name-only
      git diff --cached --name-only
      git ls-files --others --exclude-standard
    } | sort -u
  )
}

# changes_touch <input>...: an input ending in / matches every path below it;
# any other input matches that exact path.
changes_touch() {
  local changed_file input
  if (( ${#changed_files[@]} == 0 )); then
    return 1
  fi
  for changed_file in "${changed_files[@]}"; do
    for input in "$@"; do
      if [[ "${input}" == */ ]]; then
        if [[ "${changed_file}" == "${input}"* ]]; then
          return 0
        fi
      elif [[ "${changed_file}" == "${input}" ]]; then
        return 0
      fi
    done
  done
  return 1
}

# Tool-gated gates. A gate whose tool is missing does not run; it is listed
# under SKIPPED so a passing run never hides it. Under --pre-push a missing
# tool fails the push when the gate belongs to a lane the Required check
# treats as locally covered on pull requests (build, deployment-artifacts) and
# the push changes that gate's inputs, because no CI lane would run the gate
# before merge. Gates CI runs on every pull request (workflow-policy) and
# explicit --offline opt-outs are listed but never block: blocking a push on
# an unrelated missing tool would only teach people to skip the hook.
skipped_gates=()
blocking_skips=()

skip_gate() {
  # skip_gate <gate> <reason> <locally-covered: 0|1> [input...]
  local gate="$1" reason="$2" locally_covered="$3"
  shift 3
  skipped_gates+=("${gate}: ${reason}")
  if [[ "${pre_push}" -eq 1 && "${locally_covered}" -eq 1 ]] && (( $# > 0 )) && changes_touch "$@"; then
    blocking_skips+=("${gate}: ${reason}; this push changes its inputs ($*)")
  fi
}

have_shellcheck=0
have_actionlint=0
have_zizmor=0
have_java=0
have_javap=0
have_terraform=0
have_k8s_tools=0
have_docker=0

plan_tool_gates() {
  if command -v shellcheck >/dev/null 2>&1; then
    have_shellcheck=1
  else
    skip_gate "ShellCheck of tracked shell scripts (workflow-policy, runs in PR CI)" "shellcheck not installed" 0
  fi
  if [[ "${have_shellcheck}" -eq 1 ]] && command -v actionlint >/dev/null 2>&1; then
    have_actionlint=1
  else
    skip_gate "actionlint workflow syntax (workflow-policy, runs in PR CI)" "needs actionlint and shellcheck" 0
  fi
  if command -v zizmor >/dev/null 2>&1; then
    have_zizmor=1
  else
    skip_gate "zizmor workflow audit (workflow-policy, runs in PR CI)" "zizmor not installed" 0
  fi
  if [[ "${offline}" -eq 1 ]]; then
    skip_gate "npm audit (dashboard)" "--offline" 0
    skip_gate "govulncheck (govulncheck)" "--offline" 0
  fi
  if javac -version >/dev/null 2>&1 && jar --version >/dev/null 2>&1; then
    have_java=1
    if command -v javap >/dev/null 2>&1; then
      have_javap=1
    else
      skip_gate "javap Harness class check (build)" "javap not installed" 0
    fi
  else
    skip_gate "Java VUser runner build (build)" "needs a JDK (javac and jar)" 1 \
      runners/java_vuser/ cmd/apexload-java-vuser-runner/ Makefile
  fi
  if command -v terraform >/dev/null 2>&1; then
    have_terraform=1
  else
    skip_gate "Terraform fmt/validate/test (deployment-artifacts)" "terraform not installed" 1 \
      deployments/azure/terraform/ deployments/aws/terraform/
  fi
  if command -v kubectl >/dev/null 2>&1 && command -v helm >/dev/null 2>&1; then
    have_k8s_tools=1
    if [[ "${have_terraform}" -eq 0 ]]; then
      skip_gate "AKS manifest render (deployment-artifacts)" "terraform not installed" 1 \
        scripts/render-aks-manifests.sh deployments/k8s/ deployments/azure/terraform/
    fi
  else
    skip_gate "Kustomize overlays, AKS render and Helm chart (deployment-artifacts)" "needs kubectl and helm" 1 \
      deployments/k8s/ deployments/helm/ scripts/render-aks-manifests.sh
  fi
  if command -v docker >/dev/null 2>&1 && docker info >/dev/null 2>&1; then
    have_docker=1
  else
    skip_gate "Compose config and promtool checks (deployment-artifacts)" "needs a running Docker daemon" 1 \
      compose.yaml deployments/docker/
  fi
}

enforce_pre_push_tool_gates() {
  if (( ${#blocking_skips[@]} == 0 )); then
    return 0
  fi
  printf 'ERROR: --pre-push cannot vouch for these gates; their tools are missing and no pull-request CI lane runs them:\n' >&2
  printf '  - %s\n' "${blocking_skips[@]}" >&2
  printf 'Install the tools and push again, or push with APEXLOAD_SKIP_PRE_PUSH=1 and say in the pull request which gates did not run.\n' >&2
  exit 1
}

print_result_summary() {
  local label="$1"
  if (( ${#skipped_gates[@]} > 0 )); then
    printf '\nSKIPPED (these gates did not run):\n'
    printf '  - %s\n' "${skipped_gates[@]}"
    printf '\n%s passed with %d SKIPPED gate(s) listed above.\n' "${label}" "${#skipped_gates[@]}"
  else
    printf '\n%s passed.\n' "${label}"
  fi
}

# select_changed_go_tests maps changed files to the Go tests the fast gate
# runs. A root go.mod/go.sum change can break any package, so it selects every
# package (run_changed_go_module).
changed_race_pkgs=()
run_changed_api=0
run_changed_storage=0
run_changed_playwright_sdk=0
run_changed_go_module=0
select_changed_go_tests() {
  changed_race_pkgs=()
  run_changed_api=0
  run_changed_storage=0
  run_changed_playwright_sdk=0
  run_changed_go_module=0
  local changed_file changed_dir probe_dir
  if (( ${#changed_files[@]} > 0 )); then
    for changed_file in "${changed_files[@]}"; do
      case "${changed_file}" in
        go.mod|go.sum) run_changed_go_module=1 ;;
      esac
    done
  fi
  while IFS= read -r changed_dir; do
    [[ -z "${changed_dir}" ]] && continue
    case "${changed_dir}" in
      _retired|_retired/*|dashboard|dashboard/*|deployments/azure|deployments/azure/*|deployments/aws|deployments/aws/*|deployments/helm|deployments/helm/*|deployments/docker|deployments/docker/*|.github|.github/*|mcp|mcp/*|pkg/api/static*)
        continue
        ;;
      third_party/playwright-go|third_party/playwright-go/*)
        run_changed_playwright_sdk=1
        continue
        ;;
    esac
    # Walk up to nearest Go package directory when an embedded/testdata/SQL file changed.
    probe_dir="${changed_dir}"
    while [[ "${probe_dir}" != "." && "${probe_dir}" != "/" ]]; do
      case "/${probe_dir}/" in
        */_*/*|*/.*/*|*/testdata/*)
          ;;
        *)
          if [[ -d "${probe_dir}" ]] && compgen -G "${probe_dir}/*.go" >/dev/null; then
            if [[ "${probe_dir}" == "pkg/api" ]]; then
              run_changed_api=1
            elif [[ "${probe_dir}" == "pkg/storage" ]]; then
              run_changed_storage=1
            else
              changed_race_pkgs+=("./${probe_dir}")
            fi
            break
          fi
          ;;
      esac
      if [[ "${probe_dir}" != */* ]]; then
        break
      fi
      probe_dir="${probe_dir%/*}"
    done
  done < <(
    if (( ${#changed_files[@]} > 0 )); then
      printf '%s\n' "${changed_files[@]}"
    fi | awk 'NF > 0 { if ($0 ~ /\//) { sub(/\/[^\/]+$/, ""); if ($0 != ".") print } }' | sort -u
  )
}

print_go_test_plan() {
  if [[ "${run_all_go}" -eq 1 ]]; then
    printf 'Go tests: full suite (--all-go)\n'
    return 0
  fi
  select_changed_go_tests
  printf 'Changed Go tests:\n'
  if [[ "${run_changed_go_module}" -eq 1 ]]; then
    printf '  every package (go.mod/go.sum changed)\n'
  fi
  if (( ${#changed_race_pkgs[@]} > 0 )); then
    printf '  -race %s\n' "${changed_race_pkgs[@]}" | sort -u
  fi
  [[ "${run_changed_storage}" -eq 1 ]] && printf '  ./pkg/storage suite\n'
  [[ "${run_changed_api}" -eq 1 ]] && printf '  ./pkg/api targeted checks\n'
  [[ "${run_changed_playwright_sdk}" -eq 1 ]] && printf '  playwright-go SDK contract\n'
  return 0
}

check_dashboard_static_sync() {
  local mb head_sha
  mb="$(resolve_merge_base)"
  head_sha="$(git rev-parse --verify HEAD 2>/dev/null || true)"

  local dashboard_bundle_inputs=(
    dashboard/src
    ':(glob,exclude)dashboard/src/**/*.test.ts'
    ':(glob,exclude)dashboard/src/**/*.test.tsx'
    ':(glob,exclude)dashboard/src/**/*.test.js'
    ':(glob,exclude)dashboard/src/**/*.test.jsx'
    ':(glob,exclude)dashboard/src/**/*.testFixtures.ts'
    ':(glob,exclude)dashboard/src/**/*.testFixtures.tsx'
    ':(exclude)dashboard/src/test/**'
    dashboard/public
    dashboard/index.html
    dashboard/package.json
    dashboard/package-lock.json
    dashboard/vite.config.ts
    dashboard/tsconfig.json
    dashboard/tsconfig.build.json
    dashboard/tsconfig.node.json
    dashboard/scripts/chunk-strategy.mjs
    docs/help-content-catalog.json
    docs/dsl.schema.json
  )
  if [[ -f dashboard/tsconfig.build.json ]]; then
    local excluded_src
    while IFS= read -r excluded_src; do
      excluded_src="${excluded_src#./}"
      [[ -n "${excluded_src}" ]] && dashboard_bundle_inputs+=(":(glob,exclude)dashboard/${excluded_src}")
    done < <(python3 -c 'import json; [print(p) for p in json.load(open("dashboard/tsconfig.build.json")).get("exclude", []) if p]')
  fi
  if [[ -f docs/help-content-catalog.json ]]; then
    local bundled_doc
    while IFS= read -r bundled_doc; do
      [[ -n "${bundled_doc}" ]] && dashboard_bundle_inputs+=("${bundled_doc}")
    done < <(python3 -c 'import json; [print(item["path"]) for item in json.load(open("docs/help-content-catalog.json")) if item.get("path")]')
  fi

  local dirty_static dirty_dash branch_dash branch_static dag_err
  dirty_static="$({
    git diff --name-only -- pkg/api/static
    git diff --cached --name-only -- pkg/api/static
    git ls-files --others -- pkg/api/static
  } | awk 'NR == 1 { print }')"
  if [[ "${pre_push}" -eq 1 && -n "${dirty_static}" ]]; then
    printf 'ERROR: uncommitted changes in pkg/api/static/ (%s) would not be included in git push.\n' "${dirty_static}" >&2
    printf 'Stage and commit pkg/api/static/ before pushing.\n' >&2
    exit 1
  fi
  dirty_dash="$({
    git diff --name-only -- "${dashboard_bundle_inputs[@]}"
    git diff --cached --name-only -- "${dashboard_bundle_inputs[@]}"
    git ls-files --others --exclude-standard -- "${dashboard_bundle_inputs[@]}"
  } | awk 'NR == 1 { print }')"
  if [[ -n "${dirty_dash}" && -z "${dirty_static}" ]]; then
    printf 'ERROR: uncommitted dashboard bundle inputs (%s) without matching pkg/api/static/ rebuild.\n' "${dirty_dash}" >&2
    printf 'Run: (cd dashboard && npm run build) && git add -f pkg/api/static/index.html pkg/api/static/assets/\n' >&2
    exit 1
  fi
  if [[ -n "${mb}" && "${mb}" != "${head_sha}" && -z "${dirty_static}" ]]; then
    branch_dash="$(git diff --name-only "${mb}" HEAD -- "${dashboard_bundle_inputs[@]}" | awk 'NR == 1 { print }')"
    if [[ -n "${branch_dash}" ]]; then
      branch_static="$(git diff --name-only "${mb}" HEAD -- pkg/api/static | awk 'NR == 1 { print }')"
      if [[ -z "${branch_static}" ]]; then
        printf 'ERROR: branch modified dashboard bundle inputs (%s) without updating embedded pkg/api/static/.\n' "${branch_dash}" >&2
        printf 'Run: (cd dashboard && npm run build) && git add -f pkg/api/static/index.html pkg/api/static/assets/ && git commit\n' >&2
        exit 1
      fi
      if ! dag_err="$(python3 - "${mb}" "${dashboard_bundle_inputs[@]}" <<'PY' 2>&1
import subprocess
import sys

merge_base = sys.argv[1]
inputs = sys.argv[2:]

def git(*args):
    return subprocess.check_output(["git", *args], text=True).strip()

def static_tree(rev):
    proc = subprocess.run(
        ["git", "rev-parse", "--verify", "-q", f"{rev}:pkg/api/static"],
        capture_output=True,
        text=True,
    )
    return proc.stdout.strip() if proc.returncode == 0 else ""

head_tree = static_tree("HEAD")
if not head_tree:
    sys.exit("pkg/api/static is missing at HEAD")

in_range = {}
for line in git("rev-list", "--parents", f"{merge_base}..HEAD").splitlines():
    parts = line.split()
    if parts:
        in_range[parts[0]] = parts[1:]

for parents in in_range.values():
    for parent in parents:
        if parent not in in_range and static_tree(parent) == head_tree:
            sys.exit(f"pkg/api/static matches base parent {parent[:9]} without rebuild")

static_rebuilds = [
    commit
    for commit, parents in in_range.items()
    if static_tree(commit) == head_tree and all(static_tree(p) != head_tree for p in parents)
]
if not static_rebuilds:
    sys.exit("no commit in branch produced HEAD pkg/api/static")

dash_commits = []
for commit, parents in in_range.items():
    if len(parents) <= 1:
        if git("diff-tree", "--no-commit-id", "--name-only", "-r", commit, "--", *inputs):
            dash_commits.append(commit)
    else:
        if git("diff-tree", "--cc", "--no-commit-id", "--name-only", "-r", commit, "--", *inputs):
            dash_commits.append(commit)
            continue
        mb_proc = subprocess.run(["git", "merge-base", "--octopus", *parents], capture_output=True, text=True)
        if mb_proc.returncode != 0 or not mb_proc.stdout.strip():
            dash_commits.append(commit)
            continue
        parent_mb = mb_proc.stdout.strip()
        changed_sides = sum(
            1 for p in parents if git("diff", "--name-only", parent_mb, p, "--", *inputs)
        )
        if changed_sides >= 2:
            dash_commits.append(commit)

def is_ancestor(anc, desc):
    return subprocess.run(["git", "merge-base", "--is-ancestor", anc, desc]).returncode == 0

if not any(all(is_ancestor(d, s) for d in dash_commits) for s in static_rebuilds):
    sys.exit("dashboard bundle inputs were modified after the last pkg/api/static rebuild")
PY
      )"; then
        printf 'ERROR: branch modified dashboard bundle inputs (%s) without a matching final pkg/api/static/ rebuild (%s).\n' "${branch_dash}" "${dag_err}" >&2
        printf 'Run: (cd dashboard && npm run build) && git add -f pkg/api/static/index.html pkg/api/static/assets/ && git commit\n' >&2
        exit 1
      fi
    fi
  fi
}

if [[ "${check_static_only}" -eq 1 ]]; then
  check_dashboard_static_sync
  exit 0
fi

if [[ "${plan_only}" -eq 1 ]]; then
  merge_base="$(resolve_merge_base)"
  load_changed_files
  plan_tool_gates
  print_go_test_plan
  enforce_pre_push_tool_gates
  print_result_summary "Local CI plan"
  exit 0
fi

ensure_pinned_node
ensure_golangci_lint
if [[ "${offline}" -eq 0 ]]; then
  ensure_govulncheck
fi
if command -v kubectl >/dev/null 2>&1 && command -v helm >/dev/null 2>&1; then
  ensure_kubeconform
fi

tmp_build_dir="$(mktemp -d "${TMPDIR:-/tmp}/apexload-local-build.XXXXXX")"
merge_base="$(resolve_merge_base)"
load_changed_files
plan_tool_gates
# Fail a push that needs a missing tool before spending time on other gates.
enforce_pre_push_tool_gates

# 1. Workflow & Shell Policy
step "1/7 Workflow & shell policy"
python3 scripts/ci/validate-github-actions.py
if [[ "${have_actionlint}" -eq 1 ]]; then
  actionlint -color -shellcheck="$(command -v shellcheck)"
fi
if [[ "${have_zizmor}" -eq 1 ]]; then
  zizmor --pedantic --min-severity high --min-confidence medium --no-online-audits .github
fi
if [[ "${have_shellcheck}" -eq 1 ]]; then
  shell_scripts=()
  while IFS= read -r -d '' script_file; do
    [[ -f "${script_file}" ]] && shell_scripts+=("${script_file}")
  done < <(git ls-files -z --cached --others --exclude-standard -- '*.sh' ':!:_retired/**')
  if (( ${#shell_scripts[@]} > 0 )); then
    shellcheck --external-sources "${shell_scripts[@]}"
  fi
fi
bash .github/actions/apexload-run/tests/run.sh
go test -count=1 ./scripts/...

had_static_index=0
if [[ -f pkg/api/static/index.html ]]; then
  had_static_index=1
fi
initial_dirty_static="$({
  git diff --name-only -- pkg/api/static
  git diff --cached --name-only -- pkg/api/static
  git ls-files --others -- pkg/api/static
} | awk 'NR == 1 { print }')"

# 2. Dashboard Quality, Unit Tests, Production Build Verification & Bundle Budgets
# Run BEFORE Go builds/tests so embedded pkg/api/static assets are never written concurrently.
# By default `npm run bundle:check` builds into a temporary directory so tracked
# pkg/api/static/ files are not dirtied during pre-push.
step "2/7 Dashboard quality, unit tests & bundle budgets"
(
  cd dashboard
  npm run check:node
  if [[ ! -d node_modules || ! -f node_modules/.package-lock.json || package-lock.json -nt node_modules/.package-lock.json ]]; then
    npm ci --ignore-scripts
  fi
  if [[ "${offline}" -eq 0 ]]; then
    # Audit against the public registry, as CI does (it has no .npmrc): a
    # local .npmrc mirror that is unreachable off the VPN must not block a push.
    npm audit --audit-level=high --registry=https://registry.npmjs.org/
  fi
  npm run typecheck
  npm run lint
  npm run lint:a11y
  npm test
  npm run test:node-version
  npm run test:e2e-preflight
  npm run test:bundle-budget
  if [[ ! -f ../pkg/api/static/index.html || "${rebuild_static}" -eq 1 ]]; then
    npm run build
  fi
  npm run bundle:check
)

# Guard against pushing dashboard bundle input edits without regenerating and committing tracked pkg/api/static/.
check_dashboard_static_sync

# 3. Go Quality, Generated Artifacts, Docs, QA Inventory, MCP & Reachable Vulnerabilities
step "3/7 Go quality, generated artifacts, docs, MCP & govulncheck"
unformatted="$(git ls-files -z --cached --others --exclude-standard '*.go' | python3 -c '
import os, sys
for name in sys.stdin.buffer.read().split(b"\0"):
    if name and not name.startswith(b"_retired/") and os.path.isfile(name):
        sys.stdout.buffer.write(name + b"\0")
' | xargs -0 gofmt -l)"
if [[ -n "${unformatted}" ]]; then
  printf 'The following Go files need gofmt:\n%s\n' "${unformatted}" >&2
  exit 1
fi

bash scripts/check-import-policy-locality.sh
bash scripts/check-import-policy-locality-selftest.sh
go vet ./...
GOFLAGS="${GOFLAGS:-} '-gcflags=github.com/jasonczech/apexload/pkg/api=-N -l'" golangci-lint run --timeout=30m ./...

mod_before="$(worktree_fingerprint go.mod go.sum)"
go mod tidy
mod_after="$(worktree_fingerprint go.mod go.sum)"
if [[ "${mod_before}" != "${mod_after}" ]]; then
  printf 'go mod tidy modified go.mod or go.sum; commit the tidied files.\n' >&2
  exit 1
fi

gen_before="$(worktree_fingerprint .)"
go generate ./...
gen_after="$(worktree_fingerprint .)"
if [[ "${gen_before}" != "${gen_after}" ]]; then
  printf 'go generate ./... produced uncommitted artifact changes.\n' >&2
  git status --short >&2
  exit 1
fi

python3 scripts/check-docs.py
go test -count=1 ./docs/qa
if command -v pytest >/dev/null 2>&1; then
  pytest mcp -q
else
  python3 -m pytest mcp -q
fi
if [[ "${offline}" -eq 0 ]]; then
  govulncheck ./...
fi

# 4. Binaries, Windows Cross-Compile, Java Vuser Runner & Protocol Profiles
step "4/7 Binary builds, Windows cross-compile, Java runner & protocol tags"
bi="github.com/jasonczech/apexload/pkg/buildinfo"
ldflags="-s -w -X ${bi}.Version=0.0.0-local -X ${bi}.Commit=$(git rev-parse HEAD) -X ${bi}.BuildTime=1970-01-01T00:00:00Z"

go build -trimpath -ldflags "${ldflags}" ./cmd/...
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "${ldflags}" ./cmd/...
VERSION="0.0.0-local" COMMIT="$(git rev-parse HEAD)" BUILD_TIME="1970-01-01T00:00:00Z" make build
./bin/apexctl version >/dev/null
./bin/apexload-record-agent --version >/dev/null
./bin/apexload-collector-agent --version >/dev/null

if [[ "${have_java}" -eq 1 ]]; then
  make java-vuser-runner
  jar --list --file bin/java_vuser/apexload-java-vuser-runner.jar | awk '$0 == "Harness.class" { found = 1 } END { exit !found }'
  if [[ "${have_javap}" -eq 1 ]]; then
    javap -classpath bin/java_vuser/apexload-java-vuser-runner.jar Harness >/dev/null
  fi
fi

for entry in \
  "jms_solace_real|./pkg/protocol/jms" \
  "jms_servicebus_real|./pkg/protocol/jms" \
  "kafka_real|./pkg/protocol/kafka ./pkg/dsl" \
  "eventhubs_real|./pkg/protocol/eventhubs ./pkg/dsl" \
  "jms_solace_real,jms_servicebus_real,kafka_real,eventhubs_real|./pkg/protocol/jms ./pkg/protocol/kafka ./pkg/protocol/eventhubs ./pkg/dsl"
do
  IFS='|' read -r tags pkg_list <<<"${entry}"
  # shellcheck disable=SC2086
  go test -count=1 -tags "${tags}" ${pkg_list}
  for command_name in controller generator apexctl; do
    go build -trimpath -tags "${tags}" -o "${tmp_build_dir}/${command_name}" "./cmd/${command_name}"
  done
done

# 5. Content Concurrency & Go Tests
step "5/7 Content concurrency & Go tests"
go test -race -shuffle=on -count=20 -timeout=2m ./pkg/contentmutation ./cmd/apexctl/internal/ciclient

if [[ "${run_all_go}" -eq 1 ]]; then
  go test -race -count=1 github.com/mxschmitt/playwright-go -run '^TestAPEX(OwnedHAR|LoadState|RequestTiming|NavigationCommit)'
  race_pkgs=()
  while IFS= read -r pkg; do
    if [[ "${pkg}" != "github.com/jasonczech/apexload/pkg/api" && "${pkg}" != "github.com/jasonczech/apexload/pkg/storage" ]]; then
      race_pkgs+=("${pkg}")
    fi
  done < <(go list ./...)
  go test -race -shuffle=on -count=1 -timeout=60m "${race_pkgs[@]}"
  go test -shuffle=on -count=1 -timeout=40m ./pkg/storage
  go test -shuffle=on -count=1 -timeout=40m ./pkg/api
else
  select_changed_go_tests
  if [[ "${run_changed_go_module}" -eq 1 ]]; then
    # A dependency change can break any package: test every package as CI's
    # race lane does (all but pkg/api and pkg/storage under -race), plus the
    # pkg/storage suite, pkg/api's targeted checks (which still compile its
    # whole test binary) and the playwright-go SDK contract. --all-go runs the
    # full pkg/api suite; CI runs every full lane for go.mod/go.sum PRs.
    printf 'go.mod/go.sum modified -> testing every package (./...)\n'
    module_listing="$(go list ./...)"
    while IFS= read -r pkg; do
      if [[ -n "${pkg}" && "${pkg}" != "github.com/jasonczech/apexload/pkg/api" && "${pkg}" != "github.com/jasonczech/apexload/pkg/storage" ]]; then
        changed_race_pkgs+=("${pkg}")
      fi
    done <<<"${module_listing}"
    run_changed_api=1
    run_changed_storage=1
    run_changed_playwright_sdk=1
  fi
  if [[ "${run_changed_playwright_sdk}" -eq 1 ]]; then
    go test -race -count=1 github.com/mxschmitt/playwright-go -run '^TestAPEX(OwnedHAR|LoadState|RequestTiming|NavigationCommit)'
  fi
  if (( ${#changed_race_pkgs[@]} > 0 )); then
    deduped_pkgs=()
    while IFS= read -r pkg_dir; do
      [[ -n "${pkg_dir}" ]] && deduped_pkgs+=("${pkg_dir}")
    done < <(printf '%s\n' "${changed_race_pkgs[@]}" | sort -u)
    printf 'Testing modified Go packages with -race: %s\n' "${deduped_pkgs[*]}"
    go test -race -count=1 -timeout=15m "${deduped_pkgs[@]}"
  fi
  if [[ "${run_changed_storage}" -eq 1 ]]; then
    printf 'pkg/storage modified -> running ./pkg/storage suite\n'
    go test -count=1 -timeout=25m ./pkg/storage
  fi
  if [[ "${run_changed_api}" -eq 1 ]]; then
    printf 'pkg/api modified -> running targeted catalog/override/AI checks (use --all-go for full 6,300-test pkg/api suite)\n'
    go test -count=1 -timeout=10m ./pkg/api -run '^(TestSwagger|TestRouteCatalog|TestConfigCatalog|TestRuntimeOverride|TestAIAgent)'
  fi
fi

# 6. Deployment Artifact Validation (App Service, Terraform, Kustomize, AKS, Helm, Compose)
step "6/7 Deployment artifact validation"
(
  cd deployments/azure/appservice
  if [[ ! -d node_modules || ! -f node_modules/.package-lock.json || package-lock.json -nt node_modules/.package-lock.json ]]; then
    npm ci --ignore-scripts
  fi
  npm run lint
  npm test
)

if [[ "${have_terraform}" -eq 1 ]]; then
  for stack in deployments/azure/terraform deployments/aws/terraform; do
    terraform -chdir="${stack}" fmt -check -diff
    terraform -chdir="${stack}" init -backend=false -input=false -lockfile=readonly >/dev/null
    terraform -chdir="${stack}" validate >/dev/null
    terraform -chdir="${stack}" test >/dev/null
  done
fi

if [[ "${have_k8s_tools}" -eq 1 ]]; then
  ensure_crd_schemas
  schema_loc="${tools_root}/crd-schemas/{{.Group}}/{{.ResourceKind}}_{{.ResourceAPIVersion}}.json"
  while IFS= read -r overlay; do
    if grep -Eq '^[[:space:]]*kind:[[:space:]]*Component([[:space:]]*(#.*)?)?$' "${overlay}/kustomization.yaml"; then
      continue
    fi
    rendered="${tmp_build_dir}/kustomize-$(printf '%s' "${overlay}" | tr '/' '-').yaml"
    kubectl kustomize "${overlay}" >"${rendered}"
    kubeconform -strict -cache "${tools_root}/kubeconform-cache" -schema-location default -schema-location "${schema_loc}" "${rendered}" >/dev/null
  done < <(find deployments/k8s -name kustomization.yaml -exec dirname {} \; | sort)

  if [[ "${have_terraform}" -eq 1 ]]; then
    APEXLOAD_ACR_LOGIN_SERVER=ci.azurecr.io \
    APEXLOAD_STORAGE_ACCOUNT_NAME=ciapexloadstorage \
    APEXLOAD_KEY_VAULT_URL=https://ci-apexload.vault.azure.net \
    APEXLOAD_CONTROLLER_WORKLOAD_IDENTITY_CLIENT_ID=00000000-0000-0000-0000-000000000001 \
    APEXLOAD_GENERATOR_WORKLOAD_IDENTITY_CLIENT_ID=00000000-0000-0000-0000-000000000002 \
    APEXLOAD_IMAGE_TAG=ci \
    APEXLOAD_FLEET_ID=ci-aks-render \
      scripts/render-aks-manifests.sh --output "${tmp_build_dir}/apexload-aks-rendered.yaml"
    kubeconform -strict -cache "${tools_root}/kubeconform-cache" -schema-location default -schema-location "${schema_loc}" "${tmp_build_dir}/apexload-aks-rendered.yaml" >/dev/null
  fi

  helm_vals=(
    --set workloadIdentity.controllerClientId=00000000-0000-0000-0000-000000000001
    --set workloadIdentity.generatorClientId=00000000-0000-0000-0000-000000000002
    --set image.registry=ci.azurecr.io
    --set dataPlatform.azureStorageAccount=ciapexloadstorage
    --set dataPlatform.keyVaultUrl=https://ci-apexload.vault.azure.net
    --set ingress.host=apexload-ci.example.internal
  )
  helm lint deployments/helm/apexload "${helm_vals[@]}" >/dev/null
  helm template apexload deployments/helm/apexload --namespace apexload "${helm_vals[@]}" >"${tmp_build_dir}/apexload-helm.yaml"
  kubeconform -strict -cache "${tools_root}/kubeconform-cache" -schema-location default -schema-location "${schema_loc}" "${tmp_build_dir}/apexload-helm.yaml" >/dev/null
  go test -count=1 -run '^(TestRestartControlsRenderForEveryKubernetesBase|TestHelmRestartControlsDefaultAndOptOut|TestHelmRestartControlsReuseValuesUpgrade|TestHelmRestartControlsUpgradeRunbook)$' ./deployments/k8s
fi

if [[ "${have_docker}" -eq 1 ]]; then
  APEXLOAD_LOCAL_POSTGRES_PASSWORD=compose-postgres-sentinel \
  APEXLOAD_LOCAL_REDIS_PASSWORD=compose-redis-sentinel \
    docker compose --file compose.yaml config --quiet
  docker run --rm --entrypoint /bin/promtool \
    --volume "${PWD}/deployments/docker/prometheus:/etc/prometheus:ro" \
    "${PROMETHEUS_IMAGE}" check config /etc/prometheus/prometheus.yml >/dev/null
  docker run --rm --entrypoint /bin/promtool \
    --volume "${PWD}/deployments/docker/prometheus:/etc/prometheus:ro" \
    "${PROMETHEUS_IMAGE}" check rules /etc/prometheus/apexload-rules.yml >/dev/null
fi

# 7. Optional Full Suites (Docker PostgreSQL, Dashboard Playwright E2E, Recording E2E)
step "7/7 Optional full suites (postgres=${run_postgres}, e2e=${run_e2e}, recording=${run_recording})"
if [[ "${run_postgres}" -eq 1 ]]; then
  if ! command -v docker >/dev/null 2>&1 || ! docker info >/dev/null 2>&1; then
    printf 'ERROR: --postgres requires Docker Desktop / daemon running.\n' >&2
    exit 1
  fi
  pg_container="apexload-local-pg-$$"
  pg_password="local-ci-postgres-password"
  pg_image="$(APEXLOAD_LOCAL_POSTGRES_PASSWORD=x APEXLOAD_LOCAL_REDIS_PASSWORD=y docker compose --file compose.yaml --file deployments/docker/compose.data-platform.yaml config --format json | python3 -c 'import json, sys; print(json.load(sys.stdin)["services"]["postgres"]["image"])')"
  docker run --detach --name "${pg_container}" \
    --env POSTGRES_DB=apexload \
    --env POSTGRES_USER=apexload \
    --env POSTGRES_PASSWORD="${pg_password}" \
    --publish 127.0.0.1::5432 \
    "${pg_image}" >/dev/null
  for attempt in $(seq 1 30); do
    if [[ "$(docker exec --env PGPASSWORD="${pg_password}" "${pg_container}" \
      psql -h 127.0.0.1 -U apexload -d apexload --tuples-only --no-align --command 'SELECT 1' 2>/dev/null || true)" == "1" ]]; then
      break
    fi
    if [[ "${attempt}" -eq 30 ]]; then
      docker logs "${pg_container}" >&2
      exit 1
    fi
    sleep 1
  done
  pg_port="$(docker port "${pg_container}" 5432/tcp | awk -F: 'NR == 1 { print $NF }')"
  if [[ -z "${pg_port}" ]]; then
    printf 'ERROR: failed to resolve published PostgreSQL host port.\n' >&2
    exit 1
  fi
  APEXLOAD_TEST_POSTGRES_URL="postgres://apexload:${pg_password}@127.0.0.1:${pg_port}/apexload?sslmode=disable" \
    go test -tags postgres_integration -p 1 -timeout=70m -count=1 ./pkg/storage ./pkg/api
  # The PostgreSQL query-plan guard skips below the M fixture (plans follow
  # table size); the M fixture is set for that test alone, as in CI.
  APEXLOAD_TEST_POSTGRES_URL="postgres://apexload:${pg_password}@127.0.0.1:${pg_port}/apexload?sslmode=disable" \
  APEXLOAD_SCALE_FIXTURE=M \
    go test -tags postgres_integration -timeout=20m -count=1 -run '^TestSchemaQueryPlansPostgres$' ./pkg/storage
  docker rm --force "${pg_container}" >/dev/null 2>&1 || true
  pg_container=""
fi

if [[ "${run_e2e}" -eq 1 ]]; then
  scripts/run-dashboard-workflows.sh
fi

if [[ "${run_recording}" -eq 1 ]]; then
  if [[ "${had_static_index}" -eq 1 && -z "${initial_dirty_static}" && "${rebuild_static}" -eq 0 ]]; then
    restore_clean_static=1
  fi
  scripts/run-recording-e2e.sh
  rm -rf output/playwright/recording
  if [[ "${restore_clean_static}" -eq 1 ]]; then
    git checkout -- pkg/api/static >/dev/null 2>&1 || true
    git clean -fdx -q -- pkg/api/static/index.html pkg/api/static/assets >/dev/null 2>&1 || true
    restore_clean_static=0
  fi
fi

print_result_summary "Local CI checks"
