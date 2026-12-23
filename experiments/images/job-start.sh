#!/bin/bash
# Job created -> first line printed by its command (clock of the Job), per image. job-start.sh [flavor] [samples]
f=${1:-cpu-basic}
one(){ id=$(hf jobs run -d --flavor $f --timeout 3m "$1" sh -c 'echo T $(date +%s.%N)' 2>&1 | grep -oE '[0-9a-f]{24}' | head -1)
  for _ in $(seq 50); do t=$(hf jobs logs $id 2>/dev/null | awk '$1=="T"{print $2}'); [ -n "$t" ] && break; sleep 3; done
  hf jobs inspect $id --format json 2>/dev/null | python3 -Ic 'import json,sys,datetime as d
j=json.load(sys.stdin); j=j[0] if isinstance(j,list) else j
c=d.datetime.fromisoformat((j.get("created_at") or j.get("createdAt")).replace("Z","+00:00")).timestamp()
s=d.datetime.fromisoformat(j["started_at"]).timestamp()
print(sys.argv[1],sys.argv[2],"started",round(s-c,1),"first line",round(float(sys.argv[3])-c,1),"s")' $f "$1" "${t:-0}" 2>&1 | tail -1; }
for n in $(seq ${2:-2}); do
  for i in ubuntu:24.04 python:3.12 node:22 alexgshaw/chess-best-move:20251031 pytorch/pytorch:latest; do one $i & done; wait
done
