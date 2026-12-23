#!/bin/bash
# Build sbxd and the helper, add gVisor from $2 (a gvisor/build.sh output), upload to <bucket>/<version>.
# Clients then use SBX_DIST=<bucket>/<version>. The bucket may be private: Jobs mount it with their owner's rights.
# Prints the digest of SHA256SUMS, which names the content of every file: what huggingface_hub pins.
set -euo pipefail
[ $# = 2 ] || { echo "usage: [SBX_BUCKET=user/bucket] dist.sh <version> <gvisor dir>" >&2; exit 2; }
cd "$(dirname "$0")/.."; export CGO_ENABLED=0; D=dist/$1; mkdir -p "$D/gvisor"
go build -trimpath -ldflags '-s -w' -o "$D/" ./cmd/sbxd ./cmd/guest
cp -ru "$2"/. "$D/gvisor/"
(cd "$D" && find . -type f ! -name SHA256SUMS | LC_ALL=C sort | xargs sha256sum > SHA256SUMS && sha256sum SHA256SUMS)
hf buckets sync "$D" "hf://buckets/${SBX_BUCKET:-Wauplin/sandbox-server-v2}/$1" -q
