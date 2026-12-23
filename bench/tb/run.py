#!/usr/bin/env python3
"""Native Terminal-Bench oracle runner on sbx — no Harbor.

Runs each task's reference ("oracle") solution directly in an sbx sandbox and
scores it exactly as Terminal-Bench / Harbor do, so results are comparable:

    create a sandbox from task.toml [environment].docker_image
    upload solution/ -> /solution ; (/solution/solve.sh) >/logs/agent/oracle.txt 2>&1
    upload tests/    -> /tests    ; (/tests/test.sh)    >/logs/verifier/test.txt 2>&1
    read /logs/verifier/reward.txt   (== "1" -> pass)

This is a standalone harness: it imports only the sbx client, never Harbor. It
is how we evaluate datasets Harbor's registry does not ship (terminal-bench 2.1,
4.0), fetched straight from their Hugging Face mirrors.

Usage:
    PYTHONPATH=client python bench/tb/run.py TASKS_DIR -o OUT.json \
        [--flavor cpu-xl] [--per-host 1] [--max-hosts 12] [-n 16] \
        [--packages 2025-10-31] [--timeout-multiplier 1] [--only id,id,...] \
        [--retries 1] [--no-internet]

TASKS_DIR holds one subdirectory per task (each with task.toml, solution/,
tests/). Point it at the `tasks/` folder of a terminal-bench HF mirror.
"""

from __future__ import annotations

import argparse
import concurrent.futures as cf
import json
import sys
import threading
import time
import tomllib
import traceback
from pathlib import Path

from sbx import Pool, SandboxError

# Canonical Terminal-Bench container paths (harbor EnvironmentPaths, linux).
SOLUTION_DIR = "/solution"
TESTS_DIR = "/tests"
AGENT_LOG = "/logs/agent/oracle.txt"
VERIFIER_LOG = "/logs/verifier/test.txt"
REWARD_TXT = "/logs/verifier/reward.txt"
REWARD_JSON = "/logs/verifier/reward.json"


def load_task(task_dir: Path) -> dict:
    cfg = tomllib.loads((task_dir / "task.toml").read_text())
    env = cfg.get("environment", {})
    image = env.get("docker_image")
    if not image:
        raise ValueError(f"{task_dir.name}: task.toml has no [environment].docker_image")
    return {
        "name": task_dir.name,
        "dir": task_dir,
        "image": image,
        "allow_internet": bool(env.get("allow_internet", True)),
        "agent_timeout": float(cfg.get("agent", {}).get("timeout_sec", 0) or 0),
        "verifier_timeout": float(cfg.get("verifier", {}).get("timeout_sec", 0) or 0),
        "memory_mb": int(env.get("memory_mb", 0) or 0),
        "cpus": env.get("cpus"),
    }


def run_one(pool: Pool, task: dict, *, packages: str | None, mult: float,
            internet: bool, retries: int) -> dict:
    name = task["name"]
    last: dict = {}
    for attempt in range(retries + 1):
        box = None
        t0 = time.monotonic()
        rec: dict = {"task": name, "image": task["image"], "attempt": attempt}
        try:
            net = {"mode": "all"} if (internet and task["allow_internet"]) else {"mode": "none"}
            box = pool.create(task["image"], network=net, packages=packages)
            rec["created_s"] = round(time.monotonic() - t0, 1)

            # Prepare the canonical directory layout.
            box.run(["/bin/bash", "-c", "mkdir -p /logs/agent /logs/verifier /solution /tests"],
                    user="root", check=False)

            # Oracle: upload solution/, chmod, run solve.sh with stdout to the agent log.
            box.files.upload(str(task["dir"] / "solution"), SOLUTION_DIR)
            solve = f"{SOLUTION_DIR}/solve.sh"
            box.run(["/bin/bash", "-c", f"chmod +x {solve} 2>/dev/null || true"], user="root", check=False)
            a_timeout = int(task["agent_timeout"] * mult) if task["agent_timeout"] else None
            r_solve = box.run(
                ["/bin/bash", "-c", f"({solve}) > {AGENT_LOG} 2>&1"],
                env={"DEBIAN_FRONTEND": "noninteractive"}, timeout=a_timeout, check=False,
            )
            rec["solve_exit"] = r_solve.exit_code
            rec["solve_reason"] = r_solve.reason
            rec["solve_s"] = round(time.monotonic() - t0 - rec["created_s"], 1)

            # Verifier: remove stale rewards, upload tests/, chmod, run test.sh.
            box.run(["/bin/bash", "-c", f"rm -f -- {REWARD_TXT} {REWARD_JSON}"], user="root", check=False)
            box.files.upload(str(task["dir"] / "tests"), TESTS_DIR)
            test = f"{TESTS_DIR}/test.sh"
            box.run(["/bin/bash", "-c", f"chmod +x {test} 2>/dev/null || true"], user="root", check=False)
            v_timeout = int(task["verifier_timeout"] * mult) if task["verifier_timeout"] else None
            r_test = box.run(
                ["/bin/bash", "-c", f"({test}) > {VERIFIER_LOG} 2>&1"],
                timeout=v_timeout, check=False,
            )
            rec["test_exit"] = r_test.exit_code
            rec["test_reason"] = r_test.reason

            # Score exactly like harbor: reward.json wins, else reward.txt.
            reward = None
            try:
                reward = float(json.loads(box.files.read_text(REWARD_JSON)).get("reward"))
            except Exception:
                try:
                    reward = float(box.files.read_text(REWARD_TXT).strip())
                except Exception:
                    reward = None
            rec["reward"] = reward
            rec["passed"] = reward == 1.0
            rec["total_s"] = round(time.monotonic() - t0, 1)
            if rec["passed"]:
                return rec
            # keep failing logs' tails for debugging
            for key, path in (("oracle_tail", AGENT_LOG), ("test_tail", VERIFIER_LOG)):
                try:
                    rec[key] = box.files.read_text(path)[-1500:]
                except Exception:
                    pass
            last = rec
        except (SandboxError, TimeoutError) as exc:
            rec["error"] = f"{type(exc).__name__}: {exc}"
            rec["total_s"] = round(time.monotonic() - t0, 1)
            last = rec
        except Exception as exc:  # noqa: BLE001
            rec["error"] = f"{type(exc).__name__}: {exc}"
            rec["trace"] = traceback.format_exc()[-1500:]
            rec["total_s"] = round(time.monotonic() - t0, 1)
            last = rec
        finally:
            if box is not None:
                try:
                    box.kill()
                except Exception:
                    pass
    return last


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("tasks_dir", type=Path, help="directory of task subdirs (HF mirror tasks/)")
    ap.add_argument("-o", "--out", type=Path, required=True)
    ap.add_argument("--flavor", default="cpu-upgrade")
    ap.add_argument("--per-host", type=int, default=4)
    ap.add_argument("--max-hosts", type=int, default=10)
    ap.add_argument("-n", "--concurrency", type=int, default=16)
    ap.add_argument("--packages", default=None, help="date (YYYY-MM-DD) or 'image' or omit")
    ap.add_argument("--timeout-multiplier", type=float, default=1.0)
    ap.add_argument("--retries", type=int, default=0)
    ap.add_argument("--no-internet", action="store_true")
    ap.add_argument("--only", default=None, help="comma-separated task ids")
    ap.add_argument("--idle-timeout", type=int, default=900)
    args = ap.parse_args()

    only = set(x.strip() for x in args.only.split(",")) if args.only else None
    dirs = sorted(d for d in args.tasks_dir.iterdir()
                  if d.is_dir() and (d / "task.toml").exists())
    if only:
        dirs = [d for d in dirs if d.name in only]
    tasks = []
    for d in dirs:
        try:
            tasks.append(load_task(d))
        except Exception as exc:  # noqa: BLE001
            print(f"skip {d.name}: {exc}", file=sys.stderr)
    print(f"{len(tasks)} tasks · flavor={args.flavor} per_host={args.per_host} "
          f"max_hosts={args.max_hosts} n={args.concurrency} packages={args.packages} "
          f"mult={args.timeout_multiplier} internet={not args.no_internet}", file=sys.stderr)

    pool = Pool(per_host=args.per_host, max_hosts=args.max_hosts, flavor=args.flavor,
                public=True, idle_timeout=args.idle_timeout)
    results: list[dict] = []
    lock = threading.Lock()
    done = 0
    try:
        with cf.ThreadPoolExecutor(max_workers=args.concurrency) as ex:
            futs = {ex.submit(run_one, pool, t, packages=args.packages,
                              mult=args.timeout_multiplier, internet=not args.no_internet,
                              retries=args.retries): t for t in tasks}
            for fut in cf.as_completed(futs):
                rec = fut.result()
                with lock:
                    results.append(rec)
                    done += 1
                    mark = "PASS" if rec.get("passed") else "fail"
                    extra = rec.get("error") or f"reward={rec.get('reward')}"
                    print(f"[{done}/{len(tasks)}] {mark} {rec['task']} "
                          f"({rec.get('total_s')}s) {extra}", file=sys.stderr)
                    args.out.write_text(json.dumps(results, indent=2))
    finally:
        pool.close()

    npass = sum(1 for r in results if r.get("passed"))
    summary = {"dataset": str(args.tasks_dir), "passed": npass, "total": len(results),
               "flavor": args.flavor, "packages": args.packages,
               "timeout_multiplier": args.timeout_multiplier,
               "internet": not args.no_internet, "results": results}
    args.out.write_text(json.dumps(summary, indent=2))
    print(f"\n{npass}/{len(results)} passed  ->  {args.out}", file=sys.stderr)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
