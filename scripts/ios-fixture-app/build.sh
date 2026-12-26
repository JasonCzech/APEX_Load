#!/usr/bin/env bash
# Builds the iPad fixture app for the simulator and installs it.
#
#   scripts/ios-fixture-app/build.sh [output directory] [simulator]
#
# The output directory defaults to a new temporary one, the simulator to the
# booted one. INSTALL=0 builds the app without installing it.
set -euo pipefail

source_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
out="${1:-$(mktemp -d)}"
simulator="${2:-booted}"
app="$out/ApexFixture.app"

mkdir -p "$app"
cp "$source_dir/Info.plist" "$app/Info.plist"
xcrun --sdk iphonesimulator swiftc -O -target "$(uname -m)-apple-ios17.0-simulator" \
  -swift-version 5 -o "$app/ApexFixture" "$source_dir/main.swift"
codesign --force --sign - "$app"
echo "built $app"

if [[ "${INSTALL:-1}" != "0" ]]; then
  xcrun simctl install "$simulator" "$app"
  echo "installed com.apexload.fixture on $simulator"
fi
