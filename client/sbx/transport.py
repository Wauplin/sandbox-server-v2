"""HTTP to the Hub and, through the Jobs proxy, to sbxd. Keep-alive connections, retries."""

from __future__ import annotations

import base64
import http.client
import json
import os
import ssl
import threading
import time
from pathlib import Path
from urllib.parse import quote, unquote, urlencode, urlsplit


class SandboxError(RuntimeError):
    def __init__(self, message: str, status: int | None = None):
        super().__init__(message)
        self.status = status


def hf_token() -> str:
    if token := os.environ.get("HF_TOKEN"):
        return token
    home = Path(os.environ.get("HF_HOME", "~/.cache/huggingface")).expanduser()
    path = Path(os.environ.get("HF_TOKEN_PATH", home / "token")).expanduser()
    if path.exists() and (token := path.read_text().strip()):
        return token
    raise SandboxError("No Hugging Face token found: set HF_TOKEN or run `hf auth login`.")


class Http:
    """A small pool of keep-alive connections to one origin."""

    def __init__(self, base: str, headers: dict[str, str], timeout: float = 60):
        url = urlsplit(base)
        self._https, self._netloc = url.scheme == "https", url.netloc
        self._headers, self._timeout = headers, timeout
        self._idle: list[http.client.HTTPConnection] = []
        self._lock = threading.Lock()
        self._ssl = ssl.create_default_context() if self._https else None

    def _connect(self) -> http.client.HTTPConnection:
        proxy = os.environ.get("https_proxy" if self._https else "http_proxy") or os.environ.get(
            "HTTPS_PROXY" if self._https else "HTTP_PROXY"
        )
        host, tunnel_headers = self._netloc, {}
        if proxy and not self._netloc.startswith(("127.0.0.1", "localhost")):
            userinfo, _, host = urlsplit(proxy).netloc.rpartition("@")
            if userinfo:
                credentials = base64.b64encode(unquote(userinfo).encode()).decode()
                tunnel_headers["Proxy-Authorization"] = f"Basic {credentials}"
        if self._https:
            conn: http.client.HTTPConnection = http.client.HTTPSConnection(
                host, timeout=self._timeout, context=self._ssl
            )
            if host != self._netloc:
                conn.set_tunnel(self._netloc, headers=tunnel_headers)
            return conn
        return http.client.HTTPConnection(host, timeout=self._timeout)

    def open(self, method: str, path: str, *, params=None, body=None, headers=None, retry: bool | None = None):
        """Send a request; the caller must read the response, then call `done(response)`.

        Requests that never reached the server are always retried; others only when `retry`.
        """
        if params:
            path += "?" + urlencode({k: v for k, v in params.items() if v is not None}, quote_via=quote)
        merged = {**self._headers, **(headers or {})}
        if isinstance(body, (dict, list)):
            body, merged["Content-Type"] = json.dumps(body).encode(), "application/json"
        retry = method == "GET" if retry is None else retry
        replayable = body is None or isinstance(body, bytes)
        for attempt in range(6):
            with self._lock:
                conn = self._idle.pop() if self._idle else None
            reused = conn is not None
            conn = conn or self._connect()
            sent = False
            try:
                conn.request(method, path, body=body, headers=merged)
                sent = True
                response = conn.getresponse()
            except (OSError, http.client.HTTPException) as exc:
                conn.close()
                # An idle connection closed by the peer: the request was not processed.
                stale = reused and isinstance(exc, (http.client.RemoteDisconnected, BrokenPipeError, ConnectionResetError))
                if attempt < 5 and replayable and (retry or stale or not sent):
                    if not stale:
                        time.sleep(0.2 * 2**attempt)
                    continue
                raise SandboxError(f"{method} {path}: {exc!r}") from exc
            response.sbx_conn = conn
            # The proxy, not sbxd: these come before the request is forwarded.
            if response.status in (502, 503, 504) and retry and replayable and attempt < 5:
                response.read()
                self.done(response)
                time.sleep(0.2 * 2**attempt)
                continue
            return response
        raise AssertionError("unreachable")

    def done(self, response) -> None:
        conn = response.sbx_conn
        if response.isclosed() and not response.will_close:
            with self._lock:
                if len(self._idle) < 32:
                    self._idle.append(conn)
                    return
        conn.close()

    def call(self, method: str, path: str, **kwargs):
        """Request and decode: JSON when the server says so, else bytes."""
        response = self.open(method, path, **kwargs)
        data = response.read()
        kind, status = response.headers.get("Content-Type", ""), response.status
        error = response.headers.get("X-Error")
        self.done(response)
        if status >= 400 or error:
            message = error or data.decode(errors="replace")[:1000]
            try:
                message = json.loads(data).get("error", message)
            except (ValueError, AttributeError):
                pass
            raise SandboxError(f"{status}: {message}", status)
        return json.loads(data) if kind.startswith("application/json") and data else data
