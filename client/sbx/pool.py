from __future__ import annotations

import threading
from concurrent.futures import Future, ThreadPoolExecutor

from .api import Host, Sandbox, SandboxError


class Pool:
    """Hosts started on demand, each running up to `per_host` sandboxes of any image.

    `host_image` only has to contain /bin/sh: sandboxes bring their own image.
    """

    def __init__(self, *, per_host: int = 8, max_hosts: int = 10, host_image: str = "debian:12-slim", **host_options):
        self.per_host, self.max_hosts = per_host, max_hosts
        self._options = {"image": host_image, "capacity": per_host, **host_options}
        self._lock = threading.Condition()
        self._hosts: list[Future] = []  # Host, maybe still starting
        self._used: dict[int, int] = {}  # id(future) -> sandboxes
        self._closed = False

    def warm(self, hosts: int = 1) -> None:
        """Start hosts before they are needed."""
        for _ in range(hosts):
            with self._lock:
                if len(self._hosts) >= self.max_hosts:
                    return
                slot = self._add_host()
            threading.Thread(target=self._launch, args=(slot,), daemon=True).start()

    def _add_host(self) -> Future:
        slot: Future = Future()
        self._hosts.append(slot)
        self._used[id(slot)] = 0
        return slot

    def _launch(self, slot: Future) -> None:
        try:
            host = Host.launch(**self._options)
        except BaseException as exc:
            self._drop(slot)
            slot.set_exception(exc)
            return
        slot.set_result(host)
        if self._closed:
            host.close()

    def _drop(self, slot: Future) -> None:
        with self._lock:
            if slot in self._hosts:
                self._hosts.remove(slot)
            self._lock.notify_all()

    def create(self, image: str | None = None, **options) -> Sandbox:
        """Create a sandbox on the least loaded host; blocks while the pool is full."""
        failures = 0
        while True:
            slot, launch = self._take()
            try:
                if launch:
                    self._launch(slot)
                host = slot.result()
            except BaseException:
                self._release(slot)
                raise
            try:
                box = host.create(image, **options)
                break
            except BaseException as exc:
                self._release(slot)
                # A host that is gone (idle, lost, at its time limit) must not get the next sandbox either.
                if not isinstance(exc, SandboxError) or not host.ended():
                    raise
                self._drop(slot)
                failures += launch  # any number of old hosts may have ended while idle
                if failures == 3:
                    raise
        kill, done = box.kill, threading.Event()

        def release() -> None:
            try:
                kill()
            finally:
                if not done.is_set():
                    done.set()
                    self._release(slot)

        box.kill = release  # type: ignore[method-assign]
        return box

    def _take(self) -> tuple[Future, bool]:
        """A place on a host, and whether the caller must start that host."""
        with self._lock:
            while True:
                if self._closed:
                    raise SandboxError("The pool is closed.")
                slot = min(self._hosts, key=lambda s: self._used[id(s)], default=None)
                launch = slot is None or self._used[id(slot)] >= self.per_host
                if not launch:
                    break
                if len(self._hosts) < self.max_hosts:
                    slot = self._add_host()
                    break
                self._lock.wait()
            self._used[id(slot)] += 1
            return slot, launch

    def _release(self, slot: Future) -> None:
        with self._lock:
            self._used[id(slot)] -= 1
            self._lock.notify_all()

    def close(self) -> None:
        self._closed = True
        with self._lock:
            slots, self._hosts = self._hosts, []
            self._lock.notify_all()
        hosts = [s.result() for s in slots if s.done() and s.exception() is None]
        errors = []

        def close(host: Host) -> None:
            try:
                host.close()
            except SandboxError as exc:
                if not host.ended():
                    errors.append(exc)

        with ThreadPoolExecutor(8) as threads:
            list(threads.map(close, hosts))
        if errors:
            raise errors[0]

    def __enter__(self):
        return self

    def __exit__(self, *_):
        self.close()
