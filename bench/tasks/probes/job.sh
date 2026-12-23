#!/bin/bash
# j.sh script image flavor [extra hf args]
s=$1 i=$2 f=$3; shift 3
hf jobs run --flavor $f --timeout ${T:-5m} -v hf://buckets/Wauplin/sbx2-dev:/dev2:ro -e SCR="$(base64 -w0 $s)" "$@" $i bash -c 'echo $SCR | base64 -d > /r.sh; bash /r.sh' 2>&1 | grep --line-buffered -vE "^Hint|^  (env|image|command|volumes|labels|timeout|flavor)|^Job config"
