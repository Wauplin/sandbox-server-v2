# schemelike-metacircular-eval: deep recursion across the edge of a CPython stack chunk (mmap + munmap of 16 KB each time).
# Image alexgshaw/schemelike-metacircular-eval:20251031, files: solve.sh and one program of the task (closures.scm is the slowest, 05-simple-io.scm takes half)
cd /app; bash /in/solve.sh >/dev/null 2>&1; cp /in/*.scm /app/p.scm; printf '/app/eval.scm\np.scm\n' >/app/in
echo 'cd /app; timeout 200 python3 interp.py /app/eval.scm <in | md5sum | cut -c1-8' >/s
for r in $(seq ${ROUNDS:-3}); do for b in native $BUILDS; do one $b /s; done; done
