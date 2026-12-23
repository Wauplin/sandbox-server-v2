from __future__ import annotations

import http.client
import json
import os
import secrets as _secrets
import tarfile
import tempfile
import time
import warnings
from concurrent.futures import ThreadPoolExecutor
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Callable

from .transport import Http, SandboxError, hf_token


ENDPOINT = os.environ.get("HF_ENDPOINT", "https://huggingface.co")
PORT = 49983
CHUNK = 16 * 1024 * 1024
MAX_OUTPUT = 64 * 1024 * 1024  # characters of stdout, and of stderr, that a result keeps
MAX_FILE = 16 * 1024**3  # a sandbox can show a file of any size: 1 TB of zeros costs it nothing
# Where the server binaries live: a bucket, mounted read-only in the Job.
DIST = os.environ.get("SBX_DIST", "Wauplin/sandbox-server-v2/v0.4")

# The binaries are copied out of the mount: a sandbox must not depend on it.
_BOOT = """set -e
mkdir -p /.sbx/bin /.sbx-guest; cp -r {root}/. /.sbx/bin/; mv /.sbx/bin/guest /.sbx-guest/guest
chmod -R 755 /.sbx/bin /.sbx-guest; chmod 700 /.sbx
exec /.sbx/bin/sbxd"""

_OVER = ("COMPLETED", "ERROR", "CANCELED", "DELETED")
_PING, _STDOUT, _STDERR, _EXIT = 0, 1, 2, 3


class CommandError(SandboxError):
    def __init__(self, result: "ExecResult"):
        super().__init__(f"Command failed ({result.reason}, exit code {result.exit_code}): {result.stderr[-2000:]}")
        self.result = result


@dataclass
class ExecResult:
    exit_code: int
    stdout: str
    stderr: str
    reason: str = "exited"  # exited, timeout, killed, out_of_memory, sandbox_died, start_failed
    detail: str = ""
    truncated: bool = False  # past `max_output`; callbacks got it all

    @property
    def ok(self) -> bool:
        return self.exit_code == 0 and self.reason == "exited"


@dataclass
class Snapshot:
    id: str
    host: "Host" = field(repr=False)
    size_kb: int = 0

    def create(self, **kwargs) -> "Sandbox":
        return self.host.create(snapshot=self.id, **kwargs)

    def delete(self) -> None:
        """Free its disk space. Sandboxes made from it go on."""
        self.host.http.call("DELETE", f"/v2/snapshots/{self.id}")


class Host:
    """One Job running sbxd. It hosts one sandbox (dedicated) or many (pooled)."""

    def __init__(self, url: str, token: str, *, job_id: str | None = None, namespace: str | None = None, headers=None):
        self.url, self.token, self.job_id, self.namespace = url, token, job_id, namespace
        self.http = Http(url, {"X-Sandbox-Token": token, **(headers or {})})
        self.http.explain = self.ended
        self.timings: dict[str, float] = {}

    @classmethod
    def launch(
        cls,
        image: str = "python:3.12",
        *,
        flavor: str = "cpu-basic",
        env: dict[str, str] | None = None,
        secrets: dict[str, str] | None = None,
        volumes: list[dict[str, Any]] | None = None,
        namespace: str = "me",
        idle_timeout: int | None = 600,
        timeout: int = 24 * 3600,
        capacity: int = 64,
        name: str | None = None,
        public: bool = False,
        server_env: dict[str, str] | None = None,
        start_timeout: float = 600,
    ) -> "Host":
        """Start a Job and wait until its server answers.

        `public` skips the Hugging Face login of the Jobs proxy: the sandbox token alone then protects the server.
        """
        token, hf = _secrets.token_hex(32), hf_token()
        dist = DIST.split("/")
        mount = "/.sbx-dist"
        root = "/".join([mount, *dist[2:]])
        spec: dict[str, Any] = {
            "dockerImage": image,
            "command": ["/bin/sh", "-c", _BOOT.format(root=root)],
            "arguments": [],
            "flavor": flavor,
            "timeoutSeconds": timeout,
            "environment": {
                **(env or {}),
                "SBX_PORT": str(PORT),
                "SBX_IMAGE": image,
                "SBX_CAPACITY": str(capacity),
                "SBX_IDLE_TIMEOUT": str(idle_timeout or 0),
                "SBX_VOLUMES": ",".join(v["mountPath"] for v in volumes or []),
                **(server_env or {}),
            },
            "secrets": {**(secrets or {}), "SBX_TOKEN": token},
            "volumes": [
                *(volumes or []),
                {"type": "bucket", "source": "/".join(dist[:2]), "mountPath": mount, "readOnly": True},
            ],
            "labels": {"sbx": "2", "name": name or "sbx"},
            "expose": _expose(public),
        }
        t0 = time.monotonic()
        hub = Http(ENDPOINT, {"Authorization": f"Bearer {hf}"})
        job = hub.call("POST", f"/api/jobs/{namespace}", body=spec)
        owner = job["owner"]["name"]
        host = cls(
            f"https://{job['id']}--{PORT}.hf.jobs",
            token,
            job_id=job["id"],
            namespace=owner,
            headers=None if public else {"Authorization": f"Bearer {hf}"},
        )
        host.timings["submitted"] = time.monotonic() - t0
        try:
            host._wait_ready(hub, start_timeout)
        except BaseException:
            host.close()
            raise
        host.timings["ready"] = time.monotonic() - t0
        return host

    def _wait_ready(self, hub: Http, timeout: float) -> None:
        deadline, next_status = time.monotonic() + timeout, time.monotonic() + 2
        last = ""
        while time.monotonic() < deadline:
            try:
                response = self.http.open("GET", "/health", retry=False)
                body = response.read()
                self.http.done(response)
                if response.status == 200 and b'"version"' in body:
                    return
                last = f"HTTP {response.status}: {body[:200].decode(errors='replace')}"
            except SandboxError as exc:
                last = str(exc)
            if time.monotonic() > next_status:
                next_status = time.monotonic() + 2
                status = self.status(hub)
                if status["stage"] in _OVER:
                    raise SandboxError(f"Job {self.job_id} ended before its server was ready: {status}")
            time.sleep(0.1)
        raise SandboxError(f"Job {self.job_id} was not ready after {timeout:.0f}s ({last})")

    def status(self, hub: Http | None = None) -> dict[str, Any]:
        hub = hub or Http(ENDPOINT, {"Authorization": f"Bearer {hf_token()}"})
        return hub.call("GET", f"/api/jobs/{self.namespace}/{self.job_id}")["status"]

    def create(
        self,
        image: str | None = None,
        *,
        env: dict[str, str] | None = None,
        user: str | None = None,
        workdir: str | None = None,
        network: Any = None,
        memory_mb: int | None = None,
        cpus: float | None = None,
        disk_mb: int | None = None,
        gpu: bool | None = None,
        name: str | None = None,
        snapshot: str | None = None,
        volumes: bool | None = None,
        packages: str | None = None,
    ) -> "Sandbox":
        """`image` None: the image of the Job. `volumes` False hides the volumes of the Job from this sandbox.

        `packages`: serve apt, PyPI and CRAN as they were at a date ("2025-10-31"), or when the image was
        built ("image"), so that old images keep working.
        """
        body = {
            "image": image, "env": env, "user": user, "workdir": workdir, "network": network,
            "memory_mb": memory_mb, "cpus": cpus, "disk_mb": disk_mb, "gpu": gpu, "name": name, "snapshot": snapshot,
            "volumes": volumes, "packages": packages,
            "key": _secrets.token_hex(16),  # makes the request safe to repeat
        }  # fmt: skip
        info = self.http.call("POST", "/v2/sandboxes", body={k: v for k, v in body.items() if v is not None}, retry=True)
        while "creation" in info:  # a large image is being pulled
            info = self.http.call("GET", f"/v2/creations/{info['creation']}")
        return Sandbox(self, info)

    def list(self) -> list[dict[str, Any]]:
        return self.http.call("GET", "/v2/sandboxes")

    def ended(self) -> str | None:
        """Why the Job is over, or None while it is not, or when nobody can say."""
        if not self.job_id:
            return None
        try:
            status = self.status()
        except SandboxError as exc:
            return "the Job does not exist" if exc.status == 404 else None
        return f"Job {self.job_id} is over: {status}" if status["stage"] in _OVER else None

    def close(self) -> None:
        """Cancel the Job."""
        if self.job_id:
            hub = Http(ENDPOINT, {"Authorization": f"Bearer {hf_token()}"})
            hub.call("POST", f"/api/jobs/{self.namespace}/{self.job_id}/cancel", retry=True)

    def __enter__(self):
        return self

    def __exit__(self, *_):
        self.close()


class Process:
    def __init__(self, sandbox: "Sandbox", id: str):
        self.sandbox, self.id = sandbox, id
        self._path = f"{sandbox._path}/processes/{id}"

    def info(self) -> dict[str, Any]:
        return self.sandbox._http.call("GET", self._path)

    def kill(self, signal: str = "KILL") -> None:
        """Signal the process and its descendants, found by parent, process group and session."""
        self.sandbox._http.call("POST", f"{self._path}/kill", params={"signal": signal}, retry=True)

    def write_stdin(self, data: str | bytes, close: bool = False) -> None:
        data = data.encode() if isinstance(data, str) else data
        self.sandbox._http.call("POST", f"{self._path}/stdin", params={"close": "true" if close else None}, body=data)

    def wait(self, on_stdout=None, on_stderr=None, max_output: int = MAX_OUTPUT) -> ExecResult:
        return self.sandbox._collect(self.id, None, on_stdout, on_stderr, max_output)


class Sandbox:
    def __init__(self, host: Host, info: dict[str, Any], *, owns_host: bool = False):
        self.host, self.info, self.id = host, info, info["id"]
        self._http, self._path, self._owns_host = host.http, f"/v2/sandboxes/{info['id']}", owns_host
        self.files = Files(self)

    @classmethod
    def create(cls, image: str = "python:3.12", *, network=None, user=None, workdir=None, packages=None, **host_options) -> "Sandbox":
        """A dedicated sandbox: its own Job, any flavor, running `image`."""
        host = Host.launch(image, capacity=8, **host_options)
        try:
            sandbox = host.create(network=network, user=user, workdir=workdir, packages=packages)
        except BaseException:
            host.close()
            raise
        sandbox._owns_host = True
        return sandbox

    def run(
        self,
        cmd: str | list[str],
        *,
        user: str | None = None,
        env: dict[str, str] | None = None,
        cwd: str | None = None,
        timeout: float | None = None,
        stdin: str | None = None,
        check: bool = True,
        on_stdout: Callable[[str], None] | None = None,
        on_stderr: Callable[[str], None] | None = None,
        max_output: int = MAX_OUTPUT,
    ) -> ExecResult:
        """Run a command to its end. A lost connection resumes where it stopped: no output is lost or repeated.

        When a callback raises, or on Ctrl-C, the command is killed.
        """
        # The id makes the request safe to repeat.
        body = self._exec_body(cmd, id=_secrets.token_hex(16), user=user, env=env, cwd=cwd, timeout=timeout, stdin=stdin)
        response = self._http.open("POST", f"{self._path}/exec", body=body, retry=True)
        if response.status >= 400:
            data = response.read()
            self._http.done(response)
            raise self._http.error(response.status, data)
        pid = response.headers["X-Process-Id"]
        try:
            result = self._collect(pid, response, on_stdout, on_stderr, max_output)
        except SandboxError:
            raise
        except BaseException:
            try:
                Process(self, pid).kill()
            except SandboxError:
                pass
            raise
        if check and not result.ok:
            raise CommandError(result)
        return result

    def start(self, cmd: str | list[str], *, open_stdin: bool = False, tag: str | None = None, **kwargs) -> Process:
        """Run a command in the background."""
        body = {**self._exec_body(cmd, **kwargs), "background": True, "open_stdin": open_stdin, "tag": tag or ""}
        body["id"] = _secrets.token_hex(16)
        return Process(self, self._http.call("POST", f"{self._path}/exec", body=body, retry=True)["id"])

    def service(self, cmd: str | list[str], **kwargs) -> dict[str, Any]:
        """Start a server that keeps running in snapshots and forks. Returns its pid and log file."""
        return self._http.call("POST", f"{self._path}/services", body=self._exec_body(cmd, **kwargs))

    @staticmethod
    def _exec_body(cmd, **kwargs) -> dict[str, Any]:
        return {"cmd": cmd, **{k: v for k, v in kwargs.items() if v is not None}}

    def _collect(self, pid: str, response, on_stdout, on_stderr, max_output: int = MAX_OUTPUT) -> ExecResult:
        import codecs

        decoders = {kind: codecs.getincrementaldecoder("utf-8")("replace") for kind in (_STDOUT, _STDERR)}
        parts: dict[int, list[str]] = {_STDOUT: [], _STDERR: []}
        room = {_STDOUT: max_output, _STDERR: max_output}
        callbacks = {_STDOUT: on_stdout, _STDERR: on_stderr}
        for kind, data in self._frames(pid, response):
            if kind == _EXIT:
                info = json.loads(data)
                out, err = ("".join(parts[k]) for k in (_STDOUT, _STDERR))
                truncated = min(room.values()) < 0
                return ExecResult(info["code"], out, err, info["reason"], info.get("detail", ""), truncated)
            text = decoders[kind].decode(data)
            if text and room[kind] >= 0:
                parts[kind].append(text[: room[kind]])
                room[kind] -= len(text)
                if room[kind] < 0:
                    parts[kind].append(f"\n[sbx: only the first {max_output} characters are kept]\n")
            if callbacks[kind] and text:
                callbacks[kind](text)
        raise AssertionError("unreachable")

    def _frames(self, pid: str, response):
        """The output of a process, up to its exit frame. A lost connection resumes where it stopped."""
        offset, failures = 0, 0
        try:
            while True:
                try:
                    if response is None:
                        path = f"{self._path}/processes/{pid}/output"
                        response = self._http.open("GET", path, params={"offset": offset})
                        if response.status >= 400:
                            raise self._http.error(response.status, response.read())
                    head = _exactly(response, 5)
                    kind, data = head[0], _exactly(response, int.from_bytes(head[1:], "big"))
                    failures = 0
                except SandboxError as exc:
                    if exc.status in (400, 401):
                        raise
                    raise SandboxError(f"Lost process {pid}: {exc}", exc.status) from exc
                except (OSError, EOFError, http.client.HTTPException) as exc:
                    if response is not None:
                        response.sbx_conn.close()
                    response, failures = None, failures + 1
                    if failures > 8 or self.host.ended():
                        raise SandboxError(f"Lost the connection to process {pid}: {exc!r}. {self._why()}") from exc
                    time.sleep(min(0.1 * 2**failures, 10))
                    continue
                if kind == _PING:  # not in the log
                    continue
                offset += 5 + len(data)
                if kind == _EXIT:
                    try:
                        response.read()
                        self._http.done(response)
                        response = None
                    except (OSError, http.client.HTTPException):
                        pass  # the result is complete
                yield kind, data
        finally:
            if response is not None:
                response.sbx_conn.close()

    def _why(self) -> str:
        """What the platform says about the Job, for errors where the server is gone."""
        try:
            return f"Job {self.host.job_id}: {self.host.status()}" if self.host.job_id else ""
        except SandboxError as exc:
            return str(exc)

    def snapshot(self) -> Snapshot:
        """Freeze files, memory and services. The sandbox goes on.

        Commands of `run` and `start` are not part of it: use `service` for what must survive.
        """
        info = self._http.call("POST", f"{self._path}/snapshot")
        return Snapshot(info["id"], self.host, info["size_kb"])

    def fork(self, count: int = 1) -> list["Sandbox"]:
        snapshot = self.snapshot()
        try:
            with ThreadPoolExecutor(min(count, 16)) as pool:
                return list(pool.map(lambda _: snapshot.create(), range(count)))
        finally:
            snapshot.delete()

    def set_network(self, policy: Any) -> None:
        self._http.call("PUT", f"{self._path}/network", body=policy, retry=True)

    def port_url(self, port: int, path: str = "/") -> str:
        """URL of an HTTP server in the sandbox. Requests need `port_headers`."""
        return f"{self.host.url}{self._path}/ports/{port}{path}"

    @property
    def port_headers(self) -> dict[str, str]:
        return {**self._http._headers, "X-Sandbox-Token": self.info.get("token") or self.host.token}

    def refresh(self) -> dict[str, Any]:
        self.info = {**self.info, **self._http.call("GET", self._path)}
        return self.info

    def processes(self) -> list[dict[str, Any]]:
        return self._http.call("GET", f"{self._path}/processes")

    def kill(self) -> None:
        if self._owns_host:
            self.host.close()
        else:
            self._http.call("DELETE", self._path, retry=True)

    def __enter__(self):
        return self

    def __exit__(self, *_):
        self.kill()


def _exactly(response, n: int) -> bytes:
    data = b""
    while len(data) < n:
        chunk = response.read(n - len(data))
        if not chunk:
            raise EOFError("stream ended early")
        data += chunk
    return data


class Files:
    """File access with the rights of the sandbox's user (root by default)."""

    def __init__(self, sandbox: Sandbox):
        self._s = sandbox

    def _call(self, method: str, op: str, path: str, *, body=None, retry=True, limit=64 << 20, into=None, **params):
        return self._s._http.call(
            method, f"{self._s._path}/files/{op}", params={"path": path, **params}, body=body, retry=retry,
            limit=limit, into=into,
        )  # fmt: skip

    def read(self, path: str, user: str | None = None, *, max_bytes: int = 1 << 30) -> bytes:
        return self._call("GET", "read", path, user=user, limit=max_bytes)

    def read_text(self, path: str) -> str:
        return self.read(path).decode()

    def write(self, path: str, data: str | bytes, *, mode: str | None = None, user: str | None = None) -> None:
        self._call("PUT", "write", path, body=data.encode() if isinstance(data, str) else data, mode=mode, user=user)

    def stat(self, path: str) -> dict[str, Any]:
        return self._call("GET", "stat", path)

    def exists(self, path: str) -> bool:
        try:
            self.stat(path)
            return True
        except SandboxError as exc:
            if exc.status == 404:
                return False
            raise

    def list(self, path: str) -> list[dict[str, Any]]:
        return self._call("GET", "list", path)

    def mkdir(self, path: str) -> None:
        self._call("POST", "mkdir", path)

    def delete(self, path: str) -> None:
        self._call("POST", "delete", path, retry=False)

    def upload(self, local: str | Path, path: str, *, mode: str | None = None) -> None:
        """Upload a file (in parallel chunks when large) or a directory."""
        local = Path(local)
        if local.is_dir():
            with tempfile.SpooledTemporaryFile(64 << 20) as tmp:
                with tarfile.open(fileobj=tmp, mode="w") as tar:
                    tar.add(local, arcname=".")
                tmp.seek(0)
                self._call("PUT", "untar", path, body=tmp.read())
            return
        size = local.stat().st_size
        mode = mode or f"{local.stat().st_mode & 0o777:o}"
        if size <= CHUNK:
            self.write(path, local.read_bytes(), mode=mode)
            return
        self._call("PUT", "write", path, body=b"", mode=mode)

        def send(offset: int) -> None:
            with local.open("rb") as f:
                f.seek(offset)
                self._call("PUT", "write", path, body=f.read(CHUNK), offset=offset, truncate="false")

        with ThreadPoolExecutor(8) as pool:
            list(pool.map(send, range(0, size, CHUNK)))

    def download(self, path: str, local: str | Path, *, max_bytes: int = MAX_FILE) -> None:
        """Download a file (in parallel chunks when large) or a directory.

        Links of a directory that point outside of it are left out, with a warning.
        """
        local, info = Path(local), self._call("GET", "stat", path, follow="true")
        if info["type"] == "dir":
            local.mkdir(parents=True, exist_ok=True)
            with tempfile.TemporaryFile() as tmp:
                self._call("GET", "tar", path, limit=max_bytes, into=tmp)
                tmp.seek(0)
                with tarfile.open(fileobj=tmp) as tar:
                    tar.extractall(local, filter=_safe_member)
            return
        local.parent.mkdir(parents=True, exist_ok=True)
        size = info["size"]
        if size > max_bytes:
            raise SandboxError(f"{path} has {size} bytes, more than max_bytes={max_bytes}")
        with local.open("wb") as f:
            f.truncate(size)

        def fetch(offset: int) -> None:
            data = self._call("GET", "read", path, offset=offset, length=CHUNK, limit=CHUNK)
            if len(data) != min(CHUNK, size - offset):
                raise SandboxError(f"{path} changed during the download")
            with local.open("r+b") as f:
                f.seek(offset)
                f.write(data)

        with ThreadPoolExecutor(8) as pool:
            list(pool.map(fetch, range(0, size, CHUNK)))


def _safe_member(member: tarfile.TarInfo, dest: str) -> tarfile.TarInfo | None:
    try:
        return tarfile.data_filter(member, dest)
    except tarfile.FilterError as exc:
        if not member.issym():
            raise
        warnings.warn(f"left out: {exc}", stacklevel=2)
        return None


def _expose(public: bool) -> dict[str, list[int]]:
    return {"ports": [PORT], "portsPublic": [PORT] if public else []}
