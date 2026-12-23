# Checkpoint while the stress test runs, let the original go on, restore the checkpoint twice: all must say OK.
gcc -O1 -pthread -static -o /stress /stress.c || exit 1
b=${BUILDS%% *}; R="/opt/gv/$b/runsc --root=/run/r --nested --allow-suid --nested-hide=/opt/gv,/run/r,/b --network=none --overlay2=root:dir=/fs"
for i in 1 2 3; do
  d=/b/c$i; mkdir -p $d; EXTRA=; sbx(){ :; }
  python3 - "/stress 12 6 1" >$d/config.json <<P
import json,sys
c=[$CAPS]
json.dump({"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["sh","-c",sys.argv[1]],"env":["PATH=/usr/bin:/bin"],"cwd":"/","capabilities":{k:c for k in("bounding","effective","permitted")}},"root":{"path":"/"},"hostname":"sbx","mounts":[{"destination":"/proc","type":"proc"},{"destination":"/dev","type":"tmpfs"}],"linux":{"namespaces":[{"type":t} for t in("pid","network","mount","ipc","uts")]}},sys.stdout)
P
  $R run -detach -bundle $d c$i </dev/null >/o$i 2>&1; sleep 4
  $R checkpoint -leave-running -image-path /b/img$i c$i || echo "checkpoint failed"
  for k in a b; do $R restore -detach -bundle $d -image-path /b/img$i c$i$k </dev/null >/o$i$k 2>&1 || echo "restore failed"; done
done
sleep 25; for f in /o[0-9]*; do echo "$f: $(tr '\n' ';' <$f)"; done
