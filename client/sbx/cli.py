"""sbx: sandboxes on Hugging Face Jobs from the terminal."""

from __future__ import annotations

import argparse
import fcntl
import json
import os
import shlex
import sys
from pathlib import Path

from .api import Host, Sandbox, SandboxError


STATE = Path(os.environ.get("SBX_STATE_FILE", "~/.cache/sbx/hosts.json")).expanduser()


def _load() -> dict:
    return json.loads(STATE.read_text()) if STATE.exists() else {}


def _save(state: dict) -> None:
    STATE.parent.mkdir(parents=True, exist_ok=True)
    tmp = STATE.with_suffix(".tmp")
    tmp.touch(mode=0o600)  # it holds tokens
    tmp.write_text(json.dumps(state))
    tmp.replace(STATE)


def _update(change) -> None:
    """Change the saved hosts; safe when several `sbx` run at once."""
    STATE.parent.mkdir(parents=True, exist_ok=True)
    with open(STATE.with_suffix(".lock"), "w") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        state = _load()
        change(state)
        _save(state)


def _host(job_id: str) -> Host:
    saved = _load().get(job_id)
    if saved is None:
        raise SandboxError(f"Unknown host {job_id}: see `sbx ls`.")
    host = Host(saved["url"], saved["token"], job_id=job_id, namespace=saved["namespace"])
    if not saved["public"]:
        from .transport import hf_token

        host.http._headers["Authorization"] = f"Bearer {hf_token()}"
    return host


def _sandbox(ref: str) -> Sandbox:
    """`<job>/<sandbox>`, or `<job>` when it has one sandbox."""
    job_id, _, box = ref.partition("/")
    host = _host(job_id)
    if not box:
        boxes = host.list()
        if len(boxes) != 1:
            raise SandboxError(f"{job_id} has {len(boxes)} sandboxes: use {job_id}/<sandbox>.")
        box = boxes[0]["id"]
    return Sandbox(host, {"id": box})


def main() -> None:
    p = argparse.ArgumentParser(prog="sbx", description=__doc__)
    sub = p.add_subparsers(dest="cmd", required=True)
    c = sub.add_parser("create", help="start a sandbox in its own Job, or on a running host")
    c.add_argument("image", nargs="?", default=None)
    c.add_argument("--on", metavar="JOB", help="create it on this host")
    c.add_argument("--flavor", default="cpu-basic")
    c.add_argument("--network", help='"all", "none" or a comma-separated allowlist')
    c.add_argument("--packages", metavar="DATE", help='apt, PyPI and CRAN as of a date, or "image": when it was built')
    c.add_argument("--user")
    c.add_argument("--idle-timeout", type=int, default=600)
    c.add_argument("--public", action="store_true", help="skip the Hugging Face login of the Jobs proxy")
    sub.add_parser("ls", help="list hosts and sandboxes")
    e = sub.add_parser("exec", help="run a command")
    e.add_argument("--user", "-u")
    e.add_argument("--cwd", "-w")
    e.add_argument("--timeout", type=float)
    e.add_argument("sandbox")
    e.add_argument("command", nargs=argparse.REMAINDER)
    cp = sub.add_parser("cp", help="copy a file or directory; the remote side is <sandbox>:<path>")
    cp.add_argument("src")
    cp.add_argument("dst")
    n = sub.add_parser("network", help="change the network policy of a running sandbox")
    n.add_argument("sandbox")
    n.add_argument("policy")
    f = sub.add_parser("fork", help="copy a running sandbox: files, memory and services")
    f.add_argument("sandbox")
    f.add_argument("-n", type=int, default=1)
    k = sub.add_parser("kill", help="delete a sandbox, or a host and all its sandboxes")
    k.add_argument("ref")
    a = p.parse_args()
    try:
        sys.exit(_run(a) or 0)
    except SandboxError as exc:
        sys.exit(f"Error: {exc}")
    except BrokenPipeError:  # `sbx exec … | head`
        os.dup2(os.open(os.devnull, os.O_WRONLY), sys.stdout.fileno())
        sys.exit(141)


def policy(text: str | None):
    if text is None:
        return None
    return {"mode": text} if text in ("all", "none") else {"mode": "allow", "allow": text.split(",")}


def _run(a) -> int | None:
    if a.cmd == "create":
        if a.on:
            host = _host(a.on)
            box = host.create(a.image, network=policy(a.network), user=a.user, packages=a.packages)
        else:
            host = Host.launch(
                a.image or "python:3.12", flavor=a.flavor, idle_timeout=a.idle_timeout, public=a.public
            )
            saved = {"url": host.url, "token": host.token, "namespace": host.namespace, "public": a.public}
            _update(lambda state: state.update({host.job_id: saved}))
            box = host.create(network=policy(a.network), user=a.user, packages=a.packages)
        print(f"{host.job_id}/{box.id}")
    elif a.cmd == "ls":
        for job_id in _load():
            host = _host(job_id)
            try:
                for box in host.list():
                    print(f"{job_id}/{box['id']}\t{box['state']}\t{box['image']}")
            except SandboxError as exc:
                if host.ended():
                    _update(lambda state: state.pop(job_id, None))
                else:
                    print(f"{job_id}\tunreachable\t{exc}", file=sys.stderr)
    elif a.cmd == "exec":
        argv = a.command[1:] if a.command[:1] == ["--"] else a.command
        cmd = argv[0] if len(argv) == 1 else shlex.join(argv)
        out, err = sys.stdout, sys.stderr
        result = _sandbox(a.sandbox).run(
            cmd, user=a.user, cwd=a.cwd, timeout=a.timeout, check=False,
            on_stdout=lambda t: (out.write(t), out.flush()), on_stderr=lambda t: (err.write(t), err.flush()),
        )  # fmt: skip
        if result.reason != "exited":
            print(f"{result.reason}: {result.detail}", file=err)
        return result.exit_code if result.exit_code >= 0 else 1
    elif a.cmd == "cp":
        if ":" in a.src:
            ref, _, path = a.src.partition(":")
            _sandbox(ref).files.download(path, a.dst)
        else:
            ref, _, path = a.dst.partition(":")
            _sandbox(ref).files.upload(a.src, path)
    elif a.cmd == "network":
        _sandbox(a.sandbox).set_network(policy(a.policy))
    elif a.cmd == "fork":
        box = _sandbox(a.sandbox)
        for copy in box.fork(a.n):
            print(f"{box.host.job_id}/{copy.id}")
    elif a.cmd == "kill":
        if "/" in a.ref:
            _sandbox(a.ref).kill()
        else:
            _host(a.ref).close()
            _update(lambda state: state.pop(a.ref, None))


if __name__ == "__main__":
    main()
