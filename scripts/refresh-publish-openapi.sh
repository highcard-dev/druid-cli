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
  .paths |= with_entries(select(.key | IN(
    "/v1/apps", "/v1/apps/mine", "/v1/apps/deployments/{id}", "/v1/apps/{id}",
    "/v1/apps/{id}/appearance/{kind}", "/v1/apps/{id}/bundles", "/v1/apps/{id}/bundles/{bundleVersion}/publish"
  )))
  | .components.schemas |= with_entries(select(.key | IN(
    "DeclareUiBundleInput", "DeclaredUiBundle", "CreateAppInput", "AppAppearanceInput",
    "EditAppInput", "AppImageUpload", "AppView", "UiBundleUpload"
  )))
  | (.components.schemas[] | .properties[] | select(.nullable == true))["x-omitempty"] = true
  | select(.paths["/v1/apps/{id}/bundles"].post.operationId == "declareAppBundle")
  | select(.paths["/v1/apps/{id}/bundles/{bundleVersion}/publish"].put.operationId == "publishAppBundle")
  | select(.paths["/v1/apps/{id}/appearance/{kind}"].post.operationId == "uploadAppAppearanceImage")
  | select(.components.schemas.DeclareUiBundleInput.properties.wasmPath.type == "string")
  | select(.components.schemas.DeclareUiBundleInput.properties.assets.items.type == "string")
' "$spec" > "$snapshot"
cp "$snapshot" api/publish.openapi.json
make generate-publish-api
