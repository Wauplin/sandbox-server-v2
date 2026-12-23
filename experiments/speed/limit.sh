# Does a sandbox with a memory limit of 1 GB lose processes that it kept before? Image python:3.13
export LIMIT=1073741824
cat >/t.py <<'P'
import mmap,sys,time
mb,step,hold=int(sys.argv[1]),int(sys.argv[2]),float(sys.argv[3])
m=mmap.mmap(-1,mb<<20,flags=mmap.MAP_PRIVATE|mmap.MAP_ANONYMOUS)
for i in range(0,mb<<20,step): m[i]=1
time.sleep(hold); print("alive",end=" ")
P
c(){ echo "$2" >/case.$1; }
c dense-850M "python3 /t.py 850 4096 1"
c dense-2G-must-die "python3 /t.py 2048 4096 1"
c sparse-1x4G "python3 /t.py 4096 2097152 1"
c sparse-8x1G 'for i in 1 2 3 4 5 6 7 8; do python3 /t.py 1024 2097152 2 & done; wait'
c dense-600M+sparse-2G 'python3 /t.py 600 4096 3 & sleep 1; python3 /t.py 2048 2097152 1; wait'
for r in $(seq ${ROUNDS:-3}); do for f in /case.*; do for b in $BUILDS; do echo "${f#/case.} $b: $(sbx $b $f 2>&1 | tr '\n' ' ' | grep -o 'alive\|Killed' | sort | uniq -c | tr '\n' ' ')"; done; done; done
