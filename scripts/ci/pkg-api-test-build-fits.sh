#!/usr/bin/env bash
# Exits 0 when this runner has the memory to compile pkg/api's test binary and
# 3 when it does not; any other status is an error the caller must not read as
# a skip:
#
#   if scripts/ci/pkg-api-test-build-fits.sh; then
#     scripts/ci/go-test-api.sh ...
#   elif (($? != 3)); then
#     exit 1
#   fi
#
# The callers compile only the pkg/api test files their selections use
# (scripts/ci/go-test-api.sh): the HAR selection peaked at 6.3 GB, a full
# lane group at 9-13 GB and all of the package's tests at once at 18-22 GB
# (go1.26.12, darwin/arm64, 12/14).
# Hosted arm64 macOS runners have 7 GB in all, shared with the system and the
# runner, where a compile swaps for hours until the job's timeout. Those legs
# leave pkg/api to the Linux and Windows (16 GB) legs.
set -euo pipefail

required=$((10 << 30))
case "$(uname -s)" in
  Darwin) total=$(sysctl -n hw.memsize) ;;
  # Hosted Linux and Windows runners have 16 GB for public repositories (8 GB
  # for private ones, where the compile fails loudly rather than skipping).
  *) exit 0 ;;
esac
if ((total < required)); then
  echo "::notice::Skipping pkg/api tests: compiling even a selection of its tests needs several GB, too much for this runner's $((total >> 30)) GB. The desktop workflow's Linux and Windows legs run them."
  exit 3
fi
