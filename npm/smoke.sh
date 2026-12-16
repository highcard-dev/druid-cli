#!/usr/bin/env bash
set -euo pipefail
version=${VERSION#v}
platform=$(node -p "process.platform + '-' + process.arch")
root="$PWD/bin/npm/highcard-dev-druid-cli"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
npm install --ignore-scripts --no-audit --no-fund --offline \
  "$root-$version.tgz" "$root-$platform-$version.tgz"
npx --offline druid version 2>&1 | grep -F "$VERSION"
npx --offline druid templates list 2>&1 | grep -F shared-counter
npx --offline druid init --help
