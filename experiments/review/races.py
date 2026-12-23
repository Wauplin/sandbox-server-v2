from common import *
with Host.launch("python:3.12-slim", **OPTS) as h:
    print(h.job_id)
    def tar_unreadable():
        q = h.create(); q.run("useradd -m bob"); sn = q.snapshot(); u = h.create(snapshot=sn.id, user="bob")
        u.run("mkdir -p /tmp/d; cd /tmp/d; for i in 1 2 3; do head -c 3000000 /dev/urandom > a$i; done")
        u.run("echo x > /tmp/d/b; chmod 600 /tmp/d/b; echo y > /tmp/d/c", user="root")
        raw = u.files._call("GET", "tar", "/tmp/d"); say("a tar that fails half-way is returned as a success", True, f"{len(raw)} bytes, no error")
        for bs in ("",):
            try: u.files.download("/tmp/d", "/tmp/sbx2rev/d3"); print("     download() returned", sorted(os.listdir("/tmp/sbx2rev/d3")))
            except Exception as e: print("     download() raised", type(e).__name__, e)
        q.kill(); u.kill()
    def explicit_kill():
        q = h.create()
        def one(_):
            p = q.start("sleep 60"); p.kill(); return p
        with ThreadPoolExecutor(16) as ex: ps = list(ex.map(one, range(48)))
        time.sleep(8); n = sum(p.info()["running"] for p in ps); say("kill() just after start() is lost", n, f"{n} of 48 still running after 8 s"); q.kill()
    def snapshot_vs_kill():
        out = []
        def one(i):
            q = h.create(memory_mb=300); r = []
            fs = [threading.Thread(target=lambda f=f: r.append(call(f))) for f in (q.snapshot, q.kill, q.kill, lambda: q.run("echo x; sleep 1", check=False))]
            [f.start() for f in fs]; [f.join() for f in fs]; return r
        def call(f):
            try: x = f(); return "ok" if x is None or hasattr(x, "size_kb") else (x.exit_code, x.reason)
            except SandboxError as e: return str(e)[:160]
            except BaseException as e: return repr(e)[:160]
        with ThreadPoolExecutor(4) as ex:
            from collections import Counter
            c = Counter(str(x) for r in ex.map(one, range(16)) for x in r)
        for k, v in c.most_common(12): print("    ", v, k[:300])
        time.sleep(3); d = debug(h); say("snapshot, exec and two kills at once leave something", d["procs"].get("runsc-sandbox boot", 0) or d["dirs"]["b"], brief(d))
    def fork_many():
        q = h.create(memory_mb=300); q.service("sleep 1000"); t = time.time(); f = q.fork(20); print("     20 forks", round(time.time() - t, 1), "s", all(x.run("echo a").stdout == "a\n" for x in f))
        with ThreadPoolExecutor(8) as ex: list(ex.map(lambda x: x.kill(), f + [q]))
        print("    ", brief(debug(h)))
    def capacity():
        d0 = debug(h)["boxes"]; ok, err = [], []
        def mk(_):
            try: ok.append(h.create(memory_mb=200))
            except SandboxError as e: err.append(str(e)[:80])
        with ThreadPoolExecutor(20) as ex: list(ex.map(mk, range(70)))
        say("more sandboxes than the capacity of 64", len(ok) + d0 > 64, f"{len(ok)} created, {len(err)} refused: {err[:1]}")
        with ThreadPoolExecutor(16) as ex: list(ex.map(lambda x: x.kill(), ok))
        time.sleep(1); print("    ", brief(debug(h)))
    def odd_requests():
        q = h.create()
        for m, p, b in [("POST", "/exec", {"cmd": "true", "cwd": "/nope"}), ("POST", "/exec", {"cmd": ["/nope"]}), ("POST", "/exec", {"cmd": "x" * 200000}), ("POST", "/exec", {"cmd": "a\0b"}), ("POST", "/exec", {"cmd": "echo hi", "user": "nobody2"}), ("GET", "/files/stat?path=/etc&user=-h", None), ("GET", "/files/read?path=/etc/passwd&length=x", None), ("GET", "/files/read?path=/nope", None), ("POST", "/exec", {"cmd": "env", "env": {"A=B": "c", "": "x"}}), ("GET", "/processes/zz/output?offset=99", None)]:
            r = h.http.open(m, q._path + p, body=b); print("    ", p[:40], str(b)[:40], "->", r.status, r.read()[:230]); h.http.done(r)
        p = q.start("echo hi"); p.wait(); r = h.http.open("GET", f"{q._path}/processes/{p.id}/output", params={"offset": 999}); print("     offset past the end ->", r.status, r.read()); h.http.done(r)
    def raw_fuzz():
        q = h.create(); q.files.write("/f.py", """
import socket,random,time
s=socket.socket(socket.AF_INET,socket.SOCK_RAW,255);s.setsockopt(0,3,1)
t=time.time();n=0
while time.time()-t<20:
    l=random.randrange(20,1400);b=bytearray(random.randbytes(l));b[0]=0x45;b[2:4]=l.to_bytes(2,'big');b[9]=random.choice([1,2,6,17,4]);b[12:16]=bytes([192,0,2,2]);b[16:20]=random.choice([bytes([192,0,2,1]),bytes([8,8,8,8])]);b[6:8]=random.choice([b'\\0\\0',b'\\x20\\0',b'\\0\\5'])
    try: s.sendto(bytes(b),(socket.inet_ntoa(bytes(b[16:20])),0));n+=1
    except OSError as e: pass
print(n)""")
        r = q.run(["python", "/f.py"], check=False); print("     raw packets:", r.stdout, r.stderr[-200:]); say("the daemon ends", False, brief(debug(h))); q.kill()
    for f in (tar_unreadable, explicit_kill, snapshot_vs_kill, fork_many, capacity, odd_requests, raw_fuzz): step(f)
