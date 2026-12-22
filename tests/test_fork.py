from common import *

SERVER = """import http.server, itertools
n = itertools.count()
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = str(next(n)).encode()
        self.send_response(200); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
    def log_message(self, *a): pass
print("up", flush=True)
http.server.HTTPServer(("127.0.0.1", 8000), H).serve_forever()
"""

with Host.launch("python:3.12-slim", **OPTS) as h:
    print(h.job_id, h.timings)
    s = h.create()
    s.files.write("/srv/count.py", SERVER)
    s.run("useradd -m bob")
    svc = s.service(["python", "/srv/count.py"], user="bob")

    def hit(box):
        for i in range(30):
            try:
                return int(h.http.call("GET", f"{box._path}/ports/8000/"))
            except SandboxError:
                time.sleep(0.2)
        return -1

    check("service on loopback, through the port API", [hit(s) for _ in range(3)] == [0, 1, 2])
    check("service user and log", s.run(f"stat -c %U /proc/{svc['pid']}; cat {svc['log']}").stdout == "bob\nup\n")
    a, b = timed("fork x2", lambda: s.fork(2))
    check("forks keep the live server and its memory", (hit(a), hit(a), hit(b), hit(s)) == (3, 4, 3, 3))
    r = s.run(["bash", "-c", "echo '{\"argv\":[\"id\"],\"log\":\"/tmp/l\"}' | /.sbx-guest/guest spawn"], user="bob", check=False)
    check("other users get no root through init", r.exit_code != 0 and not s.files.exists("/tmp/l"))
end()
