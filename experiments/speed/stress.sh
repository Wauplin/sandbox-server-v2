# The invariants, checkpoint and two restores while they run, and memory cost. Image python:3.13, files hugestress.c and ../mmap/stress.c
gcc -O1 -pthread -static -o /stress /in/stress.c && gcc -O1 -static -o /hstress /in/hugestress.c || exit 1
head -c 5001234 /dev/urandom >/data.bin; echo "native: $(/hstress 3 4 /data.bin)"
for b in $BUILDS; do for a in "/stress 10 4 1" "/stress 10 16 2" "/stress 8 2 4" "/hstress 15 1 /data.bin" "/hstress 15 6 /data.bin"; do echo "$a" >/a; echo "$b $a: $(sbx $b /a | tr '\n' ';')"; done
  grep -h ShmemHugePages /proc/meminfo
  echo "/hstress 14 3 /data.bin" >/a; R="/opt/gv/$b/runsc --root=/run/r --nested --allow-suid --nested-hide=/opt/gv,/run/r,/b --network=none --overlay2=root:dir=/fs --dcache=50000"
  sbx $b /a >/dev/null; d=/b/$N
  $R run -detach -bundle $d ck </dev/null >/o.orig 2>&1; sleep 5; $R checkpoint -leave-running -image-path /b/img ck || echo "checkpoint failed"
  for k in a b; do $R restore -detach -bundle $d -image-path /b/img ck$k </dev/null >/o.$k 2>&1 || echo "restore failed"; done
  sleep 25; for f in /o.*; do echo "$b checkpoint $f: $(tr '\n' ';' <$f)"; done
done
