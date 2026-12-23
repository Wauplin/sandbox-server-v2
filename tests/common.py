"""Tests on real Jobs. Each file is independent: run them in parallel with tests/run.sh."""
import os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(__file__), "..", "client"))
from sbx import *  # noqa

# This suite may run where the Jobs proxy refuses the login: the sandbox token then protects the server alone.
OPTS = dict(public=os.environ.get("SBX_PUBLIC", "1") == "1", idle_timeout=60, timeout=300, start_timeout=float(os.environ.get("SBX_START_TIMEOUT", 90)))
failures = []


def check(name, ok, info=""):
    print(f"{'ok  ' if ok else 'FAIL'} {name} {info}", flush=True)
    if not ok:
        failures.append(name)


def timed(name, f):
    t = time.time()
    r = f()
    print(f"     {name}: {1000 * (time.time() - t):.0f} ms", flush=True)
    return r


def end():
    sys.exit(f"{len(failures)} failed: {failures}" if failures else 0)
