from common import *
pool = Pool(per_host=2, max_hosts=2, host_image="python:3.12-slim", **OPTS)
try:
    a = pool.create(); b = pool.create(); c = pool.create(); print("hosts", a.host.job_id, b.host.job_id, c.host.job_id)
    res = {}
    def go():
        t = time.time()
        try: res["r"] = a.run("for i in $(seq 100); do echo $i; sleep 1; done", check=False)
        except BaseException as e: res["r"] = f"{type(e).__name__}: {e}"
        res["t"] = time.time() - t
    t = threading.Thread(target=go); t.start(); time.sleep(4); a.host.close(); t0 = time.time(); t.join(150)
    print("run() on a lost host ended after", round(time.time() - t0), "s:", str(res.get("r"))[:600], flush=True)
    for x in (a, b):
        t0 = time.time()
        try: x.kill()
        except BaseException as e: print("kill ->", round(time.time() - t0, 1), "s", type(e).__name__, str(e)[:300])
    bad = []
    for i in range(3):
        t0 = time.time()
        try: pool.create()
        except BaseException as e: bad.append(f"{time.time()-t0:.0f} s {type(e).__name__}: {str(e)[:200]}")
    say("Pool after a host died (real Jobs)", len(bad) == 3, bad)
finally: pool.close()
