"""What the Jobs of this project cost: those that mount one of its buckets.  usage: jobcost.py <since, ISO time>"""
import collections, json, os, re, sys
from concurrent.futures import ThreadPoolExecutor
sys.path.insert(0, os.path.join(os.path.dirname(__file__), "../client"))
from sbx.api import ENDPOINT, Http, hf_token

hub = Http(ENDPOINT, {"Authorization": f"Bearer {hf_token()}"})
user = hub.call("GET", "/api/whoami-v2")["name"]
PER_HOUR = {"cpu-basic": 0.01, "cpu-upgrade": 0.03, "cpu-performance": 1.90, "cpu-xl": 1.0, "t4-small": 0.40, "t4-medium": 0.60, "a10g-small": 1.0}  # hf jobs hardware, December 2026
jobs, path = [], f"/api/jobs/{user}"
while path:
    r = hub.open("GET", path)
    page, link = json.loads(r.read()), r.headers.get("Link") or ""
    hub.done(r)
    jobs += page
    path = (m := re.search(r"<https://[^/]+(/[^>]+)>; rel=\"next\"", link)) and page[-1]["createdAt"] >= sys.argv[1] and m[1]
mine = [j for j in jobs if j["createdAt"] >= sys.argv[1] and any("/sbx" in v.get("source", "") for v in j.get("volumes") or [])]
with ThreadPoolExecutor(16) as threads:
    full = list(threads.map(lambda j: hub.call("GET", f"/api/jobs/{user}/{j['id']}"), mine))
if "-v" in sys.argv:
    print(full[0].get("durations"), full[-1].get("durations"))
count, hours = collections.Counter(), collections.Counter()
for j in full:
    d = j.get("durations") or {}
    count[j["flavor"]] += 1
    hours[j["flavor"]] += (d.get("runningSecs") or 0) / 3600
for f in count:
    print(f"{f}: {count[f]} Jobs, {hours[f]:.1f} h, ${hours[f] * PER_HOUR[f]:.2f}")
print(f"total: {len(full)} Jobs, {sum(hours.values()):.1f} h, ${sum(hours[f] * PER_HOUR[f] for f in hours):.2f}")
