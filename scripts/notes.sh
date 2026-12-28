#!/bin/sh
# Prints the part of CHANGELOG.md about one version. Usage: scripts/notes.sh v0.1.0
set -eu
cd "$(dirname "$0")/.."
version=${1:?version, such as v0.1.0}
notes=$(awk -v v="## ${version#v}" '/^## /{on = ($0 == v || index($0, v " ") == 1); next} on' CHANGELOG.md)
[ -n "$notes" ] || { echo "CHANGELOG.md says nothing about ${version#v}" >&2; exit 1; }
printf '%s\n' "$notes"
