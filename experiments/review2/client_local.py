"""Client defects without a Job: a fake sbxd, and a pool with fake hosts."""
import http.server, json, os, struct, sys, threading, time
sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", "client"))
import sbx.pool, sbx.api
from sbx import Host, Pool, Sandbox, SandboxError

fr = lambda k, b: struct.pack(">BI", k, len(b)) + b
LOG = fr(1, b"hello\n") + fr(3, json.dumps({"code": 0, "reason": "exited"}).encode())
hits = []

class S(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def chunks(self, data, end=True):
        self.send_response(200); self.send_header("X-Process-Id", "p"); self.send_header("Transfer-Encoding", "chunked"); self.end_headers()
        if data: self.wfile.write(b"%x\r\n%s\r\n" % (len(data), data))
        if end: self.wfile.write(b"0\r\n\r\n")
        else: self.close_connection = True
    def do_POST(self):
        self.rfile.read(int(self.headers["Content-Length"]))
        if "/endless/" in self.path:  # `yes`
            hits.append(1); self.chunks(fr(1, b"y\n") * 5, end=False); return
        self.chunks(LOG, end=False)  # everything arrived, only the end of the chunked body is lost
    def do_GET(self):
        off = int(self.path.partition("offset=")[2] or 0); hits.append(off)
        if "/endless/" in self.path: self.chunks(fr(1, b"y\n") * 5, end=False); return
        self.chunks(LOG[off:])  # what streamTo does

srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), S); threading.Thread(target=srv.serve_forever, daemon=True).start()
h = Host(f"http://127.0.0.1:{srv.server_port}", "t")
t = time.time()
try: r = Sandbox(h, {"id": "x"}).run("echo hello"); print("held: exit frame then a cut:", r)
except SandboxError as e: print(f"BUG  the exit frame arrived, then the connection was cut: {time.time()-t:.0f} s, {str(e)[:150]}; offsets asked {hits}")

hits.clear()
def broken(text): raise BrokenPipeError(32, "Broken pipe")  # stdout of `sbx exec … | head -1`
th = threading.Thread(target=lambda: Sandbox(h, {"id": "endless"}).run("yes", on_stdout=broken), daemon=True); th.start(); th.join(12)
print("BUG " if th.is_alive() else "held", f"a callback that raises an OSError: still running after 12 s, {len(hits)} connections")

# every host of a pool ended while idle
class Fake:
    n = 0
    def __init__(self): Fake.n += 1; self.dead, self.closed, self.i = False, False, Fake.n
    @classmethod
    def launch(cls, **k): return cls()
    def ended(self): return "over" if self.dead else None
    def create(self, image, **k):
        if self.dead: raise SandboxError("400: The endpoint is paused", 400)
        class B: kill = lambda s: None
        return B()
    def close(self):
        if self.dead: raise SandboxError("409: already over", 409)
        self.closed = True
sbx.pool.Host = Fake
p = Pool(per_host=1, max_hosts=4); bs = [p.create() for _ in range(4)]; [b.kill() for b in bs]
hosts = [s.result() for s in p._hosts]
for x in hosts: x.dead = True
try: p.create(); print("held: pool of 4 ended hosts")
except SandboxError as e: print("BUG  create() on a pool whose 4 hosts ended while idle:", e)
p = Pool(per_host=1, max_hosts=3); [p.create() for _ in range(3)]; hosts = [s.result() for s in p._hosts]; hosts[0].dead = True
try: p.close()
except SandboxError as e: print("close() raised", e)
print("BUG " if not all(x.closed for x in hosts[1:]) else "held", "Pool.close if cancelling one Job fails; the others closed:", [x.closed for x in hosts[1:]])
os._exit(0)
