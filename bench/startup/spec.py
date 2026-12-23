"""Which part of a Job spec slows its start? Created -> RUNNING and -> first line, per variant, all at once."""
import os, sys, time, json
from concurrent.futures import ThreadPoolExecutor
sys.path.insert(0, os.path.join(os.path.dirname(__file__), "../../client"))
from sbx.api import ENDPOINT
from sbx.transport import Http, hf_token

vol = [{"type": "bucket", "source": "Wauplin/sbx2-dev", "mountPath": "/d", "readOnly": True}]
exp, pub = {"ports": [49983], "portsPublic": []}, {"ports": [49983], "portsPublic": [49983]}
sec = {"SBX_TOKEN": "x"}
V = {"plain": {}, "secret": {"secrets": sec}, "volume": {"volumes": vol}, "expose": {"expose": exp}, "expose_public": {"expose": pub}, "volume+expose": {"volumes": vol, "expose": exp}}
hub = Http(ENDPOINT, {"Authorization": f"Bearer {hf_token()}"})

def one(kv):
    name, extra = kv
    t = time.time()
    job = hub.call("POST", "/api/jobs/me", body={"dockerImage": "python:3.12", "command": ["sleep", "20"], "arguments": [], "environment": {}, "flavor": "cpu-basic", "timeoutSeconds": 60, **extra})
    path = f"/api/jobs/{job['owner']['name']}/{job['id']}"
    while time.time() - t < 45:
        if hub.call("GET", path)["status"]["stage"] == "RUNNING": break
        time.sleep(0.2)
    d = time.time() - t
    hub.call("POST", path + "/cancel")
    return name, round(d, 1)

res = {}
for _ in range(3):
    with ThreadPoolExecutor(6) as ex:
        for n, d in ex.map(one, V.items()): res.setdefault(n, []).append(d)
print(json.dumps(res, indent=1))
