#!/bin/sh
# Every check that needs no test run. Usage: scripts/lint.sh
set -eu
cd "$(dirname "$0")/.."
bad=$(gofmt -l .)
[ -z "$bad" ] || { echo "Run gofmt -w on: $bad"; exit 1; }
go mod tidy -diff
go mod verify
tools=$(mktemp -d)
trap 'rm -rf "$tools"' EXIT
GOBIN=$tools go install honnef.co/go/tools/cmd/staticcheck@v0.8.2
for os in linux darwin windows; do
  echo "vet and staticcheck: $os"
  GOOS=$os go vet ./...
  GOOS=$os "$tools/staticcheck" ./...
done
if command -v shellcheck >/dev/null; then shellcheck install.sh scripts/*.sh; else echo "shellcheck is not installed, skipped"; fi
echo "Lint passed."
