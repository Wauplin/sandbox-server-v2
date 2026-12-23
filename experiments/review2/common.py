"""Probes of the second review. `BUG` when a defect shows."""
import os, sys, time, threading, tempfile, json
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "client"))
from sbx import *  # noqa
from sbx.api import SandboxError, Host, CommandError, Files
OPTS = dict(public=True, idle_timeout=60, timeout=290, start_timeout=120)
def say(name, bug, info=""): print(f"{'BUG ' if bug else 'held'} {name}: {info}", flush=True)
def step(f):
    t = time.time()
    try: f()
    except BaseException as e: print(f"ERR  {f.__name__}: {type(e).__name__}: {str(e)[:500]}", flush=True)
    print(f"     ({f.__name__} {time.time() - t:.1f} s)", flush=True)
