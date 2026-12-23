# Deep recursion of a Python program across a data-stack chunk (mmap + munmap of 16 KB each time).
# Image alexgshaw/schemelike-metacircular-eval:20251031, FILES="solve.sh closures.scm" of that task.
mkdir -p /app; cp /interp_in/* /app 2>/dev/null; cd /app; bash /solve.sh >/dev/null 2>&1; cp /closures.scm /app/; printf '/app/eval.scm\nclosures.scm\n' >/app/in
C='cd /app; s=$(date +%s%N); timeout 200 python3 interp.py /app/eval.scm <in | md5sum | cut -c1-8; echo "$(( ($(date +%s%N)-s)/1000000 )) ms"'
echo "native: $(sh -c "$C" | tr '\n' ' ')"
for b in $BUILDS; do echo "$b: $(sbx $b "$C" | tr '\n' ' ')"; done
