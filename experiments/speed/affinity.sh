# Does it help to keep a sandbox on the CPUs that share one L3 cache? Files as for scheme.sh plus micro.c
grep -c ^processor /proc/cpuinfo; taskset -p $$; cat /sys/devices/system/cpu/cpu0/cache/index3/shared_cpu_list; lscpu | grep -i 'numa\|socket\|core'
C=$(taskset -cp $$ | sed 's/.*: //; s/[-,].*//'); L3=$(cat /sys/devices/system/cpu/cpu$C/cache/index3/shared_cpu_list); echo "L3 of cpu $C: $L3"
cd /app; bash /in/solve.sh >/dev/null 2>&1; cp /in/*.scm /app/p.scm; printf '/app/eval.scm\np.scm\n' >/app/in
echo 'cd /app; timeout 200 python3 interp.py /app/eval.scm <in | md5sum | cut -c1-8' >/s
# the L3 domain with the most idle time over 0.3 s
best(){ python3 - <<'P'
import time,glob
def st(): return {l.split()[0]:int(l.split()[4]) for l in open('/proc/stat') if l.startswith('cpu') and l[3]!=' '}
a=st(); time.sleep(.3); b=st(); d={}
for c in a:
    try: k=open(f'/sys/devices/system/cpu/{c}/cache/index3/shared_cpu_list').read().strip()
    except OSError: continue
    d[k]=d.get(k,0)+b[c]-a[c]
print(max(d,key=d.get))
P
}
for r in $(seq ${ROUNDS:-3}); do one native /s; for b in $BUILDS; do one $b /s; M=$(best); taskset -cp $M $$ >/dev/null; echo "L3 $M $(one $b /s)"; taskset -cp 0-$(($(grep -c ^processor /proc/cpuinfo)-1)) $$ >/dev/null; done; done
