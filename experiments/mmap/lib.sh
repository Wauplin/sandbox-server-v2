# Inside a Job. $BUILDS: folders of sbx2-dev/mmap-exp; each runs in its own sandbox with the flags of the daemon.
exec 2>&1
CAPS='"CAP_CHOWN","CAP_DAC_OVERRIDE","CAP_FSETID","CAP_FOWNER","CAP_MKNOD","CAP_SETGID","CAP_SETUID","CAP_SETPCAP","CAP_SYS_CHROOT","CAP_KILL"'
mkdir -p /run/r /b /fs
for b in $BUILDS; do mkdir -p /opt/gv/$b; cp -r /dev2/mmap-exp/$b/. /opt/gv/$b/; done; chmod -R +x /opt/gv
# sbx <build> <shell command>: run it as the first process of a new sandbox
sbx(){ local d=/b/$RANDOM$RANDOM; mkdir -p $d
python3 - "$2" >$d/config.json <<P
import json,sys
c=[$CAPS]
json.dump({"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["sh","-c",sys.argv[1]],"env":["PATH=/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin","HOME=/root"],"cwd":"/","capabilities":{k:c for k in("bounding","effective","permitted")},"rlimits":[{"type":"RLIMIT_NOFILE","hard":65536,"soft":65536}]},"root":{"path":"/"},"hostname":"sbx","mounts":[{"destination":"/proc","type":"proc"},{"destination":"/dev","type":"tmpfs"},{"destination":"/sys","type":"sysfs"}],"linux":{"namespaces":[{"type":t} for t in("pid","network","mount","ipc","uts")]}},sys.stdout)
P
/opt/gv/$1/runsc --root=/run/r --nested --allow-suid --nested-hide=/opt/gv,/run/r,/b --network=none --overlay2=root:dir=/fs --dcache=50000 $EXTRA run -bundle $d s${d##*/} </dev/null; }
echo "HOST $(uname -r) nproc=$(nproc) $(grep -m1 'model name' /proc/cpuinfo) $(cat /sys/fs/cgroup/cpu.max)"
