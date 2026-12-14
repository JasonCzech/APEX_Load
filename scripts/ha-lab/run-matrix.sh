#!/usr/bin/env bash
# run-matrix.sh <instance 1-10> "<scenario> [run_scenario.py options]" ...
# Runs the listed scenarios one after another on one lab instance, skipping
# repetitions that already have a verdict, and appends one line per repetition
# to docs/qa/ha-audit/evidence/batch-<instance>.log. Start one per instance to
# run parts of the matrix side by side.
set -uo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
instance="$1"; shift
log="$here/../../docs/qa/ha-audit/evidence/batch-$instance.log"
mkdir -p "$(dirname "$log")"
for item in "$@"; do
  # shellcheck disable=SC2086  # each item is "<scenario> <options>"
  HALAB_INSTANCE="$instance" python3 "$here/run_scenario.py" $item --skip-existing 2>&1 | grep --line-buffered -E " rep-[0-9]+ | SKIPPED: |lab error|unknown scenario|Traceback|Error" >> "$log"
done
echo "$(date -u +%FT%TZ) instance $instance finished: $*" >> "$log"
