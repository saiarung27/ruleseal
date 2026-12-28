#!/bin/sh
# Builds every program into dist/, the same way on every computer.
# Usage: scripts/release.sh v0.1.0
set -eu
cd "$(dirname "$0")/.."
version=${1:?version, such as v0.1.0}
rm -rf dist && mkdir dist
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    name=ruleseal-$os-$arch
    [ $os = windows ] && name=$name.exe
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch GOFLAGS=-mod=readonly \
      go build -trimpath -ldflags "-s -w -X main.version=${version#v}" -o "dist/$name" ./cmd/ruleseal
  done
done
cp LICENSE THIRD_PARTY_LICENSES dist/
cd dist
if command -v sha256sum >/dev/null; then sha256sum ruleseal-* >SHA256SUMS; else shasum -a 256 ruleseal-* >SHA256SUMS; fi
