"""Ordinary create, exec, kill until the host refuses. `cycles.py reap`: with pid 1 as a reaper (reap.go.txt)."""
from common import *
opts = {**OPTS, "server_env": {"SBX_REAP": "1"}} if sys.argv[1:] == ["reap"] else OPTS
with Host.launch("python:3.12-slim", **opts) as h:
    print(h.job_id, sys.argv[1:]); n, bad, stop = [0], [], time.time() + 150
    def loop(_):
        while time.time() < stop and not bad and n[0] < 700:
            try:
                s = h.create(memory_mb=300); s.run("true"); s.kill(); n[0] += 1
            except BaseException as e: bad.append(f"{type(e).__name__} {str(e)[:250]}")
    with ThreadPoolExecutor(10) as ex: list(ex.map(loop, range(10)))
    d = debug(h); say("ordinary cycles use up the Job's processes", bad, f"{n[0]} sandboxes, then: {bad[:2]}; {brief(d)} pids {d['pids']}")
    if bad:
        time.sleep(10)
        try: h.create(); print("     recovered")
        except SandboxError as e: print("     10 s later:", str(e)[:200])
