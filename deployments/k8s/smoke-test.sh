#!/bin/sh
# Distributed smoke test for a deployed controller.
#
# Uploads a small HTTP script, runs a two-group test to its natural end, and
# passes only when the run ends COMPLETE, each group recorded transactions,
# and there were no errors.
#
#   ./deployments/k8s/smoke-test.sh [script.json]
#
# Settings (environment):
#   APEXLOAD_CONTROLLER_URL            controller base URL (default http://127.0.0.1:18080)
#   APEXLOAD_BEARER_TOKEN              bearer token for a secured controller
#   APEXLOAD_API_KEY                   API key for a secured controller
#   APEXLOAD_SMOKE_PROJECT_ID          project that owns the smoke script and run
#   APEXLOAD_SMOKE_TARGET_URL          URL the generators request instead of the
#                                      default script's target; needed when the
#                                      cluster may not reach the public internet
#   APEXLOAD_SMOKE_EXPECT_STATUS       status the target URL returns (default 200)
#   APEXLOAD_SMOKE_DURATION            run length (default 20s)
#   APEXLOAD_SMOKE_TIMEOUT             seconds to wait for the run to end (default 180);
#                                      must be longer than the duration
#   APEXLOAD_SMOKE_POLL_INTERVAL       seconds between status polls (default 2)
#   APEXLOAD_SMOKE_MIN_TRANSACTIONS    transactions a passing run needs (default 2)
#   APEXLOAD_SMOKE_MAX_ERRORS          errors a passing run may have (default 0)
#   APEXLOAD_SMOKE_TEST_NAME           run name (default k8s-distributed-smoke)
#
# The script never stops the run itself: a run stopped through the API ends
# ABORTED, which is not a pass.
set -eu

CONTROLLER_URL="${APEXLOAD_CONTROLLER_URL:-http://127.0.0.1:18080}"
CONTROLLER_URL="${CONTROLLER_URL%/}"
REPO_ROOT=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
DEFAULT_SCRIPT_FILE="$REPO_ROOT/examples/k8s-distributed-smoke.json"
SCRIPT_FILE="${1:-$DEFAULT_SCRIPT_FILE}"
TEST_NAME="${APEXLOAD_SMOKE_TEST_NAME:-k8s-distributed-smoke}"
TEST_DURATION="${APEXLOAD_SMOKE_DURATION:-20s}"
POLL_INTERVAL="${APEXLOAD_SMOKE_POLL_INTERVAL:-2}"
TIMEOUT_SECONDS="${APEXLOAD_SMOKE_TIMEOUT:-180}"
MAX_POLLS="${APEXLOAD_SMOKE_MAX_POLLS:-}"
MIN_TRANSACTIONS="${APEXLOAD_SMOKE_MIN_TRANSACTIONS:-2}"
MAX_ERRORS="${APEXLOAD_SMOKE_MAX_ERRORS:-0}"
TARGET_URL="${APEXLOAD_SMOKE_TARGET_URL:-}"
EXPECT_STATUS="${APEXLOAD_SMOKE_EXPECT_STATUS:-200}"
PROJECT_ID="${APEXLOAD_SMOKE_PROJECT_ID:-}"

die() {
  echo "smoke: $*" >&2
  exit 1
}

require_cmd() {
  command -v "$1" >/dev/null 2>&1 || die "missing required command: $1"
}

require_number() {
  case "$2" in
    '' | *[!0-9]* | ??????????*) die "$1 must be a whole number of at most nine digits, got '$2'" ;;
  esac
}

# require_plain_url NAME URL refuses a URL this script will not print or send
# as given: no scheme, white space, or a user name and password. A port that
# is not a number is how a password holding "/" shows up.
require_plain_url() {
  case "$2" in
    *[[:space:]]*) die "$1 must not contain white space" ;;
    http://?* | https://?*) ;;
    *) die "$1 must start with http:// or https://" ;;
  esac
  plain_authority=$(authority_of "$2")
  plain_port=${plain_authority##*]}
  case "$plain_port" in
    *:*) plain_port=${plain_port##*:} ;;
    *) plain_port=0 ;;
  esac
  case "$plain_authority" in
    *@*) die "$1 must not contain a user name or password" ;;
  esac
  case "$plain_port" in
    '' | *[!0-9]*) die "$1 has a port that is not a number; a user name or password is not allowed in it" ;;
  esac
}

# authority_of URL prints the host[:port] part, with any user:password@ kept.
authority_of() {
  authority=${1#*://}
  printf '%s' "${authority%%[/?#]*}"
}

# header_value NAME VALUE prints VALUE trimmed. A line break is refused: it
# would let the value add request headers of its own.
header_value() {
  case "$2" in
    *"$newline"* | *"$carriage_return"*) die "$1 must not contain line breaks" ;;
  esac
  printf '%s' "$2" | sed 's/^[[:space:]]*//; s/[[:space:]]*$//'
}
newline='
'
carriage_return=$(printf '\r')

require_cmd curl
require_cmd jq

require_number APEXLOAD_SMOKE_TIMEOUT "$TIMEOUT_SECONDS"
require_number APEXLOAD_SMOKE_MIN_TRANSACTIONS "$MIN_TRANSACTIONS"
require_number APEXLOAD_SMOKE_MAX_ERRORS "$MAX_ERRORS"
require_number APEXLOAD_SMOKE_EXPECT_STATUS "$EXPECT_STATUS"
if [ -n "$MAX_POLLS" ]; then
  require_number APEXLOAD_SMOKE_MAX_POLLS "$MAX_POLLS"
fi
case "$POLL_INTERVAL" in
  '' | . | *[!0-9.]* | *.*.*) die "APEXLOAD_SMOKE_POLL_INTERVAL must be a number of seconds, got '$POLL_INTERVAL'" ;;
esac
if [ -n "${APEXLOAD_SMOKE_TARGET_TRANSACTIONS:-}" ]; then
  echo "smoke: APEXLOAD_SMOKE_TARGET_TRANSACTIONS is no longer used; the run now ends on its own. Use APEXLOAD_SMOKE_MIN_TRANSACTIONS for the pass threshold." >&2
fi

case "$CONTROLLER_URL" in
  *@*) die "APEXLOAD_CONTROLLER_URL must not contain a user name or password; use APEXLOAD_BEARER_TOKEN or APEXLOAD_API_KEY" ;;
esac
require_plain_url APEXLOAD_CONTROLLER_URL "$CONTROLLER_URL"
controller_authority=$(authority_of "$CONTROLLER_URL")

[ -f "$SCRIPT_FILE" ] || die "script file not found: $SCRIPT_FILE"
jq -e 'type == "object" and ((has("script") | not) or (.script | type == "object"))' "$SCRIPT_FILE" >/dev/null 2>&1 ||
  die "script file is not a JSON script object: $SCRIPT_FILE"

if [ -n "$TARGET_URL" ]; then
  [ "$#" -eq 0 ] || die "APEXLOAD_SMOKE_TARGET_URL replaces the default script's target; with your own script file, set the target in that file instead"
  require_plain_url APEXLOAD_SMOKE_TARGET_URL "$TARGET_URL"
  # An "@" before the query can be the end of a password that holds "/".
  case "${TARGET_URL%%[?#]*}" in
    *@*) die "APEXLOAD_SMOKE_TARGET_URL must not contain a user name or password; write an @ in the path as %40" ;;
  esac
elif [ -n "${APEXLOAD_SMOKE_EXPECT_STATUS:-}" ]; then
  die "APEXLOAD_SMOKE_EXPECT_STATUS applies only with APEXLOAD_SMOKE_TARGET_URL; otherwise the status check is the one in the script file"
fi

api_key=$(header_value APEXLOAD_API_KEY "${APEXLOAD_API_KEY:-}")
bearer_token=$(header_value APEXLOAD_BEARER_TOKEN "${APEXLOAD_BEARER_TOKEN:-}")

umask 077
work=$(mktemp -d "${TMPDIR:-/tmp}/apexload-smoke.XXXXXX")
trap 'rm -rf "$work"' EXIT
trap 'exit 130' HUP INT TERM
resp_file="$work/response"
header_file="$work/headers"
http_code=000

# Credentials go to curl in a private file, not on its command line.
{
  echo 'Content-Type: application/json'
  if [ -n "$api_key" ]; then
    printf 'X-APEXLoad-API-Key: %s\n' "$api_key"
  fi
  if [ -n "$bearer_token" ]; then
    printf 'Authorization: Bearer %s\n' "$bearer_token"
  fi
} >"$header_file"

# A port-forward on this machine is never reached through a proxy, whatever
# the proxy variables in the environment say.
loopback_controller=0
case "$controller_authority" in
  127.0.0.1 | 127.0.0.1:* | localhost | localhost:* | '[::1]' | '[::1]:'*) loopback_controller=1 ;;
esac

# api METHOD PATH [BODY_FILE] leaves the status in $http_code (000 when the
# controller could not be reached) and the body in $resp_file.
api() {
  api_method=$1
  api_path=$2
  api_body=${3:-}
  : >"$resp_file"
  set -- -sS -o "$resp_file" -w '%{http_code}' -X "$api_method" -H "@$header_file" \
    --connect-timeout 10 --max-time 60
  if [ -n "$api_body" ]; then
    set -- "$@" --data-binary "@$api_body"
  fi
  if [ "$loopback_controller" -eq 1 ]; then
    set -- "$@" --noproxy '*'
  fi
  http_code=$(curl "$@" "$CONTROLLER_URL$api_path" 2>"$work/curl-error") || http_code=000
  case "$http_code" in
    [0-9][0-9][0-9]) ;;
    *) http_code=000 ;;
  esac
}

api_failed() {
  echo "smoke: $1 $2 returned HTTP $http_code" >&2
  if [ -s "$resp_file" ]; then
    head -c 2000 "$resp_file" >&2
    echo >&2
  fi
  case "$http_code" in
    000)
      if [ -s "$work/curl-error" ]; then
        cat "$work/curl-error" >&2
      fi
      echo "smoke: could not reach the controller at $CONTROLLER_URL; check the port-forward or APEXLOAD_CONTROLLER_URL" >&2
      ;;
    401 | 403)
      echo "smoke: the controller refused the request; set APEXLOAD_BEARER_TOKEN or APEXLOAD_API_KEY for an account that may create and run tests, and APEXLOAD_SMOKE_PROJECT_ID for its project" >&2
      ;;
    503)
      echo "smoke: the controller is not ready to run tests; in an HA install, send the smoke test through the ingress URL so it reaches the active controller" >&2
      ;;
  esac
  exit 1
}

api_must() {
  api "$@"
  case "$http_code" in
    2??) ;;
    *) api_failed "$1" "$2" ;;
  esac
}

# created_id WHAT prints the id in the response, or stops when the response is
# not the controller's JSON: a login page from an ingress or SSO proxy answers
# 200 too.
created_id() {
  if created=$(jq -r 'if type == "object" then (.id // "" | tostring) else "" end' "$resp_file" 2>/dev/null) && [ -n "$created" ]; then
    printf '%s' "$created"
    return 0
  fi
  echo "smoke: the controller answered HTTP $http_code without a $1 id:" >&2
  head -c 400 "$resp_file" >&2
  echo >&2
  die "is $CONTROLLER_URL the controller, and not a login or proxy page in front of it?"
}

# Build the script upload: accept a bare script or the {script} wrapper, add
# the project, and point the default script at the chosen target.
jq --arg url "$TARGET_URL" --argjson status "$EXPECT_STATUS" --arg project "$PROJECT_ID" '
  (if has("script") then . else {script: .} end)
  | if $project != "" then .project_id = $project else . end
  | if $url != "" then
      ($url | capture("^(?<base>https?://[^/?#]+)(?<rest>[^#]*)")) as $target
      | .script.config.base_url = $target.base
      | .script.actions |= map(
          .target = (if $target.rest == "" then "/"
                     elif ($target.rest | startswith("?")) then "/" + $target.rest
                     else $target.rest end)
          | if has("assertions") then
              .assertions |= map(if .type == "status_code" then .expected = $status else . end)
            else . end)
    else . end
' "$SCRIPT_FILE" >"$work/script.json" 2>"$work/jq-error" || {
  cat "$work/jq-error" >&2
  die "could not build the smoke script from $SCRIPT_FILE"
}
[ -s "$work/script.json" ] || die "could not build the smoke script from $SCRIPT_FILE; check APEXLOAD_SMOKE_TARGET_URL"

# The name printed for the target never includes a user name or password that
# a script file of your own may carry in its base URL.
target_base=$(jq -r '
  (.script.config | if type == "object" then .base_url else null end)
  | if type == "string" and . != "" then sub("://[^/?#]*@"; "://") else "the script target" end
  | if test("@") then "the script target" else . end
' "$work/script.json" 2>/dev/null) || die "could not read the target from $SCRIPT_FILE"
echo "controller=$CONTROLLER_URL"
echo "target=$target_base"

api_must POST /api/v1/scripts "$work/script.json"
script_id=$(created_id script)

jq -n --arg name "$TEST_NAME" --arg duration "$TEST_DURATION" --arg script_id "$script_id" \
  --arg project "$PROJECT_ID" '
  {
    name: $name,
    duration: $duration,
    groups: [
      {name: "generator-a", script_id: $script_id, vusers: 1, ramp_up: "1s"},
      {name: "generator-b", script_id: $script_id, vusers: 1, ramp_up: "1s"}
    ]
  }
  | if $project != "" then .project_id = $project else . end
' >"$work/test.json"

api_must POST /api/v1/tests "$work/test.json"
test_id=$(created_id test)

echo '{}' >"$work/empty.json"
api_must POST "/api/v1/tests/$test_id/start" "$work/empty.json"

echo "script_id=$script_id"
echo "test_id=$test_id"

# One line per poll: state, run totals, and each group's transactions (-1 when
# the controller does not report that group). The run totals are cumulative;
# the plain totals cover only the latest interval and are the fallback.
# shellcheck disable=SC2016 # the dollar names below are jq variables
poll_summary='
  def count: if type == "number" then (if . > 999999999 then 999999999 else floor end) else 0 end;
  def group_count($groups; $name):
    if ($groups | type) == "object" and ($groups[$name] | type) == "object"
       and ($groups[$name].run_transactions | type) == "number"
    then ($groups[$name].run_transactions | count) else -1 end;
  if type != "object" then error("not an object") else . end
  | (.live_metrics | if type == "object" then . else {} end) as $metrics
  | [
      (.status | if type == "string" and . != "" then ascii_upcase else "UNKNOWN" end),
      (($metrics.run_total_transactions // $metrics.total_transactions) | count),
      (($metrics.run_total_errors // $metrics.total_errors) | count),
      group_count($metrics.groups; "generator-a"),
      group_count($metrics.groups; "generator-b")
    ]
  | map(tostring) | join(" ")
'

started_at=$(date +%s)
poll=1
test_state=""
transactions=0
errors=0
group_a=-1
group_b=-1
while :; do
  api GET "/api/v1/tests/$test_id"
  case "$http_code" in
    2??)
      if summary=$(jq -r "$poll_summary" "$resp_file" 2>/dev/null) && [ -n "$summary" ]; then
        # The controller can report zero on the last poll of a finished run,
        # so keep the highest value seen.
        IFS=' ' read -r test_state seen_transactions seen_errors seen_a seen_b <<SUMMARY
$summary
SUMMARY
        [ "$seen_transactions" -gt "$transactions" ] && transactions=$seen_transactions
        [ "$seen_errors" -gt "$errors" ] && errors=$seen_errors
        [ "$seen_a" -gt "$group_a" ] && group_a=$seen_a
        [ "$seen_b" -gt "$group_b" ] && group_b=$seen_b
        echo "poll_${poll} state=$test_state transactions=$transactions errors=$errors"
        case "$test_state" in
          COMPLETE | COMPLETED)
            break
            ;;
          FAILED | ABORTED | STOPPED | ERROR | CANCELLED)
            jq -c '{id, status, error, stopped_by_subject}' "$resp_file" >&2
            die "the run ended $test_state; a passing run ends COMPLETE"
            ;;
        esac
      else
        echo "poll_${poll} controller answered HTTP $http_code without run status JSON; retrying" >&2
      fi
      ;;
    *)
      echo "poll_${poll} controller returned HTTP $http_code; retrying" >&2
      ;;
  esac
  elapsed=$(($(date +%s) - started_at))
  if [ "$elapsed" -ge "$TIMEOUT_SECONDS" ] || { [ -n "$MAX_POLLS" ] && [ "$poll" -ge "$MAX_POLLS" ]; }; then
    die "timed out after ${elapsed}s waiting for run $test_id to end (last state: ${test_state:-unknown}). APEXLOAD_SMOKE_TIMEOUT must be longer than the run's duration ($TEST_DURATION). The run may still be going, so stop it in the dashboard or with POST /api/v1/tests/$test_id/abort"
  fi
  sleep "$POLL_INTERVAL"
  poll=$((poll + 1))
done

unreachable_hint="check that the firewall or proxy allows it, the proxy mode and CA bundle on the generators, the expected status, and that it answers within the script's response-time limit; set APEXLOAD_SMOKE_TARGET_URL to a URL the cluster may reach"
if [ "$transactions" -lt "$MIN_TRANSACTIONS" ]; then
  die "the run ended COMPLETE with $transactions transactions (need $MIN_TRANSACTIONS). The generators could not get a passing response from $target_base: $unreachable_hint"
fi
if [ "$group_a" -lt 0 ] && [ "$group_b" -lt 0 ]; then
  echo "smoke: the controller reported no per-group counts, so only the run total was checked" >&2
else
  for group_result in "generator-a=$group_a" "generator-b=$group_b"; do
    if [ "${group_result#*=}" -le 0 ]; then
      die "group ${group_result%%=*} recorded no transactions while the run as a whole recorded $transactions. The generator that ran it could not get a passing response from $target_base: $unreachable_hint"
    fi
  done
fi
if [ "$errors" -gt "$MAX_ERRORS" ]; then
  die "the run ended COMPLETE with $errors errors (allowed: $MAX_ERRORS) and $transactions transactions against $target_base; open run $test_id in the dashboard for the failing requests"
fi

echo "smoke_test=passed state=$test_state transactions=$transactions errors=$errors"
