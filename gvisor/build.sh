#!/bin/bash
# Build the patched gVisor (plain-Go branch) into $1. Needs git, Go >= 1.27, curl and bzip2.
# The small helpers are not Go programs, or not on that branch: they come from the official release.
set -euo pipefail
OUT=$(realpath -m "${1:?usage: build.sh <out dir>}"); HERE=$(cd "$(dirname "$0")" && pwd)
COMMIT=8900a51732e1e09fe61d9645e0cb4f75ae8404f7   # branch `go`, 2026-12-22
RELEASE=20261222.0
SRC=${GVISOR_SRC:-$HERE/.src}
if [ ! -d "$SRC/.git" ]; then
  git init -q "$SRC"; git -C "$SRC" fetch -q --depth 1 https://github.com/google/gvisor "$COMMIT"
  git -C "$SRC" checkout -q FETCH_HEAD; git -C "$SRC" apply "$HERE"/patches/*.patch
fi
if [ ! -x "$OUT/gvisor-bin/runsc-netgofer" ]; then
  T=$(mktemp -d); trap 'rm -rf "$T"' EXIT; U=https://storage.googleapis.com/gvisor/releases/release/$RELEASE/x86_64/gvisor.tar.bz2
  curl -sSf "$U" -o "$T/gvisor.tar.bz2"; curl -sSf "$U.sha512" -o "$T/sum"; (cd "$T" && sha512sum -c sum >&2)
  tar xjf "$T/gvisor.tar.bz2" -C "$T"; mkdir -p "$OUT/gvisor-bin"
  for f in gvisor-proc-umounter gvisor-sentry-prewarmer runsc-fd-parking runsc-netgofer; do
    install -m 755 "$(find "$T" -type f -name $f | head -1)" "$OUT/gvisor-bin/"
  done
fi
export CGO_ENABLED=0; mkdir -p "$OUT/gvisor-bin"; cd "$SRC"
go build -trimpath -ldflags '-s -w' -o "$OUT/runsc" ./runsc & a=$!
go build -trimpath -ldflags '-s -w' -o "$OUT/gvisor-bin/gvisor_sentry" ./runsc/cmd/sentry & b=$!
wait $a; wait $b
