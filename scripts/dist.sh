#!/bin/bash
# Build sbxd and the helper, add gVisor from $2 (a gvisor/build.sh output), upload to the dev bucket under $1.
set -euo pipefail
cd "$(dirname "$0")/.."; export CGO_ENABLED=0; D=dist/$1; mkdir -p "$D/gvisor"
go build -ldflags '-s -w' -o "$D/" ./cmd/sbxd ./cmd/guest
cp -ru "$2"/. "$D/gvisor/"
hf buckets sync "$D" "hf://buckets/Wauplin/sbx2-dev/$1" -q
