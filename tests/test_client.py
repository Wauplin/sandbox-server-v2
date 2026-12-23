"""The client against a fake server and fake hosts: no Job needed."""
import http.server, io, json, struct, tarfile, tempfile, threading, warnings
from common import *
import sbx.pool

frame = lambda kind, data: struct.pack(">BI", kind, len(data)) + data
LOG = frame(1, b"hello\n") + frame(3, json.dumps({"code": 0, "reason": "exited"}).encode())
hits, kills = [], []


class Fake(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *_):
        pass

    def answer(self, data, end=True):
        self.send_response(200)
        self.send_header("X-Process-Id", "p")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        self.wfile.write(b"%x\r\n%s\r\n" % (len(data), data) + (b"0\r\n\r\n" if end else b""))
        self.close_connection = not end

    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length") or 0))
        if "/kill" in self.path:
            kills.append(self.path)
            self.answer(b" ")
        elif "/endless/" in self.path:
            self.answer(frame(1, b"y\n") * 5, end=False)
        else:
            self.answer(LOG, end=False)  # all of it, but the end of the body is lost

    def do_GET(self):
        hits.append(self.path)
        if "/files/tar" in self.path:
            out = io.BytesIO()
            with tarfile.open(fileobj=out, mode="w") as tar:
                for name, target in (("a", None), ("out", "/etc/hostname"), ("in", "a"), ("z", None)):
                    m = tarfile.TarInfo(name)
                    if target:
                        m.type, m.linkname = tarfile.SYMTYPE, target
                    else:
                        m.size = 2
                    tar.addfile(m, None if target else io.BytesIO(b"ok"))
            self.answer(out.getvalue())
        elif "/files/" in self.path:  # a helper that never stops
            self.send_response(200)
            self.end_headers()
            self.close_connection = True
            try:
                while True:
                    self.wfile.write(bytes(1 << 20))
            except OSError:
                pass
        else:
            self.answer(frame(1, b"y\n") * 5, end=False)


server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Fake)
threading.Thread(target=server.serve_forever, daemon=True).start()
host = Host(f"http://127.0.0.1:{server.server_port}", "t")
t = time.time()
check("a cut after the exit frame loses nothing", Sandbox(host, {"id": "x"}).run("echo").stdout == "hello\n" and not hits and time.time() - t < 2)


def broken(_):
    raise BrokenPipeError(32, "Broken pipe")


t = time.time()
try:
    Sandbox(host, {"id": "endless"}).run("yes", on_stdout=broken)
    ok = False
except BrokenPipeError:
    ok = True
check("an error of a callback comes out, and the command is killed", ok and len(kills) == 1 and time.time() - t < 2)
box = Sandbox(host, {"id": "x"})
try:
    box.files.read("/f", max_bytes=5 << 20)
    ok = False
except SandboxError as exc:
    ok = "larger than" in str(exc)
check("an answer without end is refused", ok)
r = box.run("echo", max_output=3)
check("kept output is bounded, and says so", r.truncated and r.stdout.startswith("hel\n[sbx") and not box.run("echo", max_output=6).truncated, repr(r.stdout))
with tempfile.TemporaryDirectory() as d, warnings.catch_warnings(record=True) as seen:
    warnings.simplefilter("always")
    box.files._call = (lambda real: lambda m, op, *a, **k: {"type": "dir"} if op == "stat" else real(m, op, *a, **k))(box.files._call)
    box.files.download("/dir", d)
    check("a link out of a directory is left out with a warning", sorted(os.listdir(d)) == ["a", "in", "z"] and len(seen) == 1, sorted(os.listdir(d)))


class FakeHost:
    def __init__(self):
        self.dead = self.closed = self.stuck = False

    @classmethod
    def launch(cls, **_):
        return cls()

    def ended(self):
        return "over" if self.dead else None

    def create(self, image, **_):
        if self.dead:
            raise SandboxError("400: The endpoint is paused", 400)
        return type("Box", (), {"kill": lambda self: None})()

    def close(self):
        if self.dead or self.stuck:
            raise SandboxError("409: no", 409)
        self.closed = True


sbx.pool.Host = FakeHost
pool = Pool(per_host=1, max_hosts=4)
[b.kill() for b in [pool.create() for _ in range(4)]]
for slot in pool._hosts:
    slot.result().dead = True
pool.create()
check("a pool whose hosts all ended starts a new one", True)
for case in ("dead", "stuck"):
    pool = Pool(per_host=1, max_hosts=3)
    [pool.create() for _ in range(3)]
    hosts = [s.result() for s in pool._hosts]
    setattr(hosts[0], case, True)
    try:
        pool.close()
        error = False
    except SandboxError:
        error = True
    check(f"close() goes on after a {case} host", all(h.closed for h in hosts[1:]) and error == (case == "stuck"))
end()
