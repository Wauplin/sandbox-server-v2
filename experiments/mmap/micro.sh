# mm.py on native and every build, ROUNDS rounds in turn; medians of the rounds.
for i in $(seq ${ROUNDS:-6}); do echo "native: $(python3 /mm.py)"; for b in $BUILDS; do echo "$b: $(sbx $b 'python3 /mm.py')"; done; done >/out
python3 - <<'P'
import re,collections,statistics as s
d=collections.defaultdict(lambda: collections.defaultdict(list))
for l in open('/out'):
    b,r=l.split(': ',1)
    for n,v in re.findall(r'(\S[^:]*?) ([\d.]+)us',r): d[n.strip()][b].append(float(v))
for n in d: print(f"{n:32}", *(f"{b} {s.median(v):.1f} [{min(v):.1f}-{max(v):.1f}] " for b,v in d[n].items()))
P
