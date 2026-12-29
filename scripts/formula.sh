#!/bin/sh
# Prints the Homebrew formula for this version: formula.sh SHA256_OF_THE_SOURCE_ARCHIVE
set -eu
cd "$(dirname "$0")/.."
sed -e "s/@VERSION@/$(cat cmd/portside/VERSION)/" -e "s/@SHA256@/${1:?the sha256 of the source archive}/" \
  packaging/homebrew/rex-portside.rb.in
