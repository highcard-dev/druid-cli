#!/usr/bin/env bash
set -euo pipefail
mkdir -p bin/release
for target in linux/amd64 linux/arm64 darwin/arm64 darwin/amd64 windows/amd64; do
  os=${target%/*}
  arch=${target#*/}
  file=bin/release/druid-$os-$arch
  if [[ $os == windows ]]; then file+=.exe; fi
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath \
    -ldflags "-X github.com/highcard-dev/druid-cli/internal.Version=${VERSION:?}" -o "$file" ./cmd/druid
done
