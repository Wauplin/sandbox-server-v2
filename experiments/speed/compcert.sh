# compile-compcert, extracts: Coq files, extracted OCaml files, C and shell. Image alexgshaw/compile-compcert:20251031; prepared tree from prep-compcert.sh
apt-get update -qq >/dev/null; apt-get install -y -qq --no-install-recommends opam build-essential ca-certificates m4 pkg-config libgmp-dev zstd >/dev/null 2>&1
zstd -dc /dev2/speed-data/compcert.tzst | tar xf - -C /
cat >/env.sh <<'X'
export PATH=/root/.opam/compcert-4.14/bin:$PATH HOME=/root OPAMROOT=/root/.opam; cd /tmp/CompCert
t(){ local s=$(date +%s%N); "$@" >/dev/null 2>&1; local r=$?; printf '%s=%d%s ' "$N" $(( ($(date +%s%N)-s)/1000000 )) "$([ $r = 0 ] || echo "(exit $r)")"; }
X
echo "SHORT=$SHORT" >>/env.sh
cat >/w.sh <<'X'
. /env.sh
# OCaml first: once the .vo files are gone, make would prove everything again for it
rm -f driver/*.cm* cparser/*.cm* extraction/A*.cm* extraction/C*.cm*
N=ocaml t timeout 150 make -j1 ccomp
rm -f lib/{Ordered,Iteration,Wfsimpl,Postorder,UnionFind,Intv,Integers}.vo backend/Tailcallproof.vo
N=coq-small t make -j1 lib/Ordered.vo lib/Iteration.vo lib/Wfsimpl.vo lib/Postorder.vo lib/UnionFind.vo lib/Intv.vo
[ -n "$SHORT" ] || N=coq-big t make -j1 lib/Integers.vo backend/Tailcallproof.vo
N=configure t bash -c 'for i in 1 2 3; do ./configure x86_64-linux; done'
N=gcc t bash -c 'for i in $(seq 40); do gcc -O2 -c -o /tmp/x.o runtime/c/i64.h -x c 2>/dev/null || gcc -O2 -include stdio.h -include stdlib.h -xc -c /dev/null -o /tmp/x.o; done'
echo
X
[ -n "$STAT" ] && for b in $STAT; do EXTRA="--debug-log=/prof/$b/" one $b /w.sh; grep -h DBGSTAT -r /prof/$b | tail -1 | sed 's/.*DBGSTAT//; s/; /\n/g'; done
for r in $(seq ${ROUNDS:-3}); do for b in native $BUILDS; do [ $b = native ] && cp -a /tmp/CompCert /CC; one $b /w.sh; [ $b = native ] && { rm -rf /tmp/CompCert; mv /CC /tmp/CompCert; }; done; done
true
