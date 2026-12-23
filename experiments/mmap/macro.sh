# fork, exec, compile, pip: the cases of bench/isolation/suite.py, builds interleaved, medians in ms.
python3 /suite.py prepare /data || exit 1
cp /suite.py /data/; mkdir -p /work
export BENCH_REPS=3; O="sys_fork_500,sys_exec_300,sys_fault_65536,${CASES:-c_compile_lua_j2,pip_install}"
one(){ if [ $1 = native ]; then BENCH_NCPU=$N BENCH_ONLY=$O python3 /data/suite.py run /data /work native; else sbx $1 "BENCH_REPS=3 BENCH_NCPU=$N BENCH_ONLY=$O python3 /data/suite.py run /data /work $1"; fi; rm -rf /work/*; }
N=$(awk '{print int($1/$2)}' /sys/fs/cgroup/cpu.max)
for r in 1 2 3; do for b in native $BUILDS; do one $b | sed "s/^/$b /"; done; done >/out
grep -v RESULT /out | head
python3 - <<'P'
import json,statistics as s,collections
d=collections.defaultdict(lambda: collections.defaultdict(list)); order=[]
for l in open('/out'):
    if 'RESULT' not in l: continue
    b,_,j=l.split(' ',2); j=json.loads(j); r=j['samples']
    if b not in order: order.append(b)
    if j['errors']: print(b, j['errors'])
    for k,v in r.items():
        if isinstance(v,list): d[k][b]+=v
for k in d: print(f"{k:22}", *(f"{b} {s.median(d[k][b])*1e3:.0f} [{min(d[k][b])*1e3:.0f}-{max(d[k][b])*1e3:.0f}] " for b in order))
P
