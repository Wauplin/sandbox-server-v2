from common import *
HELPER = "printf '#!/bin/sh\\n%s\\n' > /.sbx-guest/g2; chmod +x /.sbx-guest/g2; mv /.sbx-guest/g2 /.sbx-guest/guest"
with Host.launch("python:3.12-slim", **OPTS) as h:
    d = debug(h); print(h.job_id, {k: d[k] for k in ("pids_max", "pids", "pid_max", "job_max_mb", "nofile")})
    def etc_hosts():
        q = h.create(disk_mb=100, memory_mb=300); a = debug(h)["bundles_mb"]
        q.run("dd if=/dev/zero of=/etc/hosts bs=1M count=3000 2>/dev/null"); say("/etc/hosts writes to the Job's disk, over disk_mb=100", debug(h)["bundles_mb"] - a > 200, f"{a} -> {debug(h)['bundles_mb']} MB in /.sbx/b"); q.kill()
    def init_killed():
        got = []
        for i in range(8):
            q = h.create(memory_mb=300); r = q.run("sleep .3; kill -9 1; sleep 5", check=False); got.append((r.exit_code, r.reason, r.ok)); q.kill()
        say("a command cut by the end of its sandbox is reported as success", any(g[2] for g in got), got)
    def early_kill():
        import itertools
        bad = 0
        q = h.create()
        with ThreadPoolExecutor(16) as ex:
            ps = list(ex.map(lambda i: q.start("sleep 30", timeout=0.002), range(48)))
        time.sleep(6); bad = sum(p.info()["running"] for p in ps); say("timeouts that fire before the command has a pid are lost", bad, f"{bad} of 48 still running 6 s after timeout=0.002"); q.kill()
    def gateway_memory():
        q = h.create(memory_mb=300); b = debug(h)
        q.files.write("/c.py", """
import socket,ssl,threading,time,resource
resource.setrlimit(resource.RLIMIT_NOFILE,(4096,4096))
ip=socket.gethostbyname('huggingface.co');host='huggingface.co'
path='/gpt2/resolve/main/model.safetensors'
import urllib.request
class N(urllib.request.HTTPRedirectHandler):
    def redirect_request(self,*a): return None
try: urllib.request.build_opener(N).open('https://huggingface.co'+path)
except urllib.error.HTTPError as e: loc=e.headers['Location']
from urllib.parse import urlsplit
u=urlsplit(loc);l=[]
def go():
    try:
        c=ssl.create_default_context().wrap_socket(socket.create_connection((u.hostname,443),20),server_hostname=u.hostname)
        c.sendall(f'GET {u.path}?{u.query} HTTP/1.1\\r\\nHost: {u.hostname}\\r\\n\\r\\n'.encode());l.append(c)
    except Exception as e: print(repr(e)[:100],flush=True)
for _ in range(150):
    threading.Thread(target=go).start(); time.sleep(.03)
time.sleep(12);print(len(l),'open',flush=True);time.sleep(20)
""")
        p = q.start(["python", "/c.py"]); time.sleep(20); d = debug(h)
        say("memory that the gateway holds for one sandbox of 300 MB (150 of 1024 connections, unread)", d["rss_mb"] - b["rss_mb"] > 100, f"daemon {b['rss_mb']} -> {d['rss_mb']} MB, sockets {b['sock_mb']} -> {d['sock_mb']} MB, sandbox memory {d['job_mb']} MB"); p.kill(); print("    ", p.wait().stdout[-300:]); q.kill()
        time.sleep(2); print("     after", brief(debug(h, gc=True)))
    def stderr_flood():
        q = h.create(memory_mb=300); victim = h.create()
        vp = victim.start("python3 -c 'import time; b=bytearray(b\"x\")*(900<<20); time.sleep(200)'")
        q.run(HELPER % "exec cat /dev/zero >\\&2")
        def st():
            try: q.files.stat("/x")
            except BaseException as e: print("     stat ->", type(e).__name__, str(e)[:150])
        threading.Thread(target=st, daemon=True).start()
        for i in range(25):
            time.sleep(1)
            try: d = debug(h); print("    ", i, "s daemon rss", d["rss_mb"], "job", d["job_mb"], "/", d["job_max_mb"], "| victim", victim.refresh()["state"], victim.info["reason"][:120], "| attacker", q.refresh()["state"], flush=True)
            except BaseException as e: print("     ", type(e).__name__, str(e)[:300]); break
        print("     job status", h.status())
    for f in (etc_hosts, init_killed, early_kill, gateway_memory, stderr_flood): step(f)
