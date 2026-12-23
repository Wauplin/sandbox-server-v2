# Memory of the Job while an ordinary program or a sparse one runs in a sandbox. Image node:22-bookworm
cat >/sp.py <<'P'
import mmap,time
m=mmap.mmap(-1,1<<30,flags=mmap.MAP_PRIVATE|mmap.MAP_ANONYMOUS)
for i in range(0,1<<30,2<<20): m[i]=1
time.sleep(6)
P
echo 'python3 /sp.py' >/sparse; echo 'for i in 1 2 3 4; do node -e "setTimeout(()=>{},6000)" & done; wait' >/node4; echo 'python3 -c "import json,http.client,time; time.sleep(6)"' >/python; echo 'sleep 6' >/idle
m(){ awk '/^(anon|shmem|kernel) /{s+=$2} END{print int(s/1048576)}' /sys/fs/cgroup/memory.stat; }
for r in 1 2; do for w in idle python node4 sparse; do for b in native $BUILDS; do s=$(m); if [ $b = native ]; then bash /$w & else (sbx $b /$w) & fi; sleep 4; echo "$w $b $(( $(m)-s )) MB"; wait; sleep 1; done; done; done
# With a limit of 1 GB, a sparse program must not be killed for its huge pages
export LIMIT=1073741824; echo 'python3 /sp.py && echo survived || echo killed; free -m | grep Mem' >/lim; for r in 1 2 3; do for b in $BUILDS; do TAIL=2 one $b /lim | tr '\n' ' '; echo; done; done
