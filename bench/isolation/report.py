#!/usr/bin/env python3
"""report.py save <job log> <out.json>   keep the RESULT/HOST/WALL lines of a Job log
report.py show <out.json> [base label]   table: base median in ms, then median ratio and half-range of each run"""
import json, re, statistics as st, sys

def save(log, out):
    r = {"runs": [], "walls": []}; seen = {}
    for l in open(log, errors="replace"):
        if l.startswith("HOST "): r["host"] = l[5:].strip()
        elif l.startswith("WALL "): r["walls"].append(l[5:].strip())
        elif l.startswith("RESULT "):
            j = json.loads(l[7:]); n = seen[j["label"]] = seen.get(j["label"], 0) + 1
            if n > 1: j["label"] += f"#{n}"
            r["runs"].append(j)
    open(out, "w").write(re.sub(r"(\d),\s+(?=-?\d)", r"\1,", json.dumps(r, indent=1)).replace("[\n     ", "[").replace("\n    ]", "]") + "\n")

def show(f, base="native"):
    d = json.load(open(f)); r = {x["label"]: x["samples"] for x in d["runs"]}; b = r.get(base) or d["runs"][0]["samples"]
    print("| test | base ms |", " | ".join(r), "|"); print("|---" * (len(r) + 2) + "|")
    for k, v in b.items():
        m = st.median(v); c = []
        for s in r.values():
            s = s.get(k); c.append(f"{st.median(s) / m:.2f}x ±{100 * (max(s) - min(s)) / 2 / st.median(s):.0f}%" if s else "-")
        print(f"| {k} | {m * 1e3:.1f} |", " | ".join(c), "|")
    for w in d["walls"]: print("wall:", w[:60])
    for x in d["runs"]:
        if x["errors"]: print("errors:", x["label"], x["errors"])

{"save": save, "show": show}[sys.argv[1]](*sys.argv[2:])
