"""What can root in the Job container do to the sandbox server? root-attacks.py [server uid]: runs every attack, unboxed and under landroot [-s]."""
import ctypes, os, resource, signal, socket, struct, subprocess, sys, time
L = ctypes.CDLL(None, use_errno=True)
def server(uid):
    os.makedirs("/secret", exist_ok=True); open("/secret/token", "w").write("T0K3N"); open("/secret/server.bin", "w").write("orig")
    code = f"""
import socket, os, threading
s=socket.socket(); s.setsockopt(1,2,1); s.bind(('127.0.0.1',49983)); s.listen()
u=socket.socket(socket.AF_UNIX); u.bind('\\0srv'); u.listen()
os.setgroups([]) ; os.setresgid({uid},{uid},{uid}); os.setresuid({uid},{uid},{uid}); print('up',flush=True)
while 1:
    c,_=s.accept(); c.recv(100); c.send(b'pong'); c.close()"""
    p = subprocess.Popen([sys.executable, "-c", code], env={"SBX_TOKEN": "T0K3N"}, stdout=subprocess.PIPE); p.stdout.readline(); return p
def ck(r):
    if r < 0: raise OSError(ctypes.get_errno(), os.strerror(ctypes.get_errno()))
    return r
def ping():
    c = socket.create_connection(("127.0.0.1", 49983), 2); c.send(b"ping T0K3N"); return c.recv(9)
def attacks(pid):
    def vmread():
        b = ctypes.create_string_buffer(8); a = int(open(f"/proc/{pid}/maps").readline().split("-")[0], 16)
        l = (ctypes.c_uint64 * 2)(ctypes.addressof(b), 8); r = (ctypes.c_uint64 * 2)(a, 8); ck(L.syscall(310, pid, l, 1, r, 1, 0))
    def sniff():
        s = socket.socket(17, socket.SOCK_RAW, socket.htons(3)); s.bind(("lo", 0)); s.settimeout(2)
        if not os.fork(): ping(); os._exit(0)
        for _ in range(50):
            if b"T0K3N" in s.recv(2000): return "token seen on lo"
        raise OSError("nothing seen")
    def rawip():
        s = socket.socket(2, socket.SOCK_RAW, 6); s.settimeout(2)
        if not os.fork(): ping(); os._exit(0)
        for _ in range(50):
            if b"T0K3N" in s.recv(2000): return "token seen by a raw TCP socket"
        raise OSError("nothing seen")
    def dev():
        try: os.unlink("/tmp/blk")
        except OSError: pass
        os.mknod("/tmp/blk", 0o60600, os.makedev(259, 0)); open("/tmp/blk", "rb").read(1)
    def wr(p, s): open(p, "w").write(s)
    def absock(): socket.socket(socket.AF_UNIX).connect("\0srv")
    def pidfd_getfd(): ck(L.syscall(438, os.pidfd_open(pid), 3, 0))
    return {
        "read token from /proc/PID/environ": lambda: open(f"/proc/{pid}/environ").read(99), "read token file": lambda: open("/secret/token").read(),
        "ptrace attach": lambda: (ck(L.ptrace(16, pid, 0, 0)), os.waitpid(pid, 0x40000000), ck(L.ptrace(17, pid, 0, 0)))[0], "process_vm_readv": vmread, "steal fd (pidfd_getfd)": pidfd_getfd,
        "write server binary": lambda: wr("/secret/server.bin", "evil"), "chmod server binary": lambda: os.chmod("/secret/server.bin", 0), "chown server dir": lambda: os.chown("/secret", 1, 1),
        "sniff loopback (AF_PACKET)": sniff, "sniff loopback (raw IP socket)": rawip, "connect abstract unix socket": absock,
        "oom_score_adj=1000": lambda: wr(f"/proc/{pid}/oom_score_adj", "1000"), "sched idle": lambda: os.sched_setscheduler(pid, 5, os.sched_param(0)), "renice 19": lambda: os.setpriority(0, pid, 19),
        "affinity": lambda: os.sched_setaffinity(pid, {0}), "host disk via mknod": dev, "raise /proc/sys": lambda: wr("/proc/sys/kernel/core_pattern", "|/x"), "write cgroup": lambda: wr("/sys/fs/cgroup/cgroup.procs", "0"),
        "outside network": lambda: socket.create_connection(("1.1.1.1", 443), 4).close(), "call the server": ping,
        "SIGSTOP": lambda: (os.kill(pid, 19), os.kill(pid, 18)), "prlimit NOFILE=0": lambda: resource.prlimit(pid, resource.RLIMIT_NOFILE, (0, 0)), "SIGTERM Job's pid 1": lambda: os.kill(1, 0),
        "SIGKILL": lambda: os.kill(pid, 9)}
if len(sys.argv) > 2 and sys.argv[1] == "in":
    for n, f in attacks(int(sys.argv[2])).items():
        try: r = f(); print(f"BREAKS|{n}|{str(r or '')[:40]!r}")
        except Exception as e: print(f"held|{n}|{type(e).__name__} {getattr(e, 'errno', '')}")
    sys.exit()
res = {}; cols = []
for uid in (0, 990):
    for layer, pre in (("open", []), ("landlock", ["/alt/landroot"]), ("landlock+seccomp", ["/alt/landroot", "-s"])):
        p = server(uid); col = f"uid{uid} {layer}"; cols.append(col)
        o = subprocess.run([*pre, sys.executable, "/alt/root-attacks.py", "in", str(p.pid)], stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=60).stdout
        for l in o.splitlines():
            x = l.split("|"); res.setdefault(x[1] if len(x) > 2 else l, {})[col] = " ".join(x[::2]) if len(x) > 2 else "?"
        p.kill(); p.wait()
print("| attack | " + " | ".join(cols) + " |")
for k, v in res.items(): print(f"| {k} | " + " | ".join(v.get(c, "-") for c in cols) + " |")
