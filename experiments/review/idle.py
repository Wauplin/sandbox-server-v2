from common import *
import http.client
o = {**OPTS, "idle_timeout": 15}
a, b = [f.result() for f in [ThreadPoolExecutor(2).submit(Host.launch, "python:3.12-slim", **o) for _ in range(2)]]
try:
    print(a.job_id, b.job_id)
    bad = Http(a.url, {"X-Sandbox-Token": "wrong"}); s = b.create(); s.service("sleep 1000"); t0 = time.time()
    r = b.http.open("GET", f"{s._path}/files/read", params={"path": "/dev/zero"}) if False else None
    while time.time() - t0 < 60:
        x = bad.open("GET", "/v2/sandboxes"); x.read(); bad.done(x); time.sleep(5)
    print("a (401 requests every 5 s)", a.status()["stage"], "| b (a sandbox with a service, no request)", b.status()["stage"])
    say("requests with a wrong token keep a Job alive", a.status()["stage"] == "RUNNING", "60 s with idle_timeout=15")
finally: a.close(); b.close()
