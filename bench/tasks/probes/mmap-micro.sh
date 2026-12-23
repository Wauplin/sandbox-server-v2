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
cat > /mb.py <<'Z'
import mmap,time,os,subprocess
def T(n,f,k=1):
    b=1e9
    for _ in range(3):
        t=time.perf_counter(); f(); b=min(b,time.perf_counter()-t)
    print(f"{n}: {b/k*1e6:.2f} us")
def mm(sz):
    def f():
        for _ in range(3000):
            m=mmap.mmap(-1,sz); 
            for i in range(0,sz,4096): m[i]=1
            m.close()
    return f
T("mmap+touch+munmap 16K",mm(16384),3000); T("same 256K",mm(262144),3000)
def big():
    m=mmap.mmap(-1,1<<28)
    for i in range(0,1<<28,4096): m[i]=1
    m.close()
T("touch 256M per page",big,65536)
T("getppid",lambda:[os.getppid() for _ in range(100000)],100000)
T("spawn true",lambda:[subprocess.run(["/bin/true"]) for _ in range(50)],50)
T("python -c pass",lambda:subprocess.run(["python3","-c","pass"]))
Z
cat > /s2.sh <<'Y'
cd /app; python3 /mb.py; s(){ local a=$(date +%s%N); printf '/app/eval.scm\n/tests/test/calculator.scm\n5\n3\n' | "$@" python3 interp.py /app/eval.scm >/dev/null; echo "calc: $(( ($(date +%s%N)-a)/1000000 )) ms :: $*"; }
s env; s env MALLOC_TRIM_THRESHOLD_=268435456 MALLOC_MMAP_THRESHOLD_=268435456 MALLOC_TOP_PAD_=67108864; s env PYTHONMALLOC=malloc MALLOC_TRIM_THRESHOLD_=268435456 MALLOC_TOP_PAD_=67108864
Y
echo "## native"; bash /s2.sh
v(){ echo "## $*"; n=$1; shift; boot $n --network=none "$@"; x $n 'bash /s2.sh'; }
v a; v b --platform=ptrace; v c --systrap-disable-fast-path
echo "## strace"; boot t --network=none --strace --debug --debug-log=/tmp/lt/; x t 'cd /app; printf "/tests/test/y_combinator.scm\n5\n3\n" | python3 interp.py /app/eval.scm >/dev/null'
grep -hoE "python3 X [a-z_0-9]+" /tmp/lt/*boot* | sort | uniq -c | sort -rn | head -8; grep -h "python3 X m" /tmp/lt/*boot* | tail -4000 | cut -c40-200 | tail -8
