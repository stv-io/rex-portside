#!/bin/sh
# Builds the files of a release into dist/: an archive per platform, laid out like the
# repo, and their checksums.
set -eu
cd "$(dirname "$0")/.."
version=$(cat cmd/portside/VERSION)
rm -rf dist
for platform in darwin/arm64 darwin/amd64 linux/arm64 linux/amd64; do
  os=${platform%/*} arch=${platform#*/}
  dir=dist/$os-$arch/rex-portside
  mkdir -p "$dir/bin"
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags="-s -w" -o "$dir/bin/portside" ./cmd/portside
  cp -R lua README.md CHANGELOG.md LICENSE THIRD_PARTY_LICENSES "$dir/"
  tar -czf "dist/rex-portside_${version}_${os}_${arch}.tar.gz" -C "dist/$os-$arch" rex-portside
  rm -r "dist/$os-$arch"
done
cd dist
if command -v sha256sum >/dev/null; then sha256sum -- *.tar.gz; else shasum -a 256 -- *.tar.gz; fi > checksums.txt
cat checksums.txt
