"""Review probes: they print what happens, `BUG` when a defect shows. Run: SBX_DIST=Wauplin/sbx2-dev/review python3 <file>"""
import json, os, sys, time, threading
from concurrent.futures import ThreadPoolExecutor
os.environ.setdefault("SBX_DIST", "Wauplin/sbx2-dev/review")  # the dev daemon plus GET /v2/debug (debug.go.txt)
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "client"))
from sbx import *  # noqa
from sbx.api import Http, SandboxError, CommandError
OPTS = dict(public=True, idle_timeout=60, timeout=290, start_timeout=90)

def say(name, bug, info=""):
    print(f"{'BUG ' if bug else 'held'} {name}: {info}", flush=True)

def step(f):
    """Run one probe; a failure does not stop the next ones."""
    t = time.time()
    try:
        f()
    except BaseException as e:
        print(f"ERR  {f.__name__}: {type(e).__name__}: {str(e)[:400]}", flush=True)
    print(f"     ({f.__name__} {time.time() - t:.1f} s)", flush=True)

def debug(h, gc=False):
    return h.http.call("GET", "/v2/debug", params={"gc": "1" if gc else None})

def brief(d):
    return {k: d[k] for k in ("goroutines", "fds", "deleted_fds", "deleted_mb", "rss_mb", "job_mb", "disk_free_mb", "conns", "boxes", "procs", "dirs")}
