# Inside a Job. $BUILDS: folders of sbx2-dev/speed; each command runs in a new sandbox with the flags of the daemon.
exec 2>&1
mkdir -p /run/r /b /fs /prof
for b in $BUILDS $STAT; do mkdir -p /opt/gv/$b; cp -r /dev2/speed/$b/. /opt/gv/$b/; done; chmod -R +x /opt/gv
CAPS='["CAP_CHOWN","CAP_DAC_OVERRIDE","CAP_FSETID","CAP_FOWNER","CAP_MKNOD","CAP_SETGID","CAP_SETUID","CAP_SETPCAP","CAP_SYS_CHROOT","CAP_KILL","CAP_SYS_PTRACE"]'
N=0
# sbx <build> <file with a shell script>: run it as the first process of a new sandbox. $EXTRA: more runsc flags.
sbx(){ N=$((N+1)); local d=/b/$N; mkdir -p $d; cp "$2" /cmd.$N; local RES=; [ -z "$LIMIT" ] || RES="\"resources\":{\"memory\":{\"limit\":$LIMIT}},"
cat >$d/config.json <<P
{"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["bash","/cmd.$N"],"env":["PATH=/root/.local/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin","HOME=/root"],"cwd":"/","capabilities":{"bounding":$CAPS,"effective":$CAPS,"permitted":$CAPS},"rlimits":[{"type":"RLIMIT_NOFILE","hard":65536,"soft":65536}]},"root":{"path":"/"},"hostname":"sbx","mounts":[{"destination":"/proc","type":"proc"},{"destination":"/dev","type":"tmpfs"},{"destination":"/sys","type":"sysfs"}],"linux":{$RES"namespaces":[{"type":"pid"},{"type":"network"},{"type":"mount"},{"type":"ipc"},{"type":"uts"}]}}
P
/opt/gv/$1/runsc --root=/run/r --nested --allow-suid --nested-hide=/opt/gv,/run/r,/b --network=none --overlay2=root:dir=/fs --dcache=50000 $EXTRA run -bundle $d s$N </dev/null; }
# one <native|build> <script file>: "<build> <seconds>s <last line of output>"
one(){ local t=$(date +%s%N) o; if [ $1 = native ]; then o=$(bash $2 </dev/null 2>&1 | tail -${TAIL:-1}); else o=$(sbx $1 $2 2>&1 | tail -${TAIL:-1}); fi; echo "$1 $(( ($(date +%s%N)-t)/1000000 ))ms $o"; }
echo "HOST $(uname -r) nproc=$(nproc) $(grep -m1 'model name' /proc/cpuinfo) $(cat /sys/fs/cgroup/cpu.max) load $(cat /proc/loadavg)"
# prof <build> <script file>: CPU profile of the sentry while it runs, as base64 between markers
prof(){ EXTRA="$EXTRA --profile --profile-cpu=/prof/p$N" one $1 $2; echo "PROF-$1"; base64 -w0 /prof/p$((N)) 2>/dev/null || ls -la /prof; echo; echo END; }
