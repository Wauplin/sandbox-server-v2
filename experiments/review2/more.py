from common import *
import subprocess, secrets
from concurrent.futures import ThreadPoolExecutor
h = Host.launch("python:3.12-slim", **OPTS)
s = h.create(); o = h.create()
def same_id():
    own, other = Host(h.url, s.info["token"]), Host(h.url, o.info["token"]); i = secrets.token_hex(16)
    go = lambda _: own.http.call("POST", f"{s._path}/exec", body={"cmd": "echo run >> /runs; echo secret; cat", "id": i, "background": True, "open_stdin": True}, retry=False)
    with ThreadPoolExecutor(12) as ex: list(ex.map(go, range(12)))
    r = other.http.call("POST", f"{o._path}/exec", body={"cmd": "echo other", "id": i}, retry=False)
    time.sleep(1); n = s.run("wc -l < /runs").stdout.strip()
    say("one id: 12 requests at once, then another sandbox with the same id", n != "1" or b"secret" in r, f"runs {n}; the other got {r[:40]}")
def early_kill_busy():
    burn = o.start("for i in $(seq 60); do python3 -c 'while 1: pass' & done; wait"); time.sleep(3); errs = []
    def one(i):
        p = s.start(f"sleep 8{i:03d}")
        try: p.kill()
        except SandboxError as e: errs.append(str(e)[:60])
        return p
    with ThreadPoolExecutor(24) as ex: ps = list(ex.map(one, range(72)))
    burn.kill(); time.sleep(8); live = [p.info() for p in ps]
    say("kill() just after start() on a busy host", errs or any(l["running"] for l in live), f"{sum(l['running'] for l in live)} of 72 still running 8 s after kill() returned; {len(errs)} errors {set(errs)}")
    [p.kill() for p, l in zip(ps, live) if l["running"]]
def pipe():
    with tempfile.TemporaryDirectory() as d:
        json.dump({h.job_id: {"url": h.url, "token": h.token, "namespace": h.namespace, "public": True}}, open(d + "/s.json", "w"))
        env = {**os.environ, "SBX_STATE_FILE": d + "/s.json", "PYTHONPATH": sys.path[0]}
        try: subprocess.run(["bash", "-c", f"{sys.executable} -m sbx.cli exec {h.job_id}/{s.id} 'yes' | head -1"], env=env, timeout=20, stdout=subprocess.PIPE); say("sbx exec yes | head -1", False)
        except subprocess.TimeoutExpired: say("sbx exec yes | head -1", True, "still running after 20 s")
    subprocess.run(["pkill", "-f", f"sbx.cli exec {h.job_id}"]); [s._http.call("POST", f"{s._path}/processes/{p['id']}/kill") for p in s.processes() if p["running"]]
def suid():
    print("     setuid copy of id as nobody:", s.run("cp /usr/bin/id /usr/bin/sid; chmod 4755 /usr/bin/sid; su nobody -s /bin/sh -c sid", check=False))
def fifo():
    s.run("mkfifo /ff"); s._http._timeout = 5; t = time.time()
    try: s.files.read("/ff"); e = "?"
    except SandboxError as x: e = str(x)[:60]
    say("read of a FIFO", True, f"{time.time()-t:.0f} s with a 5 s limit (default 60): {e}"); s._http._timeout = 60
for f in (same_id, early_kill_busy, pipe, suid, fifo): step(f)
h.close(); time.sleep(4)
def again(): h.close(); print("     close() of an ended Job: no error")
step(again); step(s.kill)
