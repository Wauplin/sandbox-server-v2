# query-optimize: image alexgshaw/query-optimize:20251031, files: golden.sql query.py of this folder
apt-get update -qq >/dev/null; apt-get install -y -qq curl strace >/dev/null 2>&1; curl -LsSf https://astral.sh/uv/0.9.5/install.sh | sh >/dev/null 2>&1; export PATH=/root/.local/bin:$PATH
uv python install -q 3.13; cp $(uv python find 3.13) /dev/null; ln -s $(uv python find 3.13) /usr/local/bin/py
for q in ${Q:-golden slow}; do echo "py /in/query.py $q $ARG" >/q.$q; done
if [ -n "$TRACE" ]; then for q in golden slow; do echo "== $q"; timeout 100 strace -c -f py /in/query.py $q | head -14; done; fi
for r in $(seq ${ROUNDS:-3}); do for q in ${Q:-golden slow}; do for b in native $BUILDS; do echo "$q $(one $b /q.$q)"; done; done; done
