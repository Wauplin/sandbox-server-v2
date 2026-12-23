"""Processes of killed sandboxes stay as zombies of sbxd (pid 1): how far until the Job cannot fork?"""
from common import *
with Host.launch("python:3.12-slim", **OPTS) as h:
    d = debug(h); print(h.job_id, "pids", d["pids"], "of", d["pids_max"])
    def hosts():
        for i in range(4):
            q = h.create(memory_mb=300); q.run("echo 1.1.1.1 fromsource >> /etc/hosts; cat /etc/hosts >/dev/null"); a = q.fork()[0]; print("     fork", i, "keeps the edit of /etc/hosts:", "fromsource" in a.run("cat /etc/hosts").stdout); q.kill(); a.kill()
    step(hosts)
    code = "import os,time\nn=0\nwhile True:\n  try:\n    if os.fork()==0:\n      time.sleep(1000)\n    n+=1\n  except OSError: time.sleep(1000)\n  if n%500==0: print(n,flush=True)"
    stop = time.time() + 100; dead = []
    def loop(_):
        while time.time() < stop and not dead:
            try:
                q = h.create(memory_mb=2500); p = q.start(["python", "-c", code]); time.sleep(14); i = q.refresh(); q.kill()
                if i["state"] != "running": print("     box died:", i["reason"][:120])
            except BaseException as e: dead.append(str(e)[:300])
    ts = [threading.Thread(target=loop, args=(i,)) for i in range(4)]; [t.start() for t in ts]
    while any(t.is_alive() for t in ts):
        time.sleep(8); d = debug(h); print("     pids", d["pids"], "zombies", d["procs"].get("zombie"), "job", d["job_mb"], "slab", d["slab_mb"], "boxes", d["boxes"], dead[:1], flush=True)
    d = debug(h); print("     all killed:", d["boxes"], "boxes, pids", d["pids"], "of", d["pids_max"], "slab MB", d["slab_mb"])
