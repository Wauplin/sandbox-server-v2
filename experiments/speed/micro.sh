# micro.c in every build, ROUNDS rounds in turn; median [min-max] per case. Image python:3.13, file micro.c
gcc -O1 -static -o /micro /in/micro.c || exit 1; echo /micro >/m
for i in $(seq ${ROUNDS:-3}); do for b in native $BUILDS; do if [ $b = native ]; then /micro; else sbx $b /m; fi | sed "s/^/$b: /"; done; done >/out
python3 - <<'P'
import collections,statistics as s
d=collections.defaultdict(lambda: collections.defaultdict(list))
for l in open('/out'):
    p=l.rstrip().split(': ')
    if len(p)==3: d[p[1]][p[0]].append(float(p[2]))
    else: print(l.strip())
for n in d: print(f"{n:38}", *(f"{b} {s.median(v):.2f} [{min(v):.2f}-{max(v):.2f}] " for b,v in d[n].items()))
P
