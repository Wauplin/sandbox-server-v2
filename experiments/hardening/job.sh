#!/bin/bash
# job.sh <build> <script.sh> [flavor] [image]: run a script of this folder on a Job, with lib.sh and
# the runsc build hf://buckets/Wauplin/sbx2-dev/hard/<build> in /opt/gv.
cd "$(dirname "$0")"
timeout ${T:-170} hf jobs run --name "hard-$(basename "$2" .sh)" --flavor "${3:-cpu-basic}" --timeout "${JT:-4m}" \
  -v hf://buckets/Wauplin/sbx2-dev:/dev2:ro $V "${4:-ubuntu:24.04}" bash -c "$(sed "s/@BUILD@/$1/" lib.sh; cat "$2")" 2>&1 | sed -n "/^id=\|^Error/,\$p"
