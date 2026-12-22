#!/bin/bash
# run.sh <build> <gpu.sh | pooled.sh | hostmem.sh> [flavor]: run a script of this folder on a GPU Job, with a PyTorch image.
cd "$(dirname "$0")"; F=$(mktemp -d)/gpu-$2
{ echo "base64 -d > /usr/local/bench.py <<'B'"; base64 bench.py; echo B; echo "base64 -d > /usr/local/hostmem.py <<'B'"; base64 hostmem.py; echo B; cat common.sh "$2"; } > "$F"
T=560 JT=9m ../hardening/job.sh "$1" "$F" "${3:-t4-small}" "${IMAGE:-pytorch/pytorch:2.5.1-cuda12.4-cudnn9-runtime}"
