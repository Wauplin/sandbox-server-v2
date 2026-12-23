from common import *
with Host.launch("python:3.12-slim", **OPTS) as h:
    print(h.job_id)
    q = h.create(memory_mb=300); victim = h.create()
    vp = victim.start("python3 -c 'import time; b=bytearray(b\"x\")*(900<<20); time.sleep(250)'")
    q.files.write("/.sbx-guest/g2", "#!/bin/sh\nexec cat /dev/zero >&2\n", mode="755"); q.run("mv /.sbx-guest/g2 /.sbx-guest/guest")
    def st():
        try: q.files.stat("/x")
        except BaseException as e: print("     stat ->", type(e).__name__, str(e)[:150])
    threading.Thread(target=st, daemon=True).start()
    for i in range(40):
        time.sleep(1)
        try: d = debug(h); print("    ", i, "s daemon rss", d["rss_mb"], "job", d["job_mb"], "/", d["job_max_mb"], "| victim", victim.refresh()["state"], victim.info["reason"][:140], "| attacker", q.refresh()["state"], flush=True)
        except BaseException as e: print("     ", type(e).__name__, str(e)[:300]); break
    time.sleep(5); print("     job status", h.status())
