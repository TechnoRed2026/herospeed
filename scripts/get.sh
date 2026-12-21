#!/usr/bin/env bash
# curl -fsSL https://raw.githubusercontent.com/TechnoRed2026/herospeed/main/scripts/get.sh | bash
#
# Installs herospeed for the current user. It uses a prebuilt release when one
# exists and otherwise builds from source, downloading a Go toolchain if needed.
# Env: HEROSPEED_TAG=vX.Y.Z   install that release/tag
#      HEROSPEED_SOURCE=1     always build from source (latest main)
#      HEROSPEED_BIN=PATH     install location (default ~/.local/bin/herospeed)
set -euo pipefail

repo=TechnoRed2026/herospeed
module=github.com/TechnoRed2026/herospeed/cmd/herospeed
fail() { printf '  [x] %s\n' "$1" >&2; exit 1; }
info() { printf '  [*] %s\n' "$1"; }

target="${HEROSPEED_BIN:-$HOME/.local/bin/herospeed}"
tag="${HEROSPEED_TAG:-}"
[ -z "$tag" ] || [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail 'Expected HEROSPEED_TAG=vX.Y.Z'
command -v curl >/dev/null || fail 'curl is required.'

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) fail 'Unsupported OS. On Windows use the PowerShell installer.' ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) arch= ;;
esac

tmp=$(mktemp -d "${TMPDIR:-/tmp}/herospeed.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT

get() {
  curl --proto '=https' --proto-redir '=https' -fsSL --connect-timeout 15 --max-time 600 -o "$2" "$1"
}

sha256_of() {
  if command -v sha256sum >/dev/null; then sha256sum <"$1"; else shasum -a 256 <"$1"; fi | awk '{print $1}'
}

finish() {
  mkdir -p "$(dirname "$target")"
  mv -f "$1" "$target"
  info "Installed $target"
  case ":$PATH:" in
    *":$(dirname "$target"):"*) ;;
    *)
      info "Add it to your PATH:  echo 'export PATH=\"\$PATH:$(dirname "$target")\"' >> ~/.bashrc && source ~/.bashrc"
      ;;
  esac
  info "Run: herospeed"
  exit 0
}

# Prebuilt release: returns non-zero (quietly) when there is none for this system.
try_release() {
  [ -n "$arch" ] && command -v unzip >/dev/null || return 1
  local asset="herospeed_${os}_${arch}.zip" base expected
  base="https://github.com/$repo/releases/latest/download"
  [ -z "$tag" ] || base="https://github.com/$repo/releases/download/$tag"
  get "$base/checksums.txt" "$tmp/checksums.txt" 2>/dev/null || return 1
  expected=$(awk -v name="$asset" '$2 == name {print $1}' "$tmp/checksums.txt")
  [[ "$expected" =~ ^[0-9a-f]{64}$ ]] || return 1
  info "Downloading $asset and verifying SHA-256..."
  get "$base/$asset" "$tmp/archive.zip" || return 1
  [ "$(sha256_of "$tmp/archive.zip")" = "$expected" ] || fail 'SHA-256 mismatch; refusing to install.'
  unzip -p "$tmp/archive.zip" herospeed >"$tmp/herospeed"
  chmod 755 "$tmp/herospeed"
  "$tmp/herospeed" version >/dev/null || return 1
  finish "$tmp/herospeed"
}

go_ok() { # a Go new enough (1.21+) to fetch the toolchain the module asks for
  local v
  v=$("$1" env GOVERSION 2>/dev/null) || return 1
  [[ "$v" =~ ^go1\.([0-9]+) ]] && [ "${BASH_REMATCH[1]}" -ge 21 ]
}

# Download the official Go toolchain into ~/.local/share/herospeed, verified
# against the checksum published on go.dev.
bootstrap_go() {
  [ -n "$arch" ] || fail "No Go toolchain download for this CPU; install Go from https://go.dev/dl"
  command -v tar >/dev/null || fail 'tar is required to unpack Go.'
  local ver file sum home="${XDG_DATA_HOME:-$HOME/.local/share}/herospeed"
  info "Go 1.21+ not found; downloading the official Go toolchain (about 70 MB)..."
  ver=$(curl --proto '=https' -fsSL --connect-timeout 15 'https://go.dev/VERSION?m=text' | head -n1)
  [[ "$ver" =~ ^go[0-9]+\.[0-9]+(\.[0-9]+)?$ ]] || fail 'Could not determine the current Go version.'
  file="$ver.$os-$arch.tar.gz"
  get "https://go.dev/dl/?mode=json" "$tmp/go.json" || fail 'Could not fetch Go checksums from go.dev.'
  sum=$(tr -d ' \n' <"$tmp/go.json" | grep -o "\"filename\":\"$file\"[^}]*" | grep -o '"sha256":"[0-9a-f]\{64\}"' | head -n1 | cut -d'"' -f4 || true)
  [[ "$sum" =~ ^[0-9a-f]{64}$ ]] || fail "No checksum for $file on go.dev."
  get "https://go.dev/dl/$file" "$tmp/go.tgz" || fail 'Could not download the Go toolchain.'
  [ "$(sha256_of "$tmp/go.tgz")" = "$sum" ] || fail 'Go toolchain SHA-256 mismatch; refusing to use it.'
  rm -rf "$home/go"
  mkdir -p "$home"
  tar -C "$home" -xzf "$tmp/go.tgz"
  GO="$home/go/bin/go"
  [ -x "$GO" ] || fail 'The Go toolchain did not unpack as expected.'
}

from_source() {
  local gobin="$tmp/gobin" ref=main
  [ -z "$tag" ] || ref="$tag"
  GO=
  if command -v go >/dev/null && go_ok go; then
    GO=$(command -v go)
  elif [ -x "${XDG_DATA_HOME:-$HOME/.local/share}/herospeed/go/bin/go" ] && go_ok "${XDG_DATA_HOME:-$HOME/.local/share}/herospeed/go/bin/go"; then
    GO="${XDG_DATA_HOME:-$HOME/.local/share}/herospeed/go/bin/go"
  else
    bootstrap_go
  fi
  info "Building herospeed@$ref from source with $("$GO" version | awk '{print $3}')..."
  mkdir -p "$gobin"
  GOBIN="$gobin" CGO_ENABLED=0 GOTOOLCHAIN=auto GOFLAGS=-trimpath GOPROXY="https://proxy.golang.org,direct" \
    "$GO" install "$module@$ref" ||
    fail "Build failed. If the message mentions a missing module or checksum, try again in a minute."
  [ -x "$gobin/herospeed" ] || fail 'The build did not produce a binary.'
  finish "$gobin/herospeed"
}

if [ -x "$target" ] && [ "${HEROSPEED_SOURCE:-}" != 1 ]; then
  info "Already installed; updating..."
  if [ -n "$tag" ]; then set -- update --tag "$tag"; else set -- update; fi
  "$target" "$@" && exit 0
  fail 'Update failed. To rebuild from source instead: HEROSPEED_SOURCE=1 bash <(curl -fsSL https://raw.githubusercontent.com/TechnoRed2026/herospeed/main/scripts/get.sh)'
fi

if [ "${HEROSPEED_SOURCE:-}" != 1 ]; then try_release || info "No prebuilt release yet; building from source."; fi
from_source
