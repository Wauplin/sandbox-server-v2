"""Build data.js, agents.md and agents.html from the results and docs of this repo.  uv run --with markdown site/build.py"""
import glob, html, json, re, statistics as st
from pathlib import Path

import markdown

ROOT = Path(__file__).resolve().parent.parent
load = lambda p: json.loads((ROOT / p).read_text())

# ---- data.js
prod, up = load("bench/product/results/cpu-basic.json"), load("bench/product/results/cpu-upgrade.json")
rtt = round(prod["health_rtt_ms"]["p50"])
calls = [("Run a command", "exec_ms"), ("New sandbox, image on the host", "create_warm_ms"), ("Snapshot", "snapshot_ms"), ("Sandbox from a snapshot", "restore_ms")]
latency = [[name, rtt, max(0, round(prod[k]["p50"]) - rtt)] for name, k in calls]

runs = {r["label"]: r["samples"] for r in load("bench/isolation/results/v0.1.cpu-upgrade.json")["runs"]}
print("isolation runs:", list(runs))
NATIVE, BOX = "native", "gv-systrap-file-nested"
runs[NATIVE] = {k: v + runs["native#2"][k] for k, v in runs[NATIVE].items()}  # before and after
KINDS = [("Computing, one core (Python)", "cpu_python"), ("Computing, all cores (Python)", "cpu_python_all_cores"), ("Reading a large file", "seq_read_512M"), ("Import pandas", "import_pandas"), ("Start Python", "python_startup_x10"),
         ("pip install", "pip_install"), ("git clone", "git_clone"), ("Compile C, all cores", "c_compile_lua_jN"), ("Compile C, 2 at once", "c_compile_lua_j2"), ("git status", "git_status_x10"), ("Start a program (exec)", "sys_exec_300"), ("Copy a process (fork)", "sys_fork_500")]
slow = [[n, round(st.median(runs[BOX][k]) / st.median(runs[NATIVE][k]), 1)] for n, k in KINDS if k in runs[NATIVE] and k in runs[BOX]]
print("missing:", [k for _, k in KINDS if k not in runs[NATIVE]], "available:", list(runs[NATIVE]))
slow.sort(key=lambda r: r[1])

tasks = []
for path in sorted(glob.glob(str(ROOT / "bench/tasks/results/native/*.json"))):
    if not Path(path.replace("/native/", "/sbx/")).exists():
        print("no sandbox result:", Path(path).stem)
        continue
    n, g = json.loads(Path(path).read_text()), json.loads(Path(path.replace("/native/", "/sbx/")).read_text())
    dur = lambda r: round((r.get("solve") or {}).get("seconds", 0) + (r.get("verify") or {}).get("seconds", 0), 1)
    tasks.append([n["task"], dur(n), dur(g), n["pass"], g["pass"]])
ok = [t for t in tasks if t[3]]
ratio = sorted(t[2] / t[1] for t in ok)
harbor = load("bench/harbor/results/terminal-bench-2.json")
passed, native_ok = sum(r["reward"] == 1 for r in harbor), len(ok)
native_fail = {t[0] for t in tasks if not t[3]}
only_v2 = sorted(r["task"] for r in harbor if r["reward"] != 1 and r["task"] not in native_fail)
total, words = len(harbor), {0: "no", 1: "one", 2: "two", 3: "three", 4: "four", 5: "five"}
print(f"harbor {passed}/{total}; native {native_ok}/{len(tasks)}; fails only in v2: {only_v2}; ratio median {st.median(ratio):.2f} p90 {ratio[int(.9 * len(ratio))]:.2f}")

text = json.loads((ROOT / "site/text.json").read_text())
fill = {"PASSED": passed, "TOTAL": total, "NATIVE": native_ok, "TASKS": len(tasks), "MEDIAN": f"{st.median(ratio):.1f}", "P90": f"{ratio[int(.9 * len(ratio))]:.1f}", "ONLY": words.get(len(only_v2), str(len(only_v2))), "NAMES": ", ".join(f"<code>{t}</code>" for t in only_v2)}
text = {k: re.sub(r"\{([A-Z0-9]+)\}", lambda m: str(fill[m[1]]), v) for k, v in text.items()}
data = {
    "numbers": {"rtt": rtt, "create": f"{prod['create_warm_ms']['p50'] / 1000:.2f}", "twenty": f"{min(prod['20_at_once_ms'], up['20_at_once_ms']) / 1000:.1f} to {max(prod['20_at_once_ms'], up['20_at_once_ms']) / 1000:.1f}"},
    "proof": [[f"{passed} of {total}", "tasks pass through Harbor on v2"], [f"{native_ok} of {len(tasks)}", "pass on a plain Job: the best possible score here"], [f"{fill['MEDIAN']}×", "median duration of a task, compared with a plain Job"]],
    "text": text,
    "latency": {"type": "bars", "unit": " ms", "max": 260, "ticks": [0, 50, 100, 150, 200, 250], "stacked": ["Round trip to the Job", "Work on the Job"], "head": ["Call", "Round trip", "Work"], "label": "Median latency of calls", "rows": latency},
    "slowdown": {"type": "bars", "unit": "×", "max": 8, "ticks": [0, 2, 4, 6, 8], "ref": [1, "same as without a sandbox"], "head": ["Work", "Time, relative"], "label": "Slowdown by kind of work", "rows": slow},
    "tasks": {"type": "scatter", "min": 1, "max": 5000, "ticks": [[1, "1"], [10, "10"], [100, "100"], [1000, "1000"]], "x": "without a sandbox, seconds", "y": "in a sandbox, seconds", "label": "Task duration, native against sandbox", "rows": [[t[0], max(1, t[1]), max(1, t[2]), t[4]] for t in ok]},
}
(ROOT / "site/data.js").write_text("// Written by build.py from bench/*/results.\nconst DATA = " + json.dumps(data, ensure_ascii=False, indent=1) + ";\n")

# ---- agents.md and agents.html: every document in one file
DOCS = [("README.md", "Readme"), ("docs/AGENT_BRIEF.md", "Brief"), ("docs/ARCHITECTURE.md", "Architecture"), ("docs/SECURITY.md", "Security"), ("docs/COMPAT.md", "Compatibility"), ("docs/JOURNAL.md", "Journal"), ("docs/LEDGER.md", "Ledger")]
DOCS = [DOCS[1], DOCS[0], *DOCS[2:]]
parts = [(p, t, (ROOT / p).read_text().strip()) for p, t in DOCS]
(ROOT / "site/agents.md").write_text("\n\n---\n\n".join(f"<!-- {p} -->\n{b}" for p, _, b in parts) + "\n")
toc, body = [], []
for p, title, text_md in parts:
    slug = title.lower()
    toc.append(f'<li><a href="#{slug}">{html.escape(title)}</a> <span class="muted">{p}</span></li>')
    rendered = markdown.markdown(re.sub(r"(?m)^(?=[-*] )(?<!\n\n)", "", re.sub(r"(?m)^((?![-*|#>\s]).+)\n(?=(?:[-*] |\|))", r"\1\n\n", text_md)), extensions=["tables", "fenced_code", "sane_lists"], tab_length=2)
    body.append(f'<article class="doc" id="{slug}">{rendered}</article>')
page = (ROOT / "site/agents.template.html").read_text().replace("<!--TOC-->", "\n".join(toc)).replace("<!--BODY-->", "\n".join(body))
(ROOT / "site/agents.html").write_text(page)
