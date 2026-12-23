"""HTTP to the Hub and, through the Jobs proxy, to sbxd. Keep-alive connections, retries."""

from __future__ import annotations

import base64
import http.client
import json
import os
import select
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
        self.explain = lambda: None  # says why the server is gone, when it is
        self._idle: list[tuple[http.client.HTTPConnection, float]] = []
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

        A request that may have reached the server is sent again only when `retry`.
        """
        if params:
            path += "?" + urlencode({k: v for k, v in params.items() if v is not None}, quote_via=quote)
        merged = {**self._headers, **(headers or {})}
        if isinstance(body, (dict, list)):
            body, merged["Content-Type"] = json.dumps(body).encode(), "application/json"
        retry = method == "GET" if retry is None else retry
        replayable = body is None or isinstance(body, bytes)
        for attempt in range(6):
            conn, connected = self._reuse(), True
            try:
                if conn is None:
                    conn, connected = self._connect(), False
                    conn.connect()
                    connected = True
                conn.request(method, path, body=body, headers=merged)
                response = conn.getresponse()
            except (OSError, http.client.HTTPException) as exc:
                conn.close()
                if attempt < 5 and replayable and (retry or not connected):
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

    def _reuse(self) -> http.client.HTTPConnection | None:
        """An idle connection that is recent and that the server has not closed."""
        while True:
            with self._lock:
                if not self._idle:
                    return None
                conn, since = self._idle.pop()
            if time.monotonic() - since < 20 and conn.sock and not select.select([conn.sock], [], [], 0)[0]:
                return conn
            conn.close()

    def done(self, response) -> None:
        conn = response.sbx_conn
        if response.isclosed() and not response.will_close:
            with self._lock:
                if len(self._idle) < 32:
                    self._idle.append((conn, time.monotonic()))
                    return
        conn.close()

    def error(self, status: int, data: bytes) -> SandboxError:
        message, body = data.decode(errors="replace")[:1000], None
        try:
            body = json.loads(data)
            message = body.get("error", message)
        except (ValueError, AttributeError):
            pass
        # sbxd answers {"error"}. Anything else comes from the Jobs proxy, which has its own words
        # for a Job that is over, such as "400: Your endpoint is in error".
        why = None if isinstance(body, dict) and set(body) == {"error"} else self.explain()
        return SandboxError(f"{status}: {message}" + (f". {why}" if why else ""), status)

    def call(self, method: str, path: str, *, limit: int = 1 << 30, into=None, **kwargs):
        """Request and decode: JSON when the server says so, else bytes, or written to the file `into`.

        `limit`: files are read by a program of the sandbox, which may answer without end.
        """
        for attempt in range(3):
            response = self.open(method, path, **kwargs)
            try:
                data, size = [], 0
                if into:
                    into.seek(0)
                    into.truncate()
                while chunk := response.read(1 << 20):
                    size += len(chunk)
                    if size > limit:
                        response.sbx_conn.close()
                        raise SandboxError(f"{method} {path}: the answer is larger than {limit} bytes")
                    into.write(chunk) if into and response.status < 400 else data.append(chunk)
                data = b"".join(data)
                break
            except (OSError, http.client.HTTPException) as exc:  # the server says so when it cannot finish
                response.sbx_conn.close()
                if method != "GET" or attempt == 2:
                    raise SandboxError(f"{method} {path}: the answer was cut short ({exc!r})") from exc
        kind, status = response.headers.get("Content-Type", ""), response.status
        self.done(response)
        if status >= 400:
            raise self.error(status, data)
        return json.loads(data) if kind.startswith("application/json") and data else data
