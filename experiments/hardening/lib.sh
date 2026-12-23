exec 2>&1
mkdir -p /opt/gv /run/r /b; cp -r /dev2/hard/@BUILD@/* /opt/gv/; chmod -R +x /opt/gv
CAPS='"CAP_CHOWN","CAP_DAC_OVERRIDE","CAP_FSETID","CAP_FOWNER","CAP_MKNOD","CAP_NET_RAW","CAP_SETGID","CAP_SETUID","CAP_SETFCAP","CAP_SETPCAP","CAP_NET_BIND_SERVICE","CAP_SYS_CHROOT","CAP_KILL","CAP_AUDIT_WRITE"'
R="/opt/gv/runsc --root=/run/r --nested --allow-suid --nested-hide=/opt/gv,/run/r,/b --network=none --overlay2=root:memory $EXTRA"
ms(){ echo $(( $(date +%s%N)/1000000 )); }
t(){ local s=$(ms); "$@"; local r=$?; echo "[$(( $(ms)-s ))ms rc=$r] ${*: -1}" | cut -c1-120; return $r; }
# spec <extra mounts, each starting with a comma> <linux.resources JSON> <linux.devices JSON> <args JSON>
spec(){ cat <<J
{"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":${4:-[\"sleep\",\"1000\"]},"env":["PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin","HOME=/root"],"cwd":"/","capabilities":{"bounding":[$CAPS],"effective":[$CAPS],"permitted":[$CAPS]}},
"root":{"path":"${ROOTFS:-/}"},"hostname":"sbx","mounts":[{"destination":"/proc","type":"proc"},{"destination":"/dev","type":"tmpfs"},{"destination":"/sys","type":"sysfs"}$1],
"linux":{"namespaces":[{"type":"pid"},{"type":"network"},{"type":"mount"},{"type":"ipc"},{"type":"uts"}],"resources":${2:-{\}},"devices":${3:-[]}}}
J
}
start(){ local id=$1; mkdir -p /b/$id; spec "$2" "$3" "$4" "$5" > /b/$id/config.json; $R run -detach -bundle /b/$id $id </dev/null >/tmp/$id.out 2>&1 && return; echo "START $id FAILED"; tail -5 /tmp/$id.out; $R --debug --debug-log=/tmp/log-$id/ run -detach -bundle /b/$id x$id </dev/null >/dev/null 2>&1; for f in /tmp/log-$id/*boot* /tmp/log-$id/*gofer*; do echo "== $f"; grep -vE "^[ID]" $f | head -${LOGN:-25} | cut -c1-300; tail -3 $f | cut -c1-300; done; return 1; }
x(){ local id=$1; shift; $R exec $id sh -c "$*"; }
