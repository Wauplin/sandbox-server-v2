# End to end, in a Job: pull images different from the Job's, boot each in gVisor on a memory overlay, use them
# as root. GV: folder of the binaries in the bucket; NESTED=1 for builds with patch 0003 (no host
# network there: apt-get is skipped).
exec 2>&1; echo START; fail=0
export RUNSC_NO_NS=1; mkdir -p /opt/gv /run/r; cp -r /dev2/$GV/* /opt/gv/; cp /dev2/images/sbx-image /opt/; chmod -R +x /opt
if [ -n "$NESTED" ]; then F="--nested --network=none"; else F="--TESTONLY-unsafe-nonroot --ignore-cgroups --network=host"; fi
R="/opt/gv/runsc --root=/run/r $F --overlay2=root:memory"
C='["CAP_CHOWN","CAP_DAC_OVERRIDE","CAP_FSETID","CAP_FOWNER","CAP_MKNOD","CAP_NET_RAW","CAP_SETGID","CAP_SETUID","CAP_SETFCAP","CAP_SETPCAP","CAP_NET_BIND_SERVICE","CAP_SYS_CHROOT","CAP_KILL","CAP_AUDIT_WRITE"]'
boot(){ # name rootfs flags
  mkdir -p /b/$1; cat > /b/$1/config.json <<J
{"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["sleep","1000"],"env":["PATH=/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin","DEBIAN_FRONTEND=noninteractive"],"cwd":"/","capabilities":{"bounding":$C,"effective":$C,"permitted":$C}},"root":{"path":"$2"},"hostname":"$1","mounts":[{"destination":"/proc","type":"proc"},{"destination":"/dev","type":"tmpfs"},{"destination":"/sys","type":"sysfs"},{"destination":"/tmp","type":"tmpfs"}],"linux":{"namespaces":[{"type":"pid"},{"type":"network"},{"type":"mount"},{"type":"ipc"},{"type":"uts"}]}}
J
  s=$(date +%s%N); $R $3 run -detach -bundle /b/$1 $1 </dev/null >/tmp/o.$1 2>&1 || { fail=1; tail -5 /tmp/o.$1; }
  echo "$1: booted in $(( ($(date +%s%N)-s)/1000000 )) ms"; }
x(){ local n=$1; shift; timeout 100 $R exec $U $n sh -c "$*" </dev/null 2>&1 | tail -${T:-4}; }
ok(){ if [ "$2" = "$3" ]; then echo "ok   $1: $2"; else fail=1; echo "FAIL $1: got '$2', want '$3'"; fi; }
sum(){ (cd $1; find . -printf '%p %m %U:%G %s %T@ %l %n\n' | sort | md5sum); }

A=$(/opt/sbx-image -q -cache /c debian:12-slim); B=$(/opt/sbx-image -q -cache /c alpine:3.20); before=$(sum $A)
boot deb $A --allow-suid; boot nosuid $A; boot alp $B --allow-suid
. /etc/os-release; echo "Job image: $PRETTY_NAME"
ok "image" "$(x deb '. /etc/os-release; echo $ID$VERSION_ID')" debian12
ok "other image, same host" "$(x alp '. /etc/os-release; echo $ID')" alpine
ok "owner and mode of /etc/shadow" "$(x deb 'stat -c "%a %u:%g" /etc/shadow')" "640 0:42"
ok "setuid bit of su" "$(x deb 'stat -c "%a %u:%g" /bin/su')" "4755 0:0"
ok "sticky /var/tmp" "$(x deb 'stat -c "%a" /var/tmp')" 1777
ok "number of setuid files" "$(x deb 'find / -xdev -perm -4000 | wc -l')" "$(find $A -perm -4000 | wc -l)"
ok "chown" "$(x deb 'useradd -m bob; touch /f; chown bob:bob /f; stat -c %U:%G /f')" bob:bob
for n in deb nosuid; do x $n 'cp /usr/bin/id /usr/bin/sid; chmod 4755 /usr/bin/sid'; done
U="-user 1000:1000"
ok "setuid program, --allow-suid" "$(x deb 'sid -u')" 0
ok "setuid program without the flag" "$(x nosuid 'sid -u')" 1000
ok "bob cannot read shadow" "$(T=1 x deb 'cat /etc/shadow >/dev/null 2>&1 || echo refused')" refused
U=
if [ -z "$NESTED" ]; then
s=$(date +%s%N)
for n in deb nosuid; do
  x $n "echo 'nameserver 8.8.8.8' > /etc/resolv.conf; (apt-get update && apt-get install -y sudo) >/tmp/apt 2>&1 || tail -5 /tmp/apt; id bob >/dev/null 2>&1 || useradd -m bob; echo 'bob ALL=(ALL) NOPASSWD:ALL' > /etc/sudoers.d/bob" &
done; wait; echo "apt-get install in both: $(( ($(date +%s%N)-s)/1000000 )) ms"
ok "installed sudo" "$(x deb 'stat -c "%a %u:%g" /usr/bin/sudo')" "4755 0:0"
U="-user 1000:1000"
ok "sudo as bob, --allow-suid" "$(T=1 x deb 'sudo -n id -u')" 0
echo "sudo as bob without --allow-suid: $(T=2 x nosuid 'sudo -n id -u; stat -c %a /usr/bin/sudo')"
fi
U=
ok "rootfs unchanged on the host" "$(sum $A)" "$before"
ok "sandboxes are apart" "$(x nosuid 'ls /f 2>&1 | grep -c No')" 1
echo "failures: $fail"
