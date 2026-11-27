#!/usr/bin/env bash
# run-scenario.sh <scenario-id> [--reps N] [--seed S] [--policy fail|continue|both] [--profile reduced|full]
# Thin wrapper around run_scenario.py: clean stack, seed, inject, collect evidence, check invariants.
set -euo pipefail
exec python3 "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/run_scenario.py" "$@"
