#!/usr/bin/env bash
set -euo pipefail
npm whoami >/dev/null
tag=latest
if [[ $MAKE_LATEST != true ]]; then tag=staged; fi
# Publish the launcher last. On retry verify the integrity of completed uploads.
for package in bin/npm/*/package.json; do
  if [[ $package == bin/npm/cli/package.json ]]; then continue; fi
  packages+=("$package")
done
for package in "${packages[@]}" bin/npm/cli/package.json; do
  name=$(node -p "require('./$package').name")
  tarball="bin/npm/${name#@}"
  tarball="${tarball%/*}-${name##*/}-${VERSION#v}.tgz"
  integrity=$(npm view "$name@${VERSION#v}" dist.integrity --prefer-online 2>/dev/null || true)
  if [[ -z "$integrity" ]]; then
    npm publish "$tarball" --access public --tag "$tag"
  else
    [[ "$integrity" == "sha512-$(openssl dgst -sha512 -binary "$tarball" | openssl base64 -A)" ]]
  fi
done
