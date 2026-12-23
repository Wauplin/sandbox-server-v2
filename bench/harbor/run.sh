#!/bin/bash
# run.sh <jobname> <n> <timeout> tasks...
N=$1 C=$2 T=$3; shift 3; cd /tmp/hb; A=(); for t in "$@"; do A+=(-i "$t"); done
PYTHONPATH=/tmp/sbx2/client:/tmp/sbx2/integrations/harbor timeout $T v/bin/harbor run -d terminal-bench@2.0 -a oracle -n $C --env sbx_harbor:SbxEnvironment --ek public=true --ek per_host=4 --ek max_hosts=8 --job-name $N -o /tmp/hb/jobs "${A[@]}" 2>&1 | tail -${L:-45}
