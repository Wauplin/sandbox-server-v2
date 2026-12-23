"""Harbor job directory -> one row per task. usage: summary.py <harbor job dir> > results/<name>.json"""
import datetime as dt, glob, json, sys

rows = []
for path in sorted(glob.glob(sys.argv[1] + "/*/result.json")):
    r = json.load(open(path))
    sec = lambda k: (lambda p: round((dt.datetime.fromisoformat(p["finished_at"]) - dt.datetime.fromisoformat(p["started_at"])).total_seconds(), 1) if p.get("finished_at") and p.get("started_at") else None)(r.get(k) or {})
    e = r.get("exception_info") or {}
    rows.append({"task": r["task_name"], "reward": ((r.get("verifier_result") or {}).get("rewards") or {}).get("reward"),
                 "setup_s": sec("environment_setup"), "agent_s": sec("agent_execution"), "verifier_s": sec("verifier"),
                 "error": e.get("exception_type"), "message": (e.get("exception_message") or "")[:200]})
print(json.dumps(rows, indent=1))
