#!/usr/bin/env python3
"""Native terminal-bench 4.0 oracle runner on sbx — no Harbor.

tb4 differs from 2.x: tasks ship NO prebuilt image (each builds from
environment/Dockerfile) and use verifier.environment_mode="separate" — the
oracle runs in the AGENT image and writes outputs to its workdir (/app), then
the checks run in a SEPARATE image built from tests/Dockerfile that reads the
agent's /app. This runner reproduces that faithfully with only the sbx client:

  1. build the AGENT env from environment/Dockerfile in a sandbox (a small
     Dockerfile interpreter: FROM / ARG / ENV / WORKDIR / COPY / RUN),
  2. run the oracle: (/solution/solve.sh) > /logs/agent/oracle.txt 2>&1,
  3. hand the agent workdir off to a second sandbox built from tests/Dockerfile
     (download agent:/app -> upload test:/app),
  4. run (/tests/test.sh) > /logs/verifier/test.txt 2>&1 and read the reward
     from /logs/verifier/reward.json (rewardkit) or reward.txt.

COPY --from=<external image> is handled for the astral-sh/uv binary (install uv
at the requested path); other external-stage copies are not supported.
"""

from __future__ import annotations

import argparse
import concurrent.futures as cf
import json
import re
import shlex
import sys
import tempfile
import threading
import time
import tomllib
import traceback
from pathlib import Path

from sbx import Pool, SandboxError

SOLUTION_DIR = "/solution"
TESTS_DIR = "/tests"
AGENT_LOG = "/logs/agent/oracle.txt"
VERIFIER_LOG = "/logs/verifier/test.txt"
REWARD_TXT = "/logs/verifier/reward.txt"
REWARD_JSON = "/logs/verifier/reward.json"


# ---------------------------------------------------------------------------
# Minimal Dockerfile parsing
# ---------------------------------------------------------------------------
def parse_dockerfile(text: str) -> list[tuple[str, str]]:
    """Return a list of (INSTRUCTION, rest) with line-continuations joined."""
    out: list[tuple[str, str]] = []
    buf = ""
    for raw in text.splitlines():
        line = raw.rstrip("\n")
        stripped = line.strip()
        if not buf and (not stripped or stripped.startswith("#")):
            continue
        buf += line
        if buf.rstrip().endswith("\\"):
            # Docker line-continuation: drop the trailing backslash and join the
            # next line with a space (NOT a newline — a newline would leave a
            # line starting with `&&`, a shell syntax error).
            buf = buf.rstrip()[:-1] + " "
            continue
        # strip trailing inline comments only on simple lines is unsafe; keep as-is
        parts = buf.strip().split(None, 1)
        if parts:
            out.append((parts[0].upper(), parts[1] if len(parts) > 1 else ""))
        buf = ""
    return out


def subst(s: str, env: dict[str, str]) -> str:
    def repl(m):
        name = m.group(1) or m.group(2)
        return env.get(name, m.group(0))
    return re.sub(r"\$\{([A-Za-z_][A-Za-z0-9_]*)\}|\$([A-Za-z_][A-Za-z0-9_]*)", repl, s)


def parse_kv(rest: str) -> list[tuple[str, str]]:
    """Parse ENV/ARG key=value (possibly several) or 'ENV KEY VALUE' form."""
    rest = rest.strip()
    if not rest:
        return []
    first = rest.split(None, 1)[0]
    if "=" not in first:
        # 'ENV KEY VALUE' / 'ARG KEY' form
        parts = rest.split(None, 1)
        return [(parts[0], parts[1].strip().strip('"') if len(parts) == 2 else "")]
    pairs = []
    for tok in shlex.split(rest):
        if "=" in tok:
            k, v = tok.split("=", 1)
            pairs.append((k, v))
    return pairs


# ---------------------------------------------------------------------------
# Build an environment (agent or tests) from its Dockerfile
# ---------------------------------------------------------------------------
def build_env(pool: Pool, context: Path, *, packages: str | None, internet: bool,
              build_timeout: int, rec: dict, tag: str):
    df = (context / "Dockerfile").read_text()
    insns = parse_dockerfile(df)
    if not insns or insns[0][0] != "FROM":
        raise ValueError(f"{tag}: Dockerfile does not start with FROM")

    base = subst(insns[0][1].split()[0], {})  # FROM <image> [AS name]
    net = {"mode": "all"} if internet else {"mode": "none"}
    box = pool.create(base, network=net, packages=packages)
    rec[f"{tag}_base"] = base

    env: dict[str, str] = {}
    args: dict[str, str] = {}
    workdir = "/"

    def run(cmd: str, *, timeout: int, cwd: str, check=True):
        full_env = {"DEBIAN_FRONTEND": "noninteractive", **env}
        r = box.run(["/bin/bash", "-lc", cmd], cwd=cwd, env=full_env, user="root",
                    timeout=timeout, check=False)
        if r.reason in ("sandbox_died", "start_failed"):
            raise SandboxError(f"{r.reason}: {r.detail}")
        if check and r.exit_code != 0:
            out = ((r.stdout or "") + (r.stderr or ""))[-1200:]
            raise RuntimeError(f"[{tag}] RUN failed ({r.exit_code}): {cmd[:140]}\n{out}")
        return r

    for insn, rest in insns[1:]:
        rest_s = subst(rest, {**args, **env})
        if insn == "ARG":
            for k, v in parse_kv(rest):
                args[k] = v
                env.setdefault(k, v)
        elif insn == "ENV":
            for k, v in parse_kv(rest_s):
                env[k] = v
        elif insn == "WORKDIR":
            workdir = rest_s.strip().strip('"')
            if not workdir.startswith("/"):
                workdir = "/" + workdir
            run(f"mkdir -p {shlex.quote(workdir)}", timeout=60, cwd="/")
        elif insn == "COPY":
            do_copy(box, context, rest_s, workdir, run)
        elif insn == "RUN":
            if rest_s.lstrip().startswith("["):
                argv = json.loads(rest_s)
                cmd = " ".join(shlex.quote(a) for a in argv)
            else:
                cmd = rest_s
            run(cmd, timeout=build_timeout, cwd=workdir)
        elif insn in ("CMD", "ENTRYPOINT", "EXPOSE", "LABEL", "HEALTHCHECK",
                      "VOLUME", "SHELL", "STOPSIGNAL", "MAINTAINER", "ONBUILD", "USER"):
            continue  # not needed for an oracle/verifier run
        else:
            raise ValueError(f"{tag}: unsupported Dockerfile instruction {insn}")
    return box, workdir, env


def do_copy(box, context: Path, rest: str, workdir: str, run):
    toks = shlex.split(rest)
    frm = None
    chown = None
    while toks and toks[0].startswith("--"):
        flag = toks.pop(0)
        if flag.startswith("--from="):
            frm = flag.split("=", 1)[1]
        elif flag.startswith("--chown="):
            chown = flag.split("=", 1)[1]
    srcs, dst = toks[:-1], toks[-1]
    if not dst.startswith("/"):
        dst = workdir.rstrip("/") + "/" + dst

    if frm is not None:
        # external-image copy: only astral-sh/uv is supported (install uv at dst)
        if "uv" in frm.lower():
            run("pip install -q uv 2>/dev/null || pip install -q --break-system-packages uv",
                timeout=300, cwd="/")
            dst_dir = dst if dst.endswith("/") else None
            for s in srcs:
                name = Path(s).name  # uv or uvx
                if dst_dir:
                    run(f"mkdir -p {shlex.quote(dst_dir)}; cp \"$(command -v {name} || command -v uv)\" "
                        f"{shlex.quote(dst_dir.rstrip('/') + '/' + name)}", timeout=60, cwd="/")
                else:
                    run(f"cp \"$(command -v {name} || command -v uv)\" {shlex.quote(dst)}",
                        timeout=60, cwd="/")
            return
        raise ValueError(f"unsupported COPY --from={frm}")

    # local build-context copy
    dst_is_dir = dst.endswith("/") or len(srcs) > 1
    parent = dst.rstrip("/") if dst.endswith("/") else str(Path(dst).parent)
    run(f"mkdir -p {shlex.quote(parent if dst_is_dir else str(Path(dst).parent))}", timeout=60, cwd="/")
    for s in srcs:
        local = (context / s).resolve()
        if not str(local).startswith(str(context.resolve())):
            raise ValueError(f"COPY source escapes context: {s}")
        if local.is_dir():
            box.files.upload(str(local), dst.rstrip("/"))
        else:
            target = (dst.rstrip("/") + "/" + local.name) if dst_is_dir else dst
            box.files.upload(str(local), target)


# ---------------------------------------------------------------------------
# One task
# ---------------------------------------------------------------------------
def run_one(pool: Pool, task_dir: Path, *, packages: str | None, internet: bool,
            solve_timeout: int, build_timeout: int) -> dict:
    cfg = tomllib.loads((task_dir / "task.toml").read_text())
    verifier_tmo = int(cfg.get("verifier", {}).get("timeout_sec", 600) or 600)
    rec: dict = {"task": task_dir.name}
    t0 = time.monotonic()
    agent = test = None
    tmp = None
    try:
        # 1. agent env + oracle
        agent, workdir, aenv = build_env(
            pool, task_dir / "environment", packages=packages, internet=internet,
            build_timeout=build_timeout, rec=rec, tag="agent")
        rec["agent_built_s"] = round(time.monotonic() - t0, 1)
        agent.run(["/bin/bash", "-c", "mkdir -p /logs/agent /solution"], user="root", check=False)
        agent.files.upload(str(task_dir / "solution"), SOLUTION_DIR)
        agent.run(["/bin/bash", "-c", f"chmod +x {SOLUTION_DIR}/solve.sh 2>/dev/null || true"],
                  user="root", check=False)
        rs = agent.run(["/bin/bash", "-lc", f"({SOLUTION_DIR}/solve.sh) > {AGENT_LOG} 2>&1"],
                       cwd=workdir, env={"DEBIAN_FRONTEND": "noninteractive", **aenv},
                       timeout=solve_timeout, check=False)
        rec["solve_exit"], rec["solve_reason"] = rs.exit_code, rs.reason
        rec["solve_s"] = round(time.monotonic() - t0 - rec["agent_built_s"], 1)

        # 2. hand the agent workdir + oracle log off to the host, then free the
        #    agent sandbox *before* building the test env — so a task never holds
        #    two sandboxes at once (avoids pool deadlock at peak concurrency).
        tmp = Path(tempfile.mkdtemp(prefix="tb4-"))
        agent.files.download(workdir, str(tmp / "app"))
        try:
            agent.files.download(AGENT_LOG, str(tmp / "oracle.txt"))
        except Exception:
            pass
        agent.kill()
        agent = None

        # 3. test env built from tests/Dockerfile. Always undated: tests/uv.lock
        #    pins exact versions+hashes, so a dated index would only exclude
        #    lock-pinned files uploaded after the date and break `uv sync --locked`.
        tb = time.monotonic()
        test, test_workdir, tenv = build_env(
            pool, task_dir / "tests", packages=None, internet=internet,
            build_timeout=build_timeout, rec=rec, tag="test")
        rec["test_built_s"] = round(time.monotonic() - tb, 1)
        test.run(["/bin/bash", "-c", "mkdir -p /logs/verifier /tests /app"], user="root", check=False)
        # upload agent workspace into the test env's /app, and tests/ into /tests
        local_app = tmp / "app"
        if local_app.is_dir():
            test.files.upload(str(local_app), "/app")
        test.files.upload(str(task_dir / "tests"), TESTS_DIR)
        test.run(["/bin/bash", "-c", f"rm -f -- {REWARD_TXT} {REWARD_JSON}; "
                  f"chmod +x {TESTS_DIR}/test.sh 2>/dev/null || true"], user="root", check=False)
        rt = test.run(["/bin/bash", "-lc", f"({TESTS_DIR}/test.sh) > {VERIFIER_LOG} 2>&1"],
                      cwd=test_workdir, env={**tenv}, timeout=verifier_tmo * 2, check=False)
        rec["test_exit"], rec["test_reason"] = rt.exit_code, rt.reason

        reward = None
        try:
            reward = float(json.loads(test.files.read_text(REWARD_JSON)).get("reward"))
        except Exception:
            try:
                reward = float(test.files.read_text(REWARD_TXT).strip())
            except Exception:
                reward = None
        rec["reward"] = reward
        rec["passed"] = reward == 1.0
        if not rec["passed"]:
            try:
                rec["oracle_tail"] = (tmp / "oracle.txt").read_text()[-2000:]
            except Exception:
                pass
            try:
                rec["test_tail"] = test.files.read_text(VERIFIER_LOG)[-2000:]
            except Exception:
                pass
    except Exception as exc:  # noqa: BLE001
        rec["error"] = f"{type(exc).__name__}: {exc}"
        rec["trace"] = traceback.format_exc()[-1500:]
    finally:
        for b in (agent, test):
            if b is not None:
                try:
                    b.kill()
                except Exception:
                    pass
        rec["total_s"] = round(time.monotonic() - t0, 1)
    return rec


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("tasks_dir", type=Path)
    ap.add_argument("-o", "--out", type=Path, required=True)
    ap.add_argument("--flavor", default="cpu-upgrade")
    ap.add_argument("--per-host", type=int, default=1)
    ap.add_argument("--max-hosts", type=int, default=3)
    ap.add_argument("-n", "--concurrency", type=int, default=3)
    ap.add_argument("--packages", default=None,
                    help="date for the AGENT env only (tests always undated); tb4 is "
                         "faithfully reproducible undated via sha-pinned images + uv.lock")
    ap.add_argument("--solve-timeout", type=int, default=3600)
    ap.add_argument("--build-timeout", type=int, default=1800)
    ap.add_argument("--only", default=None)
    ap.add_argument("--idle-timeout", type=int, default=900)
    args = ap.parse_args()

    only = set(x.strip() for x in args.only.split(",")) if args.only else None
    dirs = sorted(d for d in args.tasks_dir.iterdir()
                  if d.is_dir() and (d / "task.toml").exists()
                  and (only is None or d.name in only))
    print(f"{len(dirs)} task(s) · flavor={args.flavor} n={args.concurrency} "
          f"packages={args.packages}", file=sys.stderr)

    # per_host=2 lets the agent+test sandbox of a task share a host; we still
    # size max_hosts for concurrency*2 sandboxes at peak.
    pool = Pool(per_host=args.per_host, max_hosts=args.max_hosts, flavor=args.flavor,
                public=True, idle_timeout=args.idle_timeout)
    results: list[dict] = []
    lock = threading.Lock()
    try:
        with cf.ThreadPoolExecutor(max_workers=args.concurrency) as ex:
            futs = {ex.submit(run_one, pool, d, packages=args.packages,
                              internet=True, solve_timeout=args.solve_timeout,
                              build_timeout=args.build_timeout): d for d in dirs}
            for fut in cf.as_completed(futs):
                rec = fut.result()
                with lock:
                    results.append(rec)
                    mark = "PASS" if rec.get("passed") else "fail"
                    print(f"[{len(results)}/{len(dirs)}] {mark} {rec['task']} "
                          f"({rec.get('total_s')}s) {rec.get('error') or 'reward='+str(rec.get('reward'))}",
                          file=sys.stderr)
                    args.out.write_text(json.dumps(results, indent=2))
    finally:
        pool.close()
    npass = sum(1 for r in results if r.get("passed"))
    args.out.write_text(json.dumps({"passed": npass, "total": len(results),
                                    "results": results}, indent=2))
    print(f"\n{npass}/{len(results)} passed -> {args.out}", file=sys.stderr)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
