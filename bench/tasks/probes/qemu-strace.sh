exec 2>&1
export RUNSC_NO_NS=1; mkdir -p /opt/tb/gv /opt/tb/overlay; cp -r /dev2/${GVB:-gv1}/* /opt/tb/gv/; chmod -R +x /opt/tb/gv
C='"CAP_CHOWN","CAP_DAC_OVERRIDE","CAP_FSETID","CAP_FOWNER","CAP_MKNOD","CAP_NET_RAW","CAP_SETGID","CAP_SETUID","CAP_SETFCAP","CAP_SETPCAP","CAP_NET_BIND_SERVICE","CAP_SYS_CHROOT","CAP_KILL","CAP_AUDIT_WRITE"'
RB="/opt/tb/gv/runsc --root=/opt/tb/run --TESTONLY-unsafe-nonroot --ignore-cgroups --overlay2=root:dir=/opt/tb/overlay --allow-suid"
E=$(env | grep -vE '^(SCR|GVB)=' | grep -v '"' | sed 's/.*/"&"/' | paste -sd,)
boot(){ n=$1; shift; mkdir -p /b/$n; cat > /b/$n/config.json <<J
{"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["sleep","10000"],"env":[$E,"HOME=/root"],"cwd":"$PWD","capabilities":{"bounding":[$C],"effective":[$C],"permitted":[$C]}},"root":{"path":"/"},"hostname":"$(hostname)","mounts":[{"destination":"/proc","type":"proc"},{"destination":"/dev","type":"tmpfs"},{"destination":"/dev/pts","type":"devpts"},{"destination":"/dev/shm","type":"tmpfs"},{"destination":"/sys","type":"sysfs"}],"linux":{"namespaces":[{"type":"pid"},{"type":"network"},{"type":"mount"},{"type":"ipc"},{"type":"uts"}]}}
J
$RB "$@" run -detach -bundle /b/$n $n </dev/null >/tmp/o 2>&1 || { echo BOOT FAIL; tail -c 500 /tmp/o; }; }
x(){ n=$1; shift; $RB exec $n bash -c "$*"; }
cat > /q2.sh <<'Y'
rm -f /tmp/q.err
cd /app; qemu-system-x86_64 -m 1024 -cdrom /app/alpine.iso -drive file=/app/alpine-disk.qcow2,format=qcow2 -boot d -nic user,hostfwd=tcp::${P1:-2222}-:22 -display none -vga none -serial mon:telnet:127.0.0.1:6665,server,nowait $QX >/tmp/q.err 2>&1 &
p=$!
sleep 5; exec 3<>/dev/tcp/127.0.0.1/6665; echo "connected"; (timeout ${T:-60} cat <&3 | tr -d '\r\377\373\001\003' | tail -c 600) ; echo "--- first conn closed after $SECONDS s"; echo -e '\r' >&3; sleep 2
kill -0 $p && echo "qemu alive" || { wait $p; echo "qemu died rc $?"; }; cat /tmp/q.err; kill -9 $p
Y
echo "## native"; T=40 bash /q2.sh; sleep 1
echo "## gv strace"; boot a --network=host --debug --debug-log=/tmp/la/ --strace; x a 'T=25 bash /q2.sh'
grep -h "qemu" /tmp/la/*boot* | grep -vE "rt_sig|futex|mmap|mprotect" | grep " X " | grep -E "accept|0x1[0-9] socket|recv|send|shutdown|getsockopt|setsockopt|exit|SO_|getpeer|getsockname" | tail -30 | cut -c40-360
echo "## gv none"; boot b --network=none;  x b 'bash /q2.sh'
echo "## gv host long"; boot c --network=host;  x c 'T=150 bash /q2.sh'
