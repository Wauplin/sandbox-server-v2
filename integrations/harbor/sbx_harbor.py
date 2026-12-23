"""Harbor environment on sbx.

    PYTHONPATH=client:integrations/harbor harbor run -d terminal-bench@2.0 -a oracle -n 16 \
        --env sbx_harbor:SbxEnvironment --ek per_host=4

Tasks of one run share a pool of Jobs, each task with its own image, kernel and network.
"""

from __future__ import annotations

import asyncio
import atexit
import functools
import threading
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from typing import Any

from harbor.environments.base import BaseEnvironment, ExecResult
from harbor.environments.capabilities import EnvironmentCapabilities
from harbor.environments.definition import require_agent_environment_definition

from sbx import Pool, Sandbox


_pools: dict[tuple, Pool] = {}
_lock = threading.Lock()
# A call holds its thread as long as the command runs. asyncio.to_thread has only CPUs + 4 of them: with
# more tasks than that, the others would wait while their own time limits go on. Creations, which wait for
# a free place, have their own threads so that they never block the calls that free one.
_creators = ThreadPoolExecutor(512, thread_name_prefix="sbx-create")
_callers = ThreadPoolExecutor(512, thread_name_prefix="sbx-call")


def _call(function, *args, **kwargs):
    return asyncio.get_running_loop().run_in_executor(_callers, functools.partial(function, *args, **kwargs))


def _pool(**options) -> Pool:
    key = tuple(sorted(options.items()))
    with _lock:
        if key not in _pools:
            _pools[key] = Pool(**options)
            atexit.register(_pools[key].close)
        return _pools[key]


class SbxEnvironment(BaseEnvironment):
    def __init__(self, *args: Any, flavor: str = "cpu-upgrade", per_host: int = 4, max_hosts: int = 10,
                 public: bool = False, idle_timeout: int = 900,
                 packages: str | None = None, **kwargs: Any) -> None:  # fmt: skip
        super().__init__(*args, **kwargs)
        self._options = dict(
            flavor=flavor, per_host=int(per_host), max_hosts=int(max_hosts), idle_timeout=int(idle_timeout),
            public=str(public).lower() == "true",
        )  # fmt: skip
        self._packages = packages  # a date, or "image"
        self._box: Sandbox | None = None

    @staticmethod
    def type() -> str:
        return "sbx"

    @property
    def capabilities(self) -> EnvironmentCapabilities:
        return EnvironmentCapabilities(
            disable_internet=True, network_allowlist=True, network_allowlist_hostnames=True,
            network_allowlist_wildcard_hostnames=True, network_allowlist_ipv4_addresses=True,
            network_allowlist_ipv4_cidrs=True, dynamic_network_policy=True,
        )  # fmt: skip

    def _validate_definition(self) -> None:
        image = self.task_env_config.docker_image
        require_agent_environment_definition(self.environment_dir, docker_image=image)
        if not image:
            raise ValueError("sbx needs a prebuilt image: set [environment].docker_image in task.toml.")

    @staticmethod
    def _policy(policy) -> dict[str, Any]:
        mode = policy.network_mode.value
        if mode == "allowlist":
            return {"mode": "allow", "allow": list(policy.allowed_hosts)}
        return {"mode": "none" if mode == "no-network" else "all"}

    async def start(self, force_build: bool) -> None:
        pool, config = _pool(**self._options), self.task_env_config
        create = functools.partial(
            pool.create, config.docker_image, network=self._policy(self.network_policy), workdir=config.workdir,
            env=self._startup_env() or None, packages=self._packages,
        )  # fmt: skip
        self._box = await asyncio.get_running_loop().run_in_executor(_creators, create)
        try:
            await self.ensure_dirs(self._mount_targets(writable_only=True))
            await self._upload_environment_dir_after_start()
        except BaseException:
            await self.stop(True)
            raise

    async def stop(self, delete: bool) -> None:
        box, self._box = self._box, None
        if box and delete:
            await _call(box.kill)

    async def _apply_network_policy(self, network_policy) -> None:
        await _call(self._box.set_network, self._policy(network_policy))

    async def exec(self, command: str, cwd: str | None = None, env: dict[str, str] | None = None,
                   timeout_sec: int | None = None, user: str | int | None = None) -> ExecResult:  # fmt: skip
        user = self._resolve_user(user)
        emit, loop = self._output_callback(), asyncio.get_running_loop()

        def forward(stream: str):
            return emit and (lambda text: asyncio.run_coroutine_threadsafe(emit(text, stream), loop).result())

        result = await _call(
            self._box.run, ["/bin/bash", "-c", command], cwd=cwd or self.task_env_config.workdir,
            env=self._merge_env(env) or None, timeout=timeout_sec, user=None if user is None else str(user),
            check=False, on_stdout=forward("stdout"), on_stderr=forward("stderr"),
        )  # fmt: skip
        if result.reason in ("sandbox_died", "start_failed"):
            raise RuntimeError(f"{result.reason}: {result.detail}")
        if result.reason == "timeout":
            raise TimeoutError(f"Command timed out after {timeout_sec} seconds")
        return ExecResult(stdout=result.stdout, stderr=result.stderr, return_code=result.exit_code)

    async def upload_file(self, source_path: Path | str, target_path: str) -> None:
        await _call(self._box.files.upload, source_path, target_path)

    async def upload_dir(self, source_dir: Path | str, target_dir: str) -> None:
        await _call(self._box.files.upload, source_dir, target_dir)

    async def download_file(self, source_path: str, target_path: Path | str) -> None:
        await _call(self._box.files.download, source_path, target_path)

    async def download_dir(self, source_dir: str, target_dir: Path | str) -> None:
        await _call(self._box.files.download, source_dir, target_dir)
