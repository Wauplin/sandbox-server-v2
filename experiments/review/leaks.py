from common import *
import socket
FAKE = "#!/bin/sh\ncase \"$1\" in\n%s\nesac\n"
with Host.launch("python:3.12-slim", **{**OPTS, "idle_timeout": 20}) as h:
    print(h.job_id, brief(debug(h)))
    s = h.create()
    def cut_reads():
        """An ordinary client that gives up a download."""
        s.run("truncate -s 5G /sparse")
        for i in range(10):
            r = h.http.open("GET", f"{s._path}/files/read", params={"path": "/sparse"}); r.read(1000); r.sbx_conn.close()
        time.sleep(8); d = debug(h); say("aborted downloads leave processes and requests", d["conns"] > 3, brief(d))
    def cut_ports():
        s.start(["python", "-c", "import socket,time\ns=socket.create_server(('127.0.0.1',9000));l=[]\nwhile 1: l.append(s.accept())"]); time.sleep(1)
        for i in range(10):
            r = threading.Thread(target=lambda: None)
            c = h.http._connect(); c.timeout = 60; c.connect(); c.request("GET", f"{s._path}/ports/9000/", headers=h.http._headers); time.sleep(.4); c.close()
        time.sleep(5); d = debug(h); say("aborted port requests leave processes", d["procs"].get("runsc exec guest-connect", 0) > 3, brief(d))
    def timeout_evaded():
        q = h.create()
        q.run("mv /.sbx-guest/guest /.sbx-guest/real; printf '#!/bin/sh\\nexec sleep 1000\\n' > /.sbx-guest/guest; chmod +x /.sbx-guest/guest")
        t = time.time(); p = q.start("sleep 100", timeout=2); time.sleep(12)
        say("a replaced helper disables timeouts", p.info()["running"], f"running after {time.time()-t:.0f} s with timeout=2; {debug(h)['procs']}")
        q.kill(); time.sleep(1); print("     after kill of the sandbox", debug(h)["procs"])
    def stderr_flood():
        q = h.create(memory_mb=300); victim = h.create(); 
        victim.run("python3 -c 'b=bytearray(b\"x\")*(200<<20)'"); vp = victim.start("python3 -c 'import time; b=bytearray(b\"x\")*(900<<20); time.sleep(200)'")
        q.run("printf '#!/bin/sh\\nexec cat /dev/zero >&2\\n' > /.sbx-guest/guest; chmod +x /.sbx-guest/guest")
        def st():
            try: q.files.stat("/x")
            except BaseException as e: print("     stat ->", type(e).__name__, str(e)[:150])
        for _ in range(1): threading.Thread(target=st, daemon=True).start()
        for i in range(14):
            time.sleep(3)
            try: d = debug(h); print("    ", i * 3, "s daemon rss", d["rss_mb"], "job", d["job_mb"], "/", d["job_max_mb"], "victim", victim.refresh()["state"], victim.info["reason"], flush=True)
            except BaseException as e: print("     ", type(e).__name__, str(e)[:300]); break
        print("     job", h.status()); print("     box", q.id, "victim", victim.id)
    for f in (cut_reads, cut_ports, timeout_evaded): step(f)
    s.kill(); time.sleep(3); print("     after killing the sandbox", brief(debug(h)))
    step(stderr_flood)
