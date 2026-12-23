#!/bin/bash
# job.sh <script.sh> <image> [files to put in /in...]: run a script of this folder on a cpu-upgrade Job after lib.sh. BUILDS="base new".
cd "$(dirname "$0")"; S=$1 I=$2; shift 2; D=$(mktemp -d); mkdir $D/in; cat lib.sh $S >$D/run; [ $# = 0 ] || cp -r "$@" $D/in/
A=$(tar czf - -C $D . | base64 -w0); [ ${#A} -lt 100000 ] || { echo "files too large"; exit 1; }
timeout "${T:-590}" hf jobs run --flavor ${FLAVOR:-cpu-upgrade} --timeout "${JT:-10m}" -v hf://buckets/Wauplin/sbx2-dev:/dev2:${MODE:-ro} "$I" \
  bash -c "mkdir -p /x; echo $A | base64 -d | tar xzf - -C /x; mv /x/in /in; export BUILDS='$BUILDS' EXTRA='$EXTRA' ROUNDS='$ROUNDS' ARG='$ARG'; export CMD=$(printf %q "$CMD") PRE=$(printf %q "$PRE"); export SHORT=$SHORT; export STAT=\"$STAT\"; export TRACE=$TRACE Q='$Q'; . /x/run" 2>&1 | sed -un '/^HOST\|^Error/,$p'
