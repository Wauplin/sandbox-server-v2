"""A CONNECT proxy that cuts tunnels, between the client and a real host."""
from common import *
import socket, select
cut_after = [None]; tunnels = [0]
def tunnel(c):
    req = b""
    while b"\r\n\r\n" not in req: req += c.recv(4096)
    host, port = req.split()[1].decode().split(":"); u = socket.create_connection((host, int(port))); c.sendall(b"HTTP/1.1 200 ok\r\n\r\n"); tunnels[0] += 1; t = time.time()
    while True:
        r, _, _ = select.select([c, u], [], [], .1)
        if cut_after[0] and time.time() - t > cut_after[0]: break
        for x in r:
            try: d = x.recv(65536)
            except OSError: d = b""
            if not d: c.close(); u.close(); return
            (u if x is c else c).sendall(d)
    c.close(); u.close()
ls = socket.create_server(("127.0.0.1", 0))
threading.Thread(target=lambda: [threading.Thread(target=tunnel, args=(ls.accept()[0],), daemon=True).start() for _ in iter(int, 1)], daemon=True).start()
with Host.launch("python:3.12-slim", **OPTS) as h:
    print(h.job_id); s = h.create(); s.run("truncate -s 300M /f")
    os.environ["https_proxy"] = f"http://127.0.0.1:{ls.getsockname()[1]}"; os.environ.pop("HTTPS_PROXY", None); h.http._idle.clear(); cut_after[0] = 2.5
    for name, f in {"run() over a connection that is cut": lambda: s.run("for i in $(seq 40); do echo $i; sleep .2; done").stdout == "".join(f"{i}\n" for i in range(1, 41)), "files.read() over a connection that is cut": lambda: len(s.files.read("/f")) == 300 << 20}.items():
        try: r = f(); say(name, not r, f"right result: {r}, {tunnels[0]} connections")
        except BaseException as e: say(name, True, f"{type(e).__module__}.{type(e).__name__}: {str(e)[:200]}")
    os.environ.pop("https_proxy"); h.http._idle.clear()
