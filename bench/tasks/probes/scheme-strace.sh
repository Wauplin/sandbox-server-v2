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
mkdir -p /opt/tb/task; tar xzf /dev2/bench-tasks/tasks/schemelike-metacircular-eval.tar.gz -C /opt/tb/task; mkdir -p /tests; cp -r /opt/tb/task/tests/. /tests; bash /opt/tb/task/solution/solve.sh >/dev/null 2>&1
R='printf "/tests/test/y_combinator.scm\n5\n3\n" | python3 interp.py /app/eval.scm >/dev/null'
cat > /ru.py <<'Z'
import resource,subprocess,time
t=time.time(); subprocess.run("""printf '/tests/test/y_combinator.scm\n5\n3\n' | python3 interp.py /app/eval.scm >/dev/null""",shell=True); r=resource.getrusage(resource.RUSAGE_CHILDREN); print("wall %.2f user %.2f sys %.2f minflt %d nvcsw %d nivcsw %d maxrss %d"%(time.time()-t,r.ru_utime,r.ru_stime,r.ru_minflt,r.ru_nvcsw,r.ru_nivcsw,r.ru_maxrss))
t=time.time(); x=0
for i in range(10**7): x+=i*i%7
print("loop %.2f"%(time.time()-t))
Z
echo native; python3 /ru.py; grep -n "setrecursion\|stack_size\|threading\|resource\|time\." interp.py | head
(python3 /ru.py > /dev/null & sleep 1; p=$(pgrep -f "interp.py /app" | tail -1); cat /proc/$p/status | grep -E "Threads|VmStk|VmRSS")
boot a --network=none; echo gv; x a 'python3 /ru.py'
echo "stats"; $RB --debug usage a 2>&1 | tail -3
boot t --network=none --strace --debug --debug-log=/tmp/lt/; x t "$R"
grep -hoE "python3 X [a-z_0-9]+" /tmp/lt/*boot* | sort | uniq -c | sort -rn | head -8; grep -h "python3 X" /tmp/lt/*boot* | tail -3000 | cut -c40-200 | head -8
boot p --network=none --profile --profile-cpu=/tmp/cpu.prof --profile-dir=/tmp 2>/dev/null; ls /tmp/*.prof; perf --version
