#!/usr/bin/env python3
"""Run terminal-bench 2 reference solutions + verifiers on HF Jobs, natively and in gVisor.
Needs `huggingface_hub` and the `hf` CLI.

    python bench/tasks/run.py --tb2 <checkout of laude-institute/terminal-bench-2> --prepare
    python bench/tasks/run.py --tb2 … -s native gvisor -t mailman git-multibranch
    python bench/tasks/run.py --tb2 … -s gvisor --all [-j 25] [--force]
    python bench/tasks/run.py --summary

One Job per task and setting. An existing result is kept unless --force. Results:
bench/tasks/results/<setting>/<task>.json; full logs: --logs (not committed).
"""
import argparse, base64, concurrent.futures as cf, json, os, pathlib, re, subprocess, tarfile, time, tomllib, zlib

from huggingface_hub import HfApi

HERE = pathlib.Path(__file__).resolve().parent
BUCKET, PREFIX = "hf://buckets/Wauplin/sbx2-dev", "bench-tasks"
# "gvisor" is the first build that worked (patch 0001, the Job's network). "sbx" is
# what the daemon runs: hardened, with its own network behind our gateway.
FLAGS = "--TESTONLY-unsafe-nonroot --ignore-cgroups --network=host --overlay2=root:dir=/opt/tb/overlay --allow-suid"
SBX_FLAGS = "--nested --allow-suid --nested-hide=/opt/tb --ignore-cgroups --net-raw --tx-checksum-offload --network=sandbox --network-proxy-path=/opt/tb/net.sock --overlay2=root:dir=/opt/tb/overlay --dcache=50000"
SETTINGS = {"native": ("", ""), "gvisor": (FLAGS, "gv1"), "sbx": (SBX_FLAGS, "v0.1/gvisor")}


api = HfApi()


def sh(*a, timeout=None):
    return subprocess.run(a, capture_output=True, text=True, errors="replace", timeout=timeout)


def changed(task, out):
    return any(f.stat().st_mtime > out.stat().st_mtime for f in task.rglob("*"))


def prepare(tb2, tmp):
    up = tmp / "up"
    up.mkdir(parents=True, exist_ok=True)
    env = {**os.environ, "CGO_ENABLED": "0"}
    for name, pkg in (("runtask", HERE / "runtask"), ("gwrun", HERE.parents[1] / "experiments/net/gwrun")):
        subprocess.run(["go", "build", "-ldflags", "-s -w", "-o", up / name, "."], cwd=pkg, env=env, check=True)
    for t in sorted(tb2.glob("*/task.toml")):
        out = up / "tasks" / f"{t.parent.name}.tar.gz"
        out.parent.mkdir(exist_ok=True)
        if not out.exists() or changed(t.parent, out):
            with tarfile.open(out, "w:gz") as z:
                for d in ("solution", "tests"):
                    z.add(t.parent / d, d)
    subprocess.run(["hf", "buckets", "sync", up, f"{BUCKET}/{PREFIX}", "-q"], check=True)


def run(task, setting, a):
    cfg = tomllib.load(open(a.tb2 / task / "task.toml", "rb"))
    out = a.results / setting / f"{task}.json"
    if out.exists() and not a.force:
        return json.loads(out.read_text())
    ta, tv = (cfg[k]["timeout_sec"] for k in ("agent", "verifier"))
    env = {"TB_AGENT_TIMEOUT": ta, "TB_VERIFIER_TIMEOUT": tv, "TB_MULT": a.mult, "TB_RUNSC_FLAGS": f"{a.flags or SETTINGS[setting][0]} {a.add_flags}".strip()}
    if a.extra:
        env["TB_EXTRA"] = a.extra
    if a.before_tests:
        env["TB_BEFORE_TESTS"] = f"echo {base64.b64encode(a.before_tests.read_bytes()).decode()} | base64 -d | bash"
    if a.caps:
        env["TB_CAPS"] = a.caps
    limit = int(min((ta + tv) * a.mult + 600, a.max_job))
    d = f"/dev2/{PREFIX}"
    cmd = ["hf", "jobs", "run", "-d", "--flavor", a.flavor, "--timeout", f"{limit}s", "-l", "sbx2-bench=" + task.replace(".", "-"), "-l", f"setting={setting}", "-v", f"{BUCKET}:/dev2:ro"]
    cmd += [x for k, v in env.items() for x in ("-e", f"{k}={v}")]
    cmd += [cfg["environment"]["docker_image"], "sh", "-c", f"cp {d}/runtask /runtask && chmod +x /runtask && exec /runtask {setting} {d}/tasks/{task}.tar.gz /dev2/{a.gv or SETTINGS[setting][1]}"]
    for attempt in range(4):
        p = sh(*cmd)
        m = re.search(r"\bid=([0-9a-f]{24})\b", p.stdout + p.stderr)
        if m:
            break
        time.sleep(20 * (attempt + 1))
    else:
        return {"task": task, "setting": setting, "error": "launch: " + (p.stdout + p.stderr)[-400:]}
    job, t0, log, stage = m[1], time.time(), "", ""
    while time.time() - t0 < limit + 900:
        time.sleep(6)
        try:
            stage = str(api.inspect_job(job_id=job).status.stage).split(".")[-1]
        except Exception:
            continue  # a transient Hub error
        if stage in ("COMPLETED", "ERROR", "CANCELED", "DELETED", "FAILED"):
            break
    for _ in range(6):
        try:
            log = "\n".join(str(x).rstrip("\n") for x in api.fetch_job_logs(job_id=job))
        except Exception:
            pass
        if "@@RESULT" in log:
            break
        time.sleep(5)
    logs = a.logs / setting
    logs.mkdir(parents=True, exist_ok=True)
    parts = {}
    for name, b in re.findall(r"@@LOG (\S+) (\S+)", log):
        parts[name] = parts.get(name, "") + b
    for name, b in parts.items():
        try:
            (logs / f"{task}.{name}").write_bytes(zlib.decompress(base64.b64decode(b), 31))
        except Exception as e:
            print("log", task, name, e)
    (logs / f"{task}.job.txt").write_text("\n".join(x for x in log.splitlines() if "@@LOG" not in x))
    m = re.search(r"@@RESULT (\{.*\})", log)
    r = json.loads(m[1]) if m else {"task": task, "setting": setting, "pass": False, "error": f"job {stage}, no result: " + log[-600:]}
    head = re.search(r"## env .*", log)
    r.pop("before_tests", None)
    if a.before_tests:
        r["before_tests"] = a.before_tests.name
    if setting != "native":
        r["build"] = a.gv or SETTINGS[setting][1]
    r.update(setting=setting, job=job, flavor=a.flavor, multiplier=a.mult, date=time.strftime("%Y-%m-%dT%H:%MZ", time.gmtime()), workdir=head[0].split()[2] if head else None)
    out.parent.mkdir(parents=True, exist_ok=True)
    out.write_text(json.dumps(r, indent=1) + "\n")
    return r


def line(r):
    f = [t["name"] for t in r.get("tests") or [] if t["status"] != "passed"]
    s, v = r.get("solve", {}), r.get("verify", {})
    return f"{r['task']:34} {r['setting']:8} {'PASS' if r.get('pass') else 'FAIL'} solve rc={s.get('rc')} {s.get('seconds')}s{' TIMEOUT' if s.get('timeout') else ''} verify {v.get('seconds')}s{' TIMEOUT' if v.get('timeout') else ''} {' '.join(f)[:160]} {r.get('error', '')[:300]}"


def summary(a):
    res = {s: {p.stem: json.loads(p.read_text()) for p in (a.results / s).glob("*.json")} for s in SETTINGS}
    for s, r in res.items():
        print(f"{s}: {sum(x['pass'] for x in r.values())}/{len(r)} pass")
    for s in ("gvisor", "sbx"):
        both = sorted(res["native"].keys() & res[s].keys())
        pairs = [(res["native"][n], res[s][n]) for n in both]
        print(f"\n== native and {s}: {len(both)} tasks")
        for x, y in pairs:
            if not (x["pass"] and y["pass"]):
                print(line(x)); print(line(y))
        secs = lambda r: r["solve"]["seconds"] + r["verify"]["seconds"]
        r = sorted(secs(y) / secs(x) for x, y in pairs if x["pass"] and y["pass"])
        if r:
            print(f"both pass: {len(r)}; {s}/native wall time: median {r[len(r) // 2]:.2f}, p90 {r[int(len(r) * .9)]:.2f}, max {r[-1]:.2f}")

if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    p.add_argument("--tb2", type=pathlib.Path); p.add_argument("--prepare", action="store_true"); p.add_argument("--summary", action="store_true")
    p.add_argument("-s", "--settings", nargs="+", default=["native", "gvisor"]); p.add_argument("-t", "--tasks", nargs="+", default=[]); p.add_argument("--all", action="store_true")
    p.add_argument("-j", type=int, default=25); p.add_argument("--force", action="store_true"); p.add_argument("--flavor", default="cpu-upgrade")
    p.add_argument("--mult", type=float, default=1.0); p.add_argument("--max-job", type=int, default=6 * 3600); p.add_argument("--gv", default="")
    p.add_argument("--flags", default=""); p.add_argument("--add-flags", default=""); p.add_argument("--extra", default=""); p.add_argument("--before-tests", type=pathlib.Path, help="script run before the verifier, to repair an image"); p.add_argument("--caps", default="")
    p.add_argument("--results", type=pathlib.Path, default=HERE / "results"); p.add_argument("--logs", type=pathlib.Path, default=pathlib.Path("/tmp/tbx/logs"))
    a = p.parse_args()
    if a.prepare:
        prepare(a.tb2, pathlib.Path("/tmp/tbx"))
    tasks = a.tasks or ([t.parent.name for t in sorted(a.tb2.glob("*/task.toml"))] if a.all else [])
    with cf.ThreadPoolExecutor(a.j) as ex:
        for f in cf.as_completed([ex.submit(run, t, s, a) for t in tasks for s in a.settings]):
            print(line(f.result()), flush=True)
    if a.summary:
        summary(a)
