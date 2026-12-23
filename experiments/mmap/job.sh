#!/bin/bash
# job.sh <script.sh> [flavor] [image]: run a script of this folder on a Job after lib.sh. BUILDS="base new", FILES="mm.py ...".
cd "$(dirname "$0")"
F=; for f in ${FILES:-}; do F+="base64 -d >/$(basename $f) <<'EOF_$$'
$(gzip -9c "$f" | base64)
EOF_$$
gunzip -c </$(basename $f) >/x.$$ && mv /x.$$ /$(basename $f)
"; done
timeout "${T:-280}" hf jobs run --flavor "${2:-cpu-upgrade}" --timeout "${JT:-5m}" -v hf://buckets/Wauplin/sbx2-dev:/dev2:ro "${3:-python:3.13}" \
  bash -c "BUILDS='$BUILDS'; $F$(cat lib.sh "$1")" 2>&1 | sed -n '/^HOST\|^Error/,$p'
