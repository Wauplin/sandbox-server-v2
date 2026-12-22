#!/bin/bash
# run.sh <flavor> <script in this folder> [job image] [KEY=value…]: run it in a Job with the dev bucket at /dev2 (MODE=ro by default).
f=$1 s=$2 i=${3:-ubuntu:24.04}; shift; shift; shift
e=(); for v in "$@"; do e+=(-e "$v"); done
exec hf jobs run --flavor "$f" --timeout 8m -v hf://buckets/Wauplin/sbx2-dev:/dev2:${MODE:-ro} "${e[@]}" "$i" bash -c "$(cat "$(dirname "$0")/$s")" 2>&1 | sed -n '/^START/,$p'
