# Docker Hub rate headers per repo from a Job, mirror.gcr.io coverage, bucket mount throughput (rw at /rw, ro at /dev2).
exec 2>&1; echo START
for r in library/ubuntu library/python pytorch/pytorch alexgshaw/chess-best-move; do
T=$(curl -s "https://auth.docker.io/token?service=registry.docker.io&scope=repository:$r:pull" | python3 -c 'import json,sys;print(json.load(sys.stdin)["token"])')
echo "## $r"; case $r in *chess*) t=20251031;; *) t=latest;; esac
curl -sI -H "Authorization: Bearer $T" https://registry-1.docker.io/v2/$r/manifests/$t | grep -iE '^HTTP|rate' | tr '\r\n' '  '; echo
curl -s -o /dev/null -w 'mirror.gcr.io %{http_code} %{time_total}s\n' https://mirror.gcr.io/v2/$r/manifests/$t
done
curl -s -o /dev/null -w 'ecr %{http_code}\n' https://public.ecr.aws/v2/docker/library/ubuntu/manifests/24.04
D=/rw/images/probe; mkdir -p $D
dd if=/dev/urandom of=/tmp/r bs=1M count=1024 2>/dev/null
t(){ s=$(date +%s%N); "$@"; echo "[$(( ($(date +%s%N)-s)/1000000 ))ms] $*" | cut -c1-120; }
t cp /tmp/r $D/$1.bin; t sync
mkdir $D/small-$1; t python3 -c "
import os
for i in range(200): open('$D/small-$1/%d'%i,'wb').write(os.urandom(8000))"
sleep 5
O=$(ls $D/*.bin | grep -v $1.bin | head -1); echo "other: $O"
[ -n "$O" ] && { t dd if=$O of=/dev/null bs=4M; t dd if=$O of=/dev/null bs=4M; }
S=$(ls -d $D/small-* | grep -v small-$1 | head -1)
[ -n "$S" ] && t python3 -c "
import os
for f in os.listdir('$S'): open('$S/'+f,'rb').read()"
ls -ln $D | head -4; echo END
