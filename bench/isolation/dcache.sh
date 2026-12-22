#!/bin/bash
# --dcache: speed against memory and descriptors. dcache.sh <runsc dir with --nested>  env: DCACHES="…" MANY=<extra files in the image>
exec 2>&1; mkdir -p /opt/gv /b /run/r /filestore; cp -r "$1"/* /opt/gv/; chmod -R +x /opt/gv; ulimit -n; ulimit -Hn
echo '{"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["sleep","1000"],"env":["PATH=/usr/local/bin:/usr/bin:/bin"],"cwd":"/"},"root":{"path":"/"},"mounts":[{"destination":"/proc","type":"proc"}],"linux":{"namespaces":[{"type":"pid"},{"type":"network"},{"type":"mount"}]}}' > /b/config.json
[ -n "${MANY:-}" ] && python3 -c "import os
for i in range($MANY):
    if i%100==0: os.makedirs(f'/usr/many/{i//100}')
    open(f'/usr/many/{i//100}/{i}','w').close()"   # a large image
cat > /walk.py <<'P'
import os,time,sys
def w(rd):
    s=time.time(); n=0
    for a,_,fs in os.walk("/usr"):
        for f in fs:
            p=os.path.join(a,f); os.lstat(p); n+=1
            if rd and not os.path.islink(p):
                with open(p,"rb") as h: h.read(4096)
    return n,round((time.time()-s)*1000)
print("files",w(0),"stat ms:",*[w(0)[1] for _ in range(3)],"read ms:",*[w(1)[1] for _ in range(3)])
P
st(){ for p in $(pgrep -f 'gvisor_sentry|runsc.*gofer'); do [ "$(ls /proc/$p/fd 2>/dev/null | wc -l)" -gt 0 ] && echo "$(awk '/^Name|^VmRSS|^RssAnon/{printf "%s ",$2}' /proc/$p/status) fds=$(ls /proc/$p/fd | wc -l)"; done | sort | uniq -c | sort -k3 -n | tail -3; awk '/^(anon|slab|shmem) /{printf "cgroup %s=%dMB ",$1,$2/1048576}END{print ""}' /sys/fs/cgroup/memory.stat; }
for d in ${DCACHES:--1 10000 30000 100000 300000}; do
  R="/opt/gv/runsc --root=/run/r --nested --ignore-cgroups --network=none --overlay2=root:dir=/filestore --dcache=$d"; echo "=== dcache $d"
  $R run -detach -bundle /b s </dev/null >/tmp/o 2>&1 || cat /tmp/o; $R exec s python3 /walk.py; st; $R exec s sh -c 'echo still alive; echo x > /root/y; cat /root/y' | tr '\n' ' '; echo; $R delete -force s; sleep 1
done
