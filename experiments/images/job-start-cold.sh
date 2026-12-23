#!/bin/bash
# Job start with images that no node is likely to have, next to our own pull of the same images. job-start-cold.sh <flavor>
cd "$(dirname "$0")"; IM="python:3.12.5-bullseye node:21.5-bullseye pytorch/pytorch:2.4.1-cuda12.4-cudnn9-runtime"
sed "s#for i in .*; do one#for i in $IM; do one#" job-start.sh > /tmp/jsc.sh; bash /tmp/jsc.sh $1 1
./run.sh $1 bench.sh ubuntu:24.04 IMAGES="$IM" | grep -E '^##|total|ms /c'
