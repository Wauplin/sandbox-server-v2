# What a Job offers for pulls: disk, registry bandwidth, rate limits, bucket mount. Needs python:3.12 (curl, python).
exec 2>&1
nproc; cat /sys/fs/cgroup/cpu.max /sys/fs/cgroup/memory.max; df -hT / /tmp /dev/shm; grep -E ' / ' /proc/mounts | cut -c1-200
grep dev2 /proc/mounts | cut -c1-200
grep -m1 'model name' /proc/cpuinfo; grep -o -m1 sha_ni /proc/cpuinfo
dd if=/dev/zero of=/tmp/z bs=1M count=2000 2>&1 | tail -1; rm /tmp/z
python3 - <<'P'
import os,time
os.mkdir('/tmp/a');os.mkdir('/tmp/b');N=10000
t=time.time()
for i in range(N):
    f=os.open(f'/tmp/a/{i}',os.O_CREAT|os.O_WRONLY);os.write(f,b'x'*4000);os.close(f)
print('create 4k us/file',(time.time()-t)/N*1e6);t=time.time()
for i in range(N): os.link(f'/tmp/a/{i}',f'/tmp/b/{i}')
print('link us/file',(time.time()-t)/N*1e6);t=time.time()
for i in range(N): os.chown(f'/tmp/a/{i}',5,5)
print('chown us/file',(time.time()-t)/N*1e6)
P
tok(){ curl -s "https://auth.docker.io/token?service=registry.docker.io&scope=repository:$1:pull" | python3 -c 'import json,sys;print(json.load(sys.stdin)["token"])'; }
T=$(tok pytorch/pytorch); echo "egress $(curl -s https://checkip.amazonaws.com)"
curl -sI -H "Authorization: Bearer $T" https://registry-1.docker.io/v2/pytorch/pytorch/manifests/latest | grep -iE 'HTTP|rate'
curl -sI https://mirror.gcr.io/v2/library/ubuntu/manifests/24.04 | grep -iE 'HTTP|digest|www-'
AC='Accept: application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'
curl -s -H "$AC" -H "Authorization: Bearer $T" https://registry-1.docker.io/v2/pytorch/pytorch/manifests/latest > /tmp/m; head -c 600 /tmp/m; echo
python3 - "$T" <<'P'
import json,sys,urllib.request as u,time,threading
T=sys.argv[1]
AC='application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'
def man(host,ref,tok):
    h={'Accept':AC}
    if tok:h['Authorization']='Bearer '+tok
    return json.load(u.urlopen(u.Request(f'https://{host}/v2/pytorch/pytorch/manifests/{ref}',headers=h)))
for host,tok in (('registry-1.docker.io',T),('mirror.gcr.io',None)):
    try:
        m=man(host,'latest',tok)
        if 'manifests' in m:
            d=[x['digest'] for x in m['manifests'] if x['platform']['architecture']=='amd64'][0]; m=man(host,d,tok)
        ls=m['layers']; print(host,[(l['mediaType'][-12:],l['size']) for l in ls])
        big=max(ls,key=lambda l:l['size'])
        class NR(u.HTTPRedirectHandler):
            def redirect_request(s,*a): return None
        try: r=u.build_opener(NR).open(u.Request(f"https://{host}/v2/pytorch/pytorch/blobs/{big['digest']}",headers={'Authorization':'Bearer '+tok} if tok else {})); url=r.url
        except u.HTTPError as e: url=e.headers['Location']
        print('blob host',url.split('/')[2])
        for n in (1,4,8,16):
            C=min(256<<20,big['size'])//n; got=[0]*n
            def f(i):
                q=u.urlopen(u.Request(url,headers={'Range':f'bytes={i*C}-{(i+1)*C-1}'}))
                while b:=q.read(1<<20): got[i]+=len(b)
            t=time.time();th=[threading.Thread(target=f,args=(i,)) for i in range(n)];[x.start() for x in th];[x.join() for x in th]
            print(host,n,'conns',round(sum(got)/1e6/(time.time()-t)),'MB/s')
    except Exception as e: print(host,'ERR',repr(e),getattr(e,'headers',''))
P
if [ -d /rw ]; then
 dd if=/dev/urandom of=/tmp/r bs=1M count=512 2>/dev/null; time (cp /tmp/r /rw/images/probe-$JOB_ID && sync)
fi
f=$(ls -S /dev2/gv1/gvisor-bin/* /dev2/gv1/runsc | head -1); ls -l $f; time cat $f >/dev/null; time cat $f > /dev/null
