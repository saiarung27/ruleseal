#!/bin/sh
# Installs ruleseal for this user, without sudo:
#   curl -fsSL https://raw.githubusercontent.com/saiarung27/ruleseal/main/install.sh | sh
# It downloads one program from the GitHub release, checks it against the
# published SHA-256 list, and puts it in ~/.local/bin. Nothing else is changed.
# RULESEAL_VERSION picks a version, RULESEAL_BIN another folder.
set -eu

main() {
  version=${RULESEAL_VERSION:-latest}
  bin=${RULESEAL_BIN:-$HOME/.local/bin}
  releases=${RULESEAL_RELEASES:-https://github.com/saiarung27/ruleseal/releases}

  case $(uname -s) in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    *) fail "this script is for Linux and macOS. For Windows, download ruleseal-windows-amd64.exe from $releases" ;;
  esac
  case $(uname -m) in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) fail "there is no program for $(uname -m). You can build it with Go, see the README" ;;
  esac
  name=ruleseal-$os-$arch
  if [ "$version" = latest ]; then from=$releases/latest/download; else from=$releases/download/$version; fi

  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  curl -fsSL -o "$tmp/$name" "$from/$name" || fail "could not download $from/$name"
  curl -fsSL -o "$tmp/SHA256SUMS" "$from/SHA256SUMS" || fail "could not download the list of checksums"
  want=$(awk -v n="$name" '$2 == n { print $1 }' "$tmp/SHA256SUMS")
  if command -v sha256sum >/dev/null; then got=$(sha256sum "$tmp/$name"); else got=$(shasum -a 256 "$tmp/$name"); fi
  [ -n "$want" ] && [ "$want" = "${got%% *}" ] || fail "the download does not match its checksum, so nothing was installed"

  mkdir -p "$bin"
  chmod 755 "$tmp/$name"
  mv "$tmp/$name" "$bin/.ruleseal.new" && mv "$bin/.ruleseal.new" "$bin/ruleseal"
  echo "Installed $("$bin/ruleseal" version) in $bin"
  case ":$PATH:" in
    *":$bin:"*) echo "Next, in your repository:  ruleseal init" ;;
    *) echo "$bin is not on your PATH yet. Add this line to your shell's start file, then open a new terminal:"
       echo "  export PATH=\"$bin:\$PATH\"" ;;
  esac
}

fail() {
  echo "ruleseal: $1" >&2
  exit 1
}

main # the last line, so a download that breaks off half-way does nothing
