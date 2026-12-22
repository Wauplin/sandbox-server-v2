#!/bin/bash
# Build the patched gVisor (plain-Go branch) into $1. Needs git and Go >= 1.27.
set -euo pipefail
OUT=$(realpath -m "${1:?usage: build.sh <out dir>}"); HERE=$(cd "$(dirname "$0")" && pwd)
COMMIT=8900a51732e1e09fe61d9645e0cb4f75ae8404f7   # branch `go`, 2026-12-22
SRC=${GVISOR_SRC:-$HERE/.src}
if [ ! -d "$SRC/.git" ]; then
  git init -q "$SRC"; git -C "$SRC" fetch -q --depth 1 https://github.com/google/gvisor "$COMMIT"
  git -C "$SRC" checkout -q FETCH_HEAD; git -C "$SRC" apply "$HERE"/patches/*.patch
fi
export CGO_ENABLED=0; mkdir -p "$OUT/gvisor-bin"; cd "$SRC"
go build -ldflags '-s -w' -o "$OUT/runsc" ./runsc & a=$!
go build -ldflags '-s -w' -o "$OUT/gvisor-bin/gvisor_sentry" ./runsc/cmd/sentry & b=$!
wait $a; wait $b
