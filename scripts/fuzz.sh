#!/bin/sh
# Tries random input on everything that reads files we do not trust.
# Usage: scripts/fuzz.sh 30s
set -eu
cd "$(dirname "$0")/.."
for name in $(go test -list '^Fuzz' ./cmd/ruleseal | grep '^Fuzz'); do
  echo "== $name"
  go test -run '^$' -fuzz "^$name\$" -fuzztime "${1:-30s}" -fuzzminimizetime 1x ./cmd/ruleseal
done
