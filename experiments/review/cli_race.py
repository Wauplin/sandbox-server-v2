"""Two `sbx create` at once, with Host faked: both save the state."""
from common import *
import tempfile, argparse
d = tempfile.mkdtemp(); os.environ["SBX_STATE_FILE"] = d + "/hosts.json"
import sbx.cli as C, itertools
n = itertools.count()
class F:
    def __init__(self): self.job_id = f"job{next(n)}"; self.url = self.token = self.namespace = "x"
    @classmethod
    def launch(cls, *a, **k): return cls()
    def create(self, *a, **k): return type("B", (), {"id": "b"})()
C.Host = F
a = argparse.Namespace(cmd="create", on=None, image=None, flavor="x", idle_timeout=1, public=True, network=None, user=None)
err = []
def go():
    try: C._run(a)
    except Exception as e: err.append(repr(e)[:80])
ts = [threading.Thread(target=go) for _ in range(20)]; sys.stdout = open(os.devnull, "w")
[t.start() for t in ts]; [t.join() for t in ts]; sys.stdout = sys.__stdout__
kept = len(C._load()) if C.STATE.exists() else 0
say("20 creates at once lose hosts of the CLI state", kept < 20, f"{kept} of 20 kept, errors {len(err)} {err[:1]}")
