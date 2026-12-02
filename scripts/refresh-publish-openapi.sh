#!/usr/bin/env bash
set -euo pipefail

if [[ $# != 1 ]]; then
  echo "Usage: $0 <Core OpenAPI JSON URL>" >&2
  exit 1
fi

cd "$(dirname "$0")/.."
spec="$(mktemp)"
snapshot="$(mktemp)"
trap 'rm -f "$spec" "$snapshot"' EXIT

curl -fsS "$1" -o "$spec"
jq -e '
  .paths |= with_entries(select(.key == "/v1/public-uis" or (.key | startswith("/v1/public-uis/"))))
  | .components.schemas |= with_entries(select(.key | IN("DeclareUiBundleInput", "DeclaredUiBundle", "PublicUiListing", "UiBundleUpload")))
  | select(.paths["/v1/public-uis/{slug}/bundles"].post.operationId == "declarePublicUiBundle")
  | select(.paths["/v1/public-uis/{slug}/bundles/{bundleVersion}/publish"].put.operationId == "publishPublicUiBundle")
  | select(.components.schemas.DeclareUiBundleInput.properties.scrollRef.type == "string")
' "$spec" > "$snapshot"
cp "$snapshot" api/publish.openapi.json
make generate-publish-api
