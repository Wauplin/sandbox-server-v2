#!/bin/bash
# checks.sh inside nested gVisor, for the same comparison row (host network only so that apt works here). gvisor-checks.sh <runsc dir>
exec 2>&1; export RUNSC_NO_NS=1; mkdir -p /opt/gv /b /run/r /filestore /alt; cp -r "$1"/* /opt/gv/; chmod -R +x /opt/gv; cp "$(dirname "$0")"/checks.sh /alt/
python3 - <<'P'
import json
caps=["CAP_"+c for c in "CHOWN SETUID SETGID DAC_OVERRIDE FOWNER KILL FSETID SYS_CHROOT NET_BIND_SERVICE NET_RAW SETPCAP AUDIT_WRITE MKNOD SETFCAP SYS_ADMIN SYS_PTRACE".split()]
json.dump({"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["bash","/alt/checks.sh"],"env":["PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin","HOME=/root"],"cwd":"/","capabilities":{k:caps for k in("bounding","effective","permitted")},"rlimits":[{"type":"RLIMIT_NOFILE","hard":65536,"soft":65536}]},"root":{"path":"/"},"hostname":"sbx","mounts":[{"destination":"/proc","type":"proc"},{"destination":"/dev","type":"tmpfs"},{"destination":"/dev/pts","type":"devpts"},{"destination":"/sys","type":"sysfs"},{"destination":"/tmp","type":"tmpfs"}],"linux":{"namespaces":[{"type":t} for t in("pid","mount","ipc","uts")]}},open("/b/config.json","w"))
P
for f in "" "--allow-suid"; do echo "=== gvisor $f"; /opt/gv/runsc --root=/run/r --TESTONLY-unsafe-nonroot --ignore-cgroups --network=host --overlay2=root:dir=/filestore $f run -bundle /b s$RANDOM </dev/null; done
