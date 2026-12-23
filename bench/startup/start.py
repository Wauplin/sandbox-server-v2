"""Where does the start of a host go? One line per Job. usage: start.py <image> <flavor>"""
import json, os, sys, time
sys.path.insert(0, os.path.join(os.path.dirname(__file__), "../../client"))
from sbx import Host
from sbx.api import ENDPOINT
from sbx.transport import Http, hf_token

image, flavor = sys.argv[1], sys.argv[2]
stages = []
hub = Http(ENDPOINT, {"Authorization": f"Bearer {hf_token()}"})
import threading
t0 = time.time(); found = {}
orig = Host._wait_ready
def wait(self, h, timeout):
    def poll():
        last = None
        while not found.get("done"):
            st = self.status(hub)["stage"]
            if st != last:
                stages.append((round(time.time() - t0, 1), st)); last = st
            time.sleep(0.3)
    threading.Thread(target=poll, daemon=True).start()
    orig(self, h, timeout)
Host._wait_ready = wait
with Host.launch(image, flavor=flavor, public=True, idle_timeout=60, timeout=120, start_timeout=90) as h:
    ready = time.time() - t0
    up = h.http.call("GET", "/health")["uptime_ms"] / 1000
    t = time.time(); s = h.create(); s.run("true"); first = time.time() - t
    found["done"] = True
    print(json.dumps({"image": image, "flavor": flavor, "ready_s": round(ready, 2), "server_up_before_seen_s": round(up, 2), "create_and_first_exec_s": round(first, 2), "stages": stages}))
