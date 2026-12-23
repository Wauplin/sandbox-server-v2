from common import *
import resource
from concurrent.futures import ThreadPoolExecutor
h = Host.launch("python:3.12-slim", **OPTS)
s = h.create()
def dir_link():
    s.run("mkdir -p /real/sub; echo a > /real/a; ln -s /real /dirlink")
    with tempfile.TemporaryDirectory() as d:
        s.files.download("/dirlink", d); say("download of a link to a directory is empty, without an error", not os.listdir(d), os.listdir(d))
def abs_link():
    s.run("mkdir /al; echo a > /al/a; ln -s /etc/hostname /al/b")
    with tempfile.TemporaryDirectory() as d:
        try: s.files.download("/al", d); say("directory with an absolute link", False, os.listdir(d))
        except Exception as e: say("download of a directory that holds an absolute link fails", True, f"{type(e).__name__}: {str(e)[:150]}; got {os.listdir(d)}")
def early_kill():
    errs, slow = [], []
    def one(i):
        p = s.start(f"sleep 7{i:03d}")
        try: p.kill()
        except SandboxError as e: errs.append(str(e)[:80])
        return p
    for width in (1, 24):
        errs.clear()
        with ThreadPoolExecutor(width) as ex: ps = list(ex.map(one, range(24)))
        time.sleep(6)
        live = sum(p.info()["running"] for p in ps)
        say(f"kill() just after start(), {width} at once", live or errs, f"{live} of 24 still running 6 s after kill() returned; {len(errs)} errors {set(errs)}")
        [p.kill() for p in ps]
def workdir():
    r = s.run("pwd", cwd="/not/there", check=False); print("     missing cwd:", r)
def tty():
    p = s.start("tty; id -un; stty size; ls -l $(tty); echo x > /dev/tty && echo devtty", tty=True, user="nobody"); r = p.wait(); print("     tty as nobody:", repr(r.stdout), r.reason, r.exit_code)
    p = s.start("cat", tty=True, open_stdin=True); p.write_stdin("hi\n", close=True); time.sleep(3); say("closing stdin of a terminal does not end cat", p.info()["running"]); p.kill()
    p = s.start("sleep 50 & sleep 60", tty=True, timeout=2); r = p.wait(); print("     tty timeout:", r.reason, s.run("ps aux 2>/dev/null | grep -c '[s]leep 50'; for f in /proc/[0-9]*/cmdline; do tr '\\0' ' ' < $f; echo; done | grep -c '^sleep [56]0'", check=False).stdout)
    p = s.start("yes", tty=True); time.sleep(1); p.kill("INT"); time.sleep(2); print("     tty yes after INT running:", p.info()["running"], p.info()["exit"]); p.kill()
def term_reason():
    p = s.start("trap 'echo bye; exit 0' TERM; while :; do sleep .1; done"); time.sleep(1); p.kill("TERM"); print("     TERM handled, exit 0:", p.wait())
    p = s.start("trap '' TERM; sleep 4; echo done"); time.sleep(1); p.kill("TERM"); print("     TERM ignored:", p.wait())
def drain():
    burn = s.start("for i in $(seq 40); do python3 -c 'while 1: pass' & done; wait")
    time.sleep(3); sizes = {}
    def one(i): return len(s.run("head -c 60000 /dev/zero | tr '\\0' a", check=False).stdout)
    with ThreadPoolExecutor(24) as ex:
        for n in ex.map(one, range(200)): sizes[n] = sizes.get(n, 0) + 1
    burn.kill(); say("output cut on a busy host", set(sizes) != {60000}, sizes)
def sparse():
    s.run("mkdir /sp; truncate -s 300M /sp/hole; du -k /sp/hole")
    rss = lambda: int([l for l in open("/proc/self/status") if l.startswith("VmHWM")][0].split()[1]) >> 10
    a = rss(); t = time.time()
    with tempfile.TemporaryDirectory() as d: s.files.download("/sp", d); used = os.stat(d + "/hole").st_blocks >> 11
    say("a sparse file costs the client memory and disk", True, f"300 MB hole: peak memory {a} -> {rss()} MB, {used} MB written, {time.time()-t:.0f} s")
def emoji():
    rss = lambda: int([l for l in open("/proc/self/status") if l.startswith("VmHWM")][0].split()[1]) >> 10
    a = rss(); r = s.run("python3 -c \"import sys\nfor i in range(1600): sys.stdout.write('\\U0001F600' + 'x'*65000)\"", check=False)
    say("run() keeps all output", True, f"{len(r.stdout)>>20} M characters with emoji: peak memory {a} -> {rss()} MB")
def links():
    s.run("useradd -m alice; echo secret > /root/s; chmod 600 /root/s; ln -s /root/s /home/alice/l; mkdir /home/alice/d; ln -s /root /home/alice/d/r; chmod 700 /root; chown -h alice /home/alice/l")
    for name, f in {"read": lambda: s.files._call("GET", "read", "/home/alice/l", user="alice"), "write": lambda: s.files.write("/home/alice/l", "x", user="alice"), "write new": lambda: s.files.write("/home/alice/d/r/new", "x", user="alice"),
                    "delete": lambda: s.files._call("POST", "delete", "/home/alice/d/r/s", user="alice", retry=False), "list": lambda: s.files._call("GET", "list", "/home/alice/d/r", user="alice"), "mode": lambda: s.files._call("PUT", "write", "/home/alice/suid", body=b"x", mode="4777", user="alice")}.items():
        try: print("    ", name, "allowed", str(f())[:60])
        except SandboxError as e: print("    ", name, "refused", str(e)[:100])
    print("     caps of alice:", s.run("grep Cap /proc/self/status; ls -la /home/alice/suid /root", user="alice", check=False).stdout)
def fifo():
    s.run("mkfifo /ff"); t = time.time(); s.files._s._http._timeout = 5
    try: s.files.read("/ff"); e = "?"
    except SandboxError as x: e = str(x)[:80]
    print(f"     read of a FIFO, 5 s limit instead of 60: {time.time()-t:.0f} s {e}"); s.files._s._http._timeout = 60
which = sys.argv[1:] 
for f in (dir_link, abs_link, early_kill, workdir, tty, term_reason, links, sparse, emoji, drain, fifo):
    if not which or f.__name__ in which: step(f)
c = lambda: [h.close(), h.close()]
step(c); time.sleep(3); step(h.close)
