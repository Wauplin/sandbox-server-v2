# The invariants, on every build, with 1 to 16 threads.
gcc -O1 -pthread -static -o /stress /stress.c || exit 1
for b in $BUILDS; do for a in "10 4 1" "10 16 2" "8 2 4"; do echo "== $b stress $a: $(sbx $b "/stress $a" | tr '\n' ';')"; done; done
