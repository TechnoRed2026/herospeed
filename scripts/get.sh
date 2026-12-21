#!/usr/bin/env bash
# curl -fsSL https://raw.githubusercontent.com/TechnoRed2026/herospeed/main/scripts/get.sh | bash
# Env: HEROSPEED_TAG=vX.Y.Z  HEROSPEED_BIN=/path/to/herospeed
set -euo pipefail

repo=TechnoRed2026/herospeed
fail() { printf '  [x] %s\n' "$1" >&2; exit 1; }
info() { printf '  [*] %s\n' "$1"; }

target="${HEROSPEED_BIN:-$HOME/.local/bin/herospeed}"
tag="${HEROSPEED_TAG:-}"
[ -z "$tag" ] || [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail 'Expected HEROSPEED_TAG=vX.Y.Z'

# Already installed: let the program update itself (it verifies checksums too).
if [ -x "$target" ]; then
  if [ -n "$tag" ]; then exec "$target" update --tag "$tag"; fi
  exec "$target" update
fi

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) fail 'Unsupported OS. On Windows use the PowerShell installer.' ;;
esac
case "$(uname -m)" in
  x86_64|amd64) arch=amd64 ;;
  arm64|aarch64) arch=arm64 ;;
  *) fail 'No prebuilt release for this CPU. With Go installed: go install github.com/TechnoRed2026/herospeed/cmd/herospeed@latest' ;;
esac
command -v curl >/dev/null || fail 'curl is required.'
command -v unzip >/dev/null || fail 'unzip is required.'

asset="herospeed_${os}_${arch}.zip"
base="https://github.com/$repo/releases/latest/download"
[ -z "$tag" ] || base="https://github.com/$repo/releases/download/$tag"

tmp=$(mktemp -d "${TMPDIR:-/tmp}/herospeed.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT
get() {
  curl --proto '=https' --proto-redir '=https' -fsSL --connect-timeout 15 --max-time 300 -o "$2" "$1" ||
    fail "Could not download $1 (is there a release yet? Otherwise: go install github.com/$repo/cmd/herospeed@latest)"
}

info "Downloading $asset and verifying SHA-256..."
get "$base/checksums.txt" "$tmp/checksums.txt"
expected=$(awk -v name="$asset" '$2 == name {print $1}' "$tmp/checksums.txt")
[[ "$expected" =~ ^[0-9a-f]{64}$ ]] || fail 'Missing or invalid checksum.'
get "$base/$asset" "$tmp/archive.zip"
if command -v sha256sum >/dev/null; then actual=$(sha256sum <"$tmp/archive.zip"); else actual=$(shasum -a 256 <"$tmp/archive.zip"); fi
[ "${actual%% *}" = "$expected" ] || fail 'SHA-256 mismatch; refusing to install.'

unzip -p "$tmp/archive.zip" herospeed >"$tmp/herospeed"
chmod 755 "$tmp/herospeed"
"$tmp/herospeed" version >/dev/null || fail 'The downloaded binary does not run on this system.'
mkdir -p "$(dirname "$target")"
mv -f "$tmp/herospeed" "$target"
info "Installed $target"
case ":$PATH:" in
  *":$(dirname "$target"):"*) ;;
  *) info "Add $(dirname "$target") to your PATH, then run: herospeed" ;;
esac
