mkdir -p /x; cp -r /d/lead/. /x/; chmod -R +x /x; mkdir -p /.sbx /.sbx-guest; mv /x /.sbx/bin; cp /.sbx/bin/guest /.sbx-guest/
export SBX_TOKEN=t SBX_PORT=1234; /.sbx/bin/sbxd 2>/dev/null & sleep 1
cat > /p.py <<'P'
import sys,time; sys.path.insert(0,'/c'); from sbx import *
h=Host('http://127.0.0.1:1234','t'); s=h.create()
def t(n,c):
    a=time.time(); r=s.run(c,check=False); print(f'{n}: {time.time()-a:.2f}s',r.stderr[-200:] if not r.ok else '',flush=True)
t('update','apt-get update -qq'); t('download','apt-get install -y -qq -d sudo openssh-server python3 >/dev/null'); t('install','DEBIAN_FRONTEND=noninteractive apt-get install -y -qq sudo openssh-server python3 >/dev/null 2>&1'); t('dpkg -l','dpkg -l >/dev/null'); t('find /usr','find /usr -type f | xargs stat >/dev/null')
P
cat > /n.sh <<'P'
t(){ s=$(date +%s%N); sh -c "$2" >/dev/null 2>&1; echo "native $1: $(( ($(date +%s%N)-s)/1000000 ))ms"; }
t update 'apt-get update -qq'; t download 'apt-get install -y -qq -d sudo openssh-server python3'; t install 'DEBIAN_FRONTEND=noninteractive apt-get install -y -qq sudo openssh-server python3'; t find 'find /usr -type f | xargs stat'
P
mkdir -p /c; cp -r /d/client-dev/sbx /c/; python3 /p.py; bash /n.sh
