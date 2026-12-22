from common import *
with Host.launch("python:3.12-slim", **OPTS) as h:
    print(h.job_id, h.timings, brief(debug(h)), debug(h)["nofile"], debug(h)["job_max_mb"], debug(h)["disk_total_mb"])
    s = h.create()

    def kill_right_after_start():
        p = s.start("sleep 1000"); p.kill(); time.sleep(3)
        say("kill just after start", p.info()["running"], p.info()["exit"])
    def tiny_timeout():
        t = time.time(); p = s.start("sleep 8", timeout=0.01); r = p.wait()
        say("timeout shorter than the start", time.time() - t > 5, f"{time.time()-t:.1f} s {r}")
    def term_then_clean():
        p = s.start(["python", "-c", "import signal,sys,time\nsignal.signal(15, lambda *a: sys.exit(0))\nprint('r',flush=True)\ntime.sleep(60)"])
        time.sleep(2); p.kill("TERM"); print("     TERM handled, exit 0 ->", p.wait())
    def stdin_held():
        t = time.time()
        p = s.start(["python", "-c", "import subprocess;subprocess.Popen(['sleep','25']);print('done')"], stdin="x" * 300000)
        while p.info()["running"] and time.time() - t < 15: time.sleep(.5)
        say("exit reported while a child holds an unread stdin", p.info()["running"], f"{time.time()-t:.1f} s")
    def oom_blame():
        q = h.create(memory_mb=300)
        a = q.start("sleep 6; false")
        q.run("python3 -c \"b=[]\nwhile True: b.append(bytearray(b'x')*(16<<20))\"", check=False)
        r = a.wait(); say("OOM of another command blamed on `sleep; false`", r.reason != "exited", r); q.kill()
    def fork_limits():
        q = h.create(memory_mb=512, cpus=1, disk_mb=200, max_pids=None) if False else h.create(memory_mb=512, cpus=1, disk_mb=200)
        q.run("echo 1.2.3.4 mine >> /etc/hosts")
        cmd = "grep MemTotal /proc/meminfo; nproc; df -m / | tail -1; grep mine /etc/hosts"
        f = q.fork()[0]
        a, b = q.run(cmd, check=False).stdout, f.run(cmd, check=False).stdout
        say("a fork loses the limits", a.split()[1] != b.split()[1], f"\n{a}--- fork\n{b}{f.refresh()['memory_mb']}")
        q.kill(); f.kill()
    def symlink_download():
        s.run("head -c 40000000 /dev/urandom > /big; ln -s /big /link; ln -s /etc /dlink; sha256sum /big")
        s.files.download("/link", "/tmp/sbx2rev/link"); n = os.path.getsize("/tmp/sbx2rev/link")
        say("download through a symlink is cut", n != 40000000, f"{n} of 40000000 bytes")
    def tar_unreadable():
        s.run("useradd -m bob; mkdir -p /d; head -c 3000000 /dev/urandom > /d/a; echo x > /d/b; chmod 600 /d/b; echo y > /d/c")
        q = h.create(user="bob"); q.run("mkdir -p /tmp/d; cd /tmp/d; for i in 1 2 3; do head -c 3000000 /dev/urandom > a$i; done; ln -s x y", check=False)
        q.run("echo x > /tmp/d/b; chmod 600 /tmp/d/b; echo y > /tmp/d/c; chown 0 /tmp/d/b", user="root")
        raw = q.files._call("GET", "tar", "/tmp/d")
        say("tar that fails half-way looks like a success", True, f"{len(raw)} bytes, no error raised")
        try: q.files.download("/tmp/d", "/tmp/sbx2rev/d"); print("     download() returned", sorted(os.listdir("/tmp/sbx2rev/d")))
        except Exception as e: print("     download() raised", type(e).__name__, e)
        q.kill()
    def read_cut():
        q = h.create(); q.run("truncate -s 2G /sparse")
        out = {}
        def rd():
            try: out["n"] = len(q.files.read("/sparse"))
            except BaseException as e: out["n"] = repr(e)[:300]
        t = threading.Thread(target=rd); t.start(); time.sleep(2.5); q.kill(); t.join()
        say("read() of a sandbox that dies returns short data", isinstance(out["n"], int) and out["n"] != 2 << 30, out["n"])
    def kill_init():
        for how in ("kill -9 1", "kill -9 -1", "dd if=/dev/zero of=/dev/shm/x bs=1M"):
            q = h.create(memory_mb=300); r = q.run(how, check=False, timeout=20)
            print("    ", how, "->", r.reason, r.exit_code, r.detail[:200], "| state", q.refresh()["state"], q.info["reason"][:150]); q.kill()
    def port_paths():
        s.start(["python", "-c", "import http.server as H\nclass X(H.BaseHTTPRequestHandler):\n def do_GET(self):\n  b=(self.path+'\\n'+str(self.headers)).encode();self.send_response(200);self.send_header('Content-Length',str(len(b)));self.end_headers();self.wfile.write(b)\n do_POST=do_GET\nH.HTTPServer(('0.0.0.0',8001),X).serve_forever()"])
        time.sleep(2)
        for p in ("/a%2Fb?q=%2F", "/a//b", "/x/../y"):
            r = h.http.open("GET", f"{s._path}/ports/8001{p}"); print("    ", p, "->", r.status, r.headers.get("location"), r.read().decode()[:700] if p[2] == "%" else r.read()[:20]); h.http.done(r)
    def tail_under_load():
        burn = [s.start("timeout 40 sh -c 'while :; do :; done'") for _ in range(12)]
        def one(i):
            r = s.run("head -c 3000000 /dev/zero | tr '\\0' x", check=False); return len(r.stdout), r.reason, r.exit_code
        with ThreadPoolExecutor(12) as ex: got = list(ex.map(one, range(36)))
        say("output lost at the end under load", any(n != 3000000 for n, _, _ in got), [g for g in got if g[0] != 3000000][:5])
    for f in (kill_right_after_start, tiny_timeout, term_then_clean, stdin_held, oom_blame, fork_limits, symlink_download, tar_unreadable, read_cut, kill_init, port_paths, tail_under_load): step(f)
