exec 2>&1
export RUNSC_NO_NS=1; mkdir -p /opt/gv /run/r /b; cp -r /dev2/gv1/* /opt/gv/; chmod -R +x /opt/gv
t(){ s=$(date +%s%N); "$@"; r=$?; echo "[$(( ($(date +%s%N)-s)/1000000 ))ms rc=$r] $1 ${2:0:0}$(echo "$*" | tail -c 60)"; }
R="/opt/gv/runsc --root=/run/r --TESTONLY-unsafe-nonroot --ignore-cgroups --network=none --overlay2=root:memory"
cat > /b/config.json <<J
{"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["sleep","1000"],"env":["PATH=/usr/bin:/bin:/usr/sbin:/sbin"],"cwd":"/","capabilities":{"bounding":["CAP_CHOWN","CAP_SETUID","CAP_SETGID","CAP_DAC_OVERRIDE","CAP_FOWNER","CAP_KILL"],"effective":["CAP_CHOWN","CAP_SETUID","CAP_SETGID","CAP_DAC_OVERRIDE","CAP_FOWNER","CAP_KILL"],"permitted":["CAP_CHOWN","CAP_SETUID","CAP_SETGID","CAP_DAC_OVERRIDE","CAP_FOWNER","CAP_KILL"]}},"root":{"path":"/"},"hostname":"sbx","mounts":[{"destination":"/proc","type":"proc"},{"destination":"/dev","type":"tmpfs"},{"destination":"/sys","type":"sysfs"},{"destination":"/tmp","type":"tmpfs"}],"linux":{"namespaces":[{"type":"pid"},{"type":"network"},{"type":"mount"},{"type":"ipc"},{"type":"uts"}]}}
J
t $R run -detach -bundle /b s1 </dev/null >/tmp/o 2>&1; tail -3 /tmp/o
for i in 1 2 3; do t $R exec s1 true; done
t $R exec -user 1000:1000 s1 id
t $R exec s1 sh -c 'ls /; cat /proc/1/cmdline | tr "\0" " "; ls /proc | head -20 | tr "\n" " "; ls /opt/gv /dev2 /run/r; env; nproc; free -m | head -2; df -h / | tail -1'
echo "## density"; s=$(date +%s%N); for i in $(seq 20); do $R run -detach -bundle /b d$i </dev/null >/dev/null 2>&1 & done; wait; echo "20 sandboxes in $(( ($(date +%s%N)-s)/1000000 ))ms"; $R list -quiet | wc -l
ps -eo rss,comm | awk '{a[$2]+=$1;n[$2]++}END{for(k in a)if(a[k]>9000)print k,n[k],a[k]/1024"MB"}'
echo "## checkpoint"; $R exec s1 sh -c 'echo hello > /state; (sleep 5000 &) '; t $R checkpoint -image-path /tmp/ck s1; du -sh /tmp/ck; for i in 1 2 3; do t $R restore -detach -bundle /b -image-path /tmp/ck f$i </dev/null; done; t $R exec f2 sh -c 'cat /state; ps aux | head -5'
