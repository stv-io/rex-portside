#!/bin/sh
# Puts the released program that belongs to this checkout in bin/portside. Amber runs it
# as the plugin's build step. To compile it instead: go build -o bin/portside ./cmd/portside
set -eu
cd "$(dirname "$0")/.."
version=$(cat cmd/portside/VERSION)
from=${PORTSIDE_RELEASES:-https://github.com/stv-io/rex-portside/releases/download}/v$version

case $(uname -s) in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) echo "portside: no release for $(uname -s)" >&2; exit 1 ;;
esac
case $(uname -m) in
  arm64 | aarch64) arch=arm64 ;;
  x86_64 | amd64) arch=amd64 ;;
  *) echo "portside: no release for $(uname -m)" >&2; exit 1 ;;
esac
name=rex-portside_${version}_${os}_${arch}.tar.gz

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL -o "$tmp/$name" "$from/$name"
curl -fsSL -o "$tmp/checksums.txt" "$from/checksums.txt"
want=$(awk -v name="$name" '$2 == name { print $1 }' "$tmp/checksums.txt")
if command -v sha256sum >/dev/null; then got=$(sha256sum "$tmp/$name"); else got=$(shasum -a 256 "$tmp/$name"); fi
if [ -z "$want" ] || [ "${got%% *}" != "$want" ]; then
  echo "portside: $name doesn't match its checksum; nothing was installed" >&2
  exit 1
fi

tar -xzf "$tmp/$name" -C "$tmp"
mkdir -p bin
# Replaced in one step, so an open panel keeps running the old one.
cp "$tmp/rex-portside/bin/portside" bin/portside.new
mv bin/portside.new bin/portside
echo "portside $version is in $(pwd)/bin"
