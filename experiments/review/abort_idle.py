from common import *
a, b = [f.result() for f in [ThreadPoolExecutor(2).submit(Host.launch, "python:3.12-slim", **{**OPTS, "idle_timeout": 15}) for _ in range(2)]]
try:
    for h in (a, b): s = h.create(); s.run("truncate -s 5G /f")
    r = a.http.open("GET", f"{a.list() and '/v2/sandboxes/' + a.list()[0]['id']}/files/read", params={"path": "/f"}); r.read(1000); r.sbx_conn.close()
    time.sleep(50); sa, sb = a.status()["stage"], b.status()["stage"]
    say("one abandoned download disables the idle shutdown", sa == "RUNNING" and sb != "RUNNING", f"50 s later, idle_timeout=15: with it {sa}, without {sb}")
finally: a.close(); b.close()
