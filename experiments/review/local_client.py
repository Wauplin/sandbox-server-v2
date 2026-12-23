"""Client defects, without a Job: a fake server and proxy on localhost."""
from common import *
import http.server, socket, subprocess, struct, tempfile
seen = []
class S(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *a): pass
    def do_GET(self):
        self.send_response(200); self.send_header("Content-Length", "2"); self.end_headers(); self.wfile.write(b"ok")
    def do_POST(self):
        body = self.rfile.read(int(self.headers["Content-Length"])); seen.append((self.path, body))
        if len(seen) == 1: self.close_connection = True; return  # processed, then the connection dies
        out = json.dumps({"id": "1", "token": "t"}).encode()
        self.send_response(201); self.send_header("Content-Type", "application/json"); self.send_header("Content-Length", str(len(out))); self.end_headers(); self.wfile.write(out)
srv = http.server.ThreadingHTTPServer(("127.0.0.1", 0), S); threading.Thread(target=srv.serve_forever, daemon=True).start()
h = Host(f"http://127.0.0.1:{srv.server_port}", "t"); h.http.call("GET", "/health"); h.create()
say("create sent twice after a lost answer on a kept connection", len(seen) == 2, f"{len(seen)} POST {seen[0][0]} processed for one create()")

# stdin: the server reads part of the body, then the connection breaks
got = []
def partial(sock):
    while True:
        c, _ = sock.accept(); n = len(got); got.append(0); c.settimeout(3)
        buf = b""
        try:
            while b"\r\n\r\n" not in buf: buf += c.recv(65536)
            head, _, rest = buf.partition(b"\r\n\r\n"); size = int([l for l in head.split(b"\r\n") if l.lower().startswith(b"content-length")][0].split(b":")[1])
            got[n] = len(rest)
            while got[n] < size:
                got[n] += len(c.recv(65536))
                if n == 0 and got[n] > 5 << 20: break
            if n == 0: c.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
            else: c.sendall(b"HTTP/1.1 204 No Content\r\n\r\n")
        except OSError: pass
        c.close()
ls = socket.create_server(("127.0.0.1", 0)); threading.Thread(target=partial, args=(ls,), daemon=True).start()
b = Sandbox(Host(f"http://127.0.0.1:{ls.getsockname()[1]}", "t"), {"id": "x"}); 
try: Process(b, "p").write_stdin(b"x" * (50 << 20))
except Exception as e: print("    ", repr(e)[:200])
say("stdin repeated after a broken connection", len(got) > 1, f"bytes the server took per attempt: {got}")

# sbx ls with the network down
with tempfile.TemporaryDirectory() as d:
    f = os.path.join(d, "hosts.json"); json.dump({"job1": {"url": "https://job1--49983.hf.jobs", "token": "t", "namespace": "me", "public": True}}, open(f, "w"))
    env = {**os.environ, "SBX_STATE_FILE": f, "https_proxy": "http://127.0.0.1:9", "PYTHONPATH": sys.path[0]}
    r = subprocess.run([sys.executable, "-m", "sbx.cli", "ls"], env=env, capture_output=True, text=True)
    say("`sbx ls` while offline forgets running hosts and their tokens", open(f).read() == "{}", f"state: {open(f).read()} rc {r.returncode} {r.stderr[-200:]}")
os._exit(0)
