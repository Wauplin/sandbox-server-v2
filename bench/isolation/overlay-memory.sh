#!/bin/bash
# What 3 GB written in a sandbox costs the Job's memory limit, per overlay medium. overlay-memory.sh <runsc dir with --nested>
exec 2>&1; mkdir -p /opt/gv /b /run/r /filestore; cp -r "$1"/* /opt/gv/; chmod -R +x /opt/gv
echo '{"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["sleep","100"],"env":["PATH=/usr/bin:/bin"],"cwd":"/"},"root":{"path":"/"},"mounts":[{"destination":"/proc","type":"proc"}],"linux":{"namespaces":[{"type":"pid"},{"type":"network"},{"type":"mount"}]}}' > /b/config.json
m(){ awk -v n="$1" '/^(anon|shmem|file) /{a[$1]=$2/1048576}END{printf "%s: anon %d MB, shmem %d MB, page cache without shmem %d MB\n",n,a["anon"],a["shmem"],a["file"]-a["shmem"]}' /sys/fs/cgroup/memory.stat; }
for o in root:memory root:dir=/filestore; do
  R="/opt/gv/runsc --root=/run/r --nested --ignore-cgroups --network=none --overlay2=$o"; m "$o before"
  $R run -detach -bundle /b s </dev/null >/tmp/o 2>&1 || cat /tmp/o; s=$(date +%s%N); $R exec s dd if=/dev/zero of=/root/x bs=1M count=3072 | tail -1; m "$o after 3 GB"
  $R exec s rm /root/x; sleep 2; m "$o after rm"; $R delete -force s; sleep 1
done
