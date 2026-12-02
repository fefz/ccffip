#!/bin/sh
# Rebuild the recovered corresponding source; does not install/start CFData.
set -eu
BASE=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
DEST=${1:?Usage: sh rebuild.sh NEW_BUILD_DIRECTORY}
[ ! -e "$DEST" ] || { printf '%s\n' 'Refusing an existing build directory' >&2; exit 1; }
mkdir -p "$DEST"
git -C "$DEST" init -q
git -C "$DEST" remote add origin https://github.com/PoemMisty/CFData-WEB.git
git -C "$DEST" fetch --depth=1 origin 227dbf43025ca4b16f94c3ddde48307d30c52c76
git -C "$DEST" checkout --detach -q FETCH_HEAD
git -C "$DEST" apply "$BASE/native-local-changes.patch"
cd "$DEST/combined_refactor"
GOTOOLCHAIN=go1.25.4 go test ./...
GOTOOLCHAIN=go1.25.4 CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOAMD64=v1 go build -trimpath -ldflags='-s -w' -o ../cfdata-web-linux-amd64 .
cd ..
printf '%s\n' '775d67ed4307c0f96bae2681365978c0b79c41a4243877d1844f08c73bfd6d41  cfdata-web-linux-amd64' | sha256sum -c -
