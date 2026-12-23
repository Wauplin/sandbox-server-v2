# N sandboxes at once on one Job: wall time until all are done, and what idle ones cost. Image python:3.13
cat >/w.sh <<'X'
for i in $(seq 40); do python3 -c 'import json, email, http.client'; done
for i in $(seq 200); do /bin/true; done; ls -lR /usr/lib >/dev/null
printf '#include <stdio.h>\nint main(){return 0;}\n' >/tmp/a.c; for i in $(seq 15); do gcc -O2 -o /tmp/a /tmp/a.c; done
python3 - <<'P'
import time
for i in range(300): time.sleep(0.001); sum(range(20000))
P
X
echo 'sleep 20' >/idle.sh
bash /w.sh; cpu(){ awk '/usage_usec/{print int($2/1000)}' /sys/fs/cgroup/cpu.stat; }
for r in $(seq ${ROUNDS:-3}); do for n in ${ARG:-1 8 24}; do for b in $BUILDS; do
  c=$(cpu); t=$(date +%s%N); for i in $(seq $n); do N=$((r*100000+n*1000+i*10+${#b})); (sbx $b /w.sh >/dev/null 2>&1) & done; wait
  echo "n=$n $b $(( ($(date +%s%N)-t)/1000000 ))ms cpu $(( $(cpu)-c ))ms"; rm -rf /fs/* /b/*; done; done; done
for b in $BUILDS; do for i in $(seq 8); do N=$((900000+i*10)); (sbx $b /idle.sh) & done; sleep 5; c=$(cpu); sleep 10; echo "idle x8 $b: $(( $(cpu)-c ))ms of CPU in 10 s"; wait; done
