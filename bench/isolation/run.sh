#!/bin/bash
# Inside a Job (python:3.12): prepare once, then run suite.py under each named approach, one after the other.
#   run.sh <dir with runsc> <approach>...      env: BENCH_ONLY, BENCH_REPS, GVX_<name>="extra runsc flags"
# Prefix N@ runs N copies at once (8@native), each with its own work folder or sandbox.
# Approaches: native | gv-<platform>-<overlay>[-<name>]  (platform: systrap ptrace; overlay: mem file self none)
exec 2>&1
HERE=$(cd "$(dirname "$0")" && pwd); GV=$1; shift
export RUNSC_NO_NS=1; mkdir -p /opt/gv /b /work /run/r /filestore; cp -r "$GV"/* /opt/gv/; chmod -R +x /opt/gv
for d in ${EXTRA_GV:-}; do cp -r "$d" /opt/; chmod -R +x "/opt/$(basename "$d")"; done   # other builds: GVE_x=GVBIN=/opt/<name>
q=$(cut -d' ' -f1 /sys/fs/cgroup/cpu.max 2>/dev/null); p=$(cut -d' ' -f2 /sys/fs/cgroup/cpu.max 2>/dev/null)
case "$q" in ''|max) BENCH_NCPU=$(nproc);; *) BENCH_NCPU=$(( (q+p-1)/p ));; esac; export BENCH_NCPU
echo "HOST nproc=$(nproc) cpu.max=$q/$p ncpu=$BENCH_NCPU $(grep -m1 'model name' /proc/cpuinfo) thp=$(cat /sys/kernel/mm/transparent_hugepage/{enabled,shmem_enabled} | tr '\n' ' ') $(df -h / | tail -1)"
python3 "$HERE/suite.py" prepare /data || exit 1
cp "$HERE/suite.py" /data/
throttled(){ awk '/nr_throttled|throttled_usec|usage_usec/{printf "%s=%s ",$1,$2}' /sys/fs/cgroup/cpu.stat; }
gv(){ # label platform overlay flags...
  local label=$1 plat=$2 ov=$3; shift 3
  case $ov in mem) ov=root:memory;; file) ov=root:dir=/filestore;; self) ov=root:self;; none) ov=none;; esac
  local b=/b/$BASHPID; mkdir -p $b; python3 - "$label" $b <<'P'
import json,os,sys
caps=["CAP_"+c for c in "CHOWN SETUID SETGID DAC_OVERRIDE FOWNER KILL FSETID SYS_CHROOT NET_BIND_SERVICE SETPCAP AUDIT_WRITE MKNOD SETFCAP".split()]
env=["PATH="+os.environ["PATH"],"HOME=/root"]+[f"{k}={v}" for k,v in os.environ.items() if k.startswith("BENCH_")]
json.dump({"ociVersion":"1.0.0","process":{"user":{"uid":0,"gid":0},"args":["python3","/data/suite.py","run","/data","/work",sys.argv[1]],"env":env,"cwd":"/","capabilities":{k:caps for k in("bounding","effective","permitted")},"rlimits":[{"type":"RLIMIT_NOFILE","hard":65536,"soft":65536}]},"root":{"path":"/"},"hostname":"sbx","mounts":[{"destination":"/proc","type":"proc"},{"destination":"/dev","type":"tmpfs"},{"destination":"/sys","type":"sysfs"},{"destination":"/tmp","type":"tmpfs"}],"linux":{"namespaces":[{"type":t} for t in("pid","network","mount","ipc","uts")]}},open(sys.argv[2]+"/config.json","w"))
P
  ${GVPRE:-} ${GVBIN:-/opt/gv}/runsc --root=/run/r ${GVBASE:---TESTONLY-unsafe-nonroot} --ignore-cgroups --network=none --platform="$plat" --overlay2="$ov" "$@" run -bundle $b "s$BASHPID" </dev/null
}
one(){ # approach copy
  local a=$1 plat ov name f e
  case $a in
    native) python3 /data/suite.py run /data /work/$2 native;;
    gv-*) IFS=- read -r _ plat ov name <<<"$a"; f=GVX_$name; e=GVE_$name; ( [ -n "$name" ] && [ -n "${!e:-}" ] && export ${!e}; gv "$a" "$plat" "$ov" ${name:+${!f}} );;
    *) echo "unknown $a";;
  esac; }
for x in "$@"; do
  n=1; a=$x; case $x in *@*) n=${x%%@*}; a=${x#*@};; esac
  s=$(date +%s%N); u=$(throttled)
  for i in $(seq $n); do one "$a" $i & done; wait
  echo "WALL $x $(( ($(date +%s%N)-s)/1000000 ))ms before: $u after: $(throttled)"; rm -rf /work/*
done
