"""About 200 create, exec, kill cycles, 8 at once, on one host; then what the daemon still holds."""
from common import *
with Host.launch("python:3.12-slim", **OPTS) as h:
    h.create("debian:12-slim").kill(); base = debug(h, gc=True); print(h.job_id, "start", brief(base), flush=True)
    errs, lost, slow = [], [], []
    stop = time.time() + 170
    def cycle(i):
        if time.time() > stop: return 0
        try:
            t = time.time(); s = h.create("debian:12-slim" if i % 2 else None); slow.append(time.time() - t)
            def ex(j): return s.run(f"head -c 200000 /dev/zero | tr '\\0' x; echo {i}-{j} >&2", check=False)
            for j in range(3):
                r = ex(j)
                if len(r.stdout) != 200000 or r.stderr != f"{i}-{j}\n" or not r.ok: lost.append((i, j, len(r.stdout), r.stderr, r.reason, r.detail))
            if i % 10 == 0: s.start("sleep 1000")
            if i % 7 == 0:  # kill while commands run
                p = [s.start("yes") for _ in range(2)]; time.sleep(.2)
            s.kill()
        except BaseException as e: errs.append((i, type(e).__name__, str(e)[:200]))
        return 1
    done = 0
    with ThreadPoolExecutor(8) as ex:
        for k in range(5):
            done += sum(ex.map(cycle, range(k * 40, k * 40 + 40))); print(done, brief(debug(h)), flush=True)
    time.sleep(3)
    print("errors", len(errs), errs[:5]); print("lost output", len(lost), lost[:5])
    slow.sort(); print("create p50/p95/max", slow[len(slow)//2], slow[int(len(slow)*.95)], slow[-1])
    d = debug(h, gc=True); print("after gc", brief(d), "creations", d["creations"])
    s = h.create(); f0 = debug(h)
    with ThreadPoolExecutor(8) as ex: list(ex.map(lambda _: s.run("true"), range(100)))
    f1 = debug(h, gc=True); say("each finished command keeps a descriptor", f1["fds"] - f0["fds"] > 90, (f0["fds"], f1["fds"]))
    for _ in range(3): s.fork()[0].kill()
    d = debug(h); say("snapshots of fork() are never removed", d["dirs"]["s"] == 3, d["dirs"])
