# Prepares the tree for compcert.sh, once: run on a Job of image alexgshaw/compile-compcert:20251031 with the bucket writable on /out
set -e
exec 2>&1
apt-get update -qq; apt-get install -y -qq --no-install-recommends opam build-essential unzip rsync git ca-certificates curl m4 pkg-config libgmp-dev libzstd-dev time strace python3 zstd >/dev/null
export OPAMYES=1 OPAMCOLOR=never OPAMJOBS=8 OPAMROOTISOK=1
opam init --bare --disable-sandboxing -a >/dev/null
s=$(date +%s); opam switch create compcert-4.14 ocaml-base-compiler.4.14.2 -y >/dev/null; echo "ocaml $(( $(date +%s)-s ))"
eval "$(opam env --switch=compcert-4.14)"
opam repo add coq-released https://coq.inria.fr/opam/released >/dev/null || true
opam update >/dev/null
s=$(date +%s); opam install -y -j8 coq.8.16.1 menhir.20230608 >/dev/null; echo "coq $(( $(date +%s)-s ))"
git clone -q --depth 1 --branch v3.13.1 https://github.com/AbsInt/CompCert.git /tmp/CompCert; cd /tmp/CompCert
./configure x86_64-linux >/dev/null; s=$(date +%s); make depend >/dev/null; make -j8 proof >/dev/null; echo "proof $(( $(date +%s)-s ))"
s=$(date +%s); make -j8 extraction compcert.ini driver/Version.ml >/dev/null; echo "extract $(( $(date +%s)-s ))"
cd /; tar cf - root/.opam/compcert-4.14 tmp/CompCert | zstd -T8 -3 >/x.tzst; ls -la /x.tzst; cp /x.tzst /out/speed-data/compcert.tzst; echo done
