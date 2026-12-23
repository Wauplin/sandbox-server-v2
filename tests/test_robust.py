"""Hostile or unlucky sandboxes: what an independent review broke once."""
import http.client, tempfile, threading
from common import *

FLOOD = "#!/bin/sh\nwhile :; do echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx >&2; done\n"


def refused(f):
    try:
        f()
        return ""
    except SandboxError as exc:
        return str(exc)[:300] or "refused"


with Host.launch("python:3.12-slim", **OPTS) as h:
    s = h.create(memory_mb=512, cpus=1, disk_mb=1000)
    # limits and files in forks
    s.run("echo 10.1.2.3 mine >> /etc/hosts")
    f = s.fork()[0]
    check("fork keeps limits", (f.refresh()["memory_mb"], f.info["cpus"], f.info["disk_mb"]) == (512, 1, 1000))
    check("fork keeps /etc/hosts", "mine" in f.run("cat /etc/hosts; nproc").stdout)
    check("/etc files count against its disk", not s.run("head -c 1200M /dev/zero > /etc/hosts", check=False).ok)
    s.run("echo 127.0.0.1 localhost > /etc/hosts")
    # reads through a link, and cut answers
    s.run("head -c 40000000 /dev/urandom > /big; ln -s /big /link")
    with tempfile.TemporaryDirectory() as d:
        s.files.download("/link", d + "/x")
        check("download through a link", os.path.getsize(d + "/x") == 40000000)
    v = h.create()
    v.run("truncate -s 3G /zero")
    threading.Timer(1.5, v.kill).start()
    check("a cut download is an error", refused(lambda: v.files.read("/zero")), "")
    # connections cut in the middle of a command
    real, cuts = http.client.HTTPResponse.read, []

    def cut(self, amt=None):
        if amt == 5 and len(cuts) < 3 and threading.current_thread() is threading.main_thread():
            cuts.append(1)
            if len(cuts) % 2 == 0:
                self.close()
                raise http.client.IncompleteRead(b"", 5)
        return real(self, amt)

    http.client.HTTPResponse.read = cut
    r = s.run("for i in 1 2 3 4; do echo $i; sleep .2; done")
    http.client.HTTPResponse.read = real
    check("resumes after a cut", r.stdout == "1\n2\n3\n4\n" and len(cuts) == 3, repr(r.stdout))
    # timeouts
    rs = [s.run("sleep 20", timeout=0.002, check=False).reason for _ in range(10)]
    check("tiny timeouts", set(rs) == {"timeout"}, rs)
    x = s.run("sleep 30 <&0 & cat >/dev/null", timeout=1, stdin="x" * 300000, check=False)
    check("unread stdin", x.reason in ("exited", "timeout"), x.reason)
    # output without end
    r = s.start("yes " + "y" * 200)
    time.sleep(12)
    size = r.info()["output_size"]
    r.kill()
    check("kept output is bounded", size <= 1001 << 20, f"{size >> 20} MB")
    check("new commands say so", "limit of kept output" in s.run("echo hi; echo ho", check=False).stderr or size < 1000 << 20)
    # rights of a sandbox's own token
    own = Host(h.url, s.info["token"])
    check("own token: no snapshot", "401" in refused(lambda: Sandbox(own, {"id": s.id}).snapshot()))
    check("own token: not another sandbox", "401" in refused(lambda: Sandbox(own, {"id": f.id}).run("id")))
    check("own token: itself", Sandbox(own, {"id": s.id}).run("id").ok)
    # the helper is replaced by the sandbox
    e = h.create()
    e.files.write("/g", FLOOD, mode="755")
    e.run("cp /g /.sbx-guest/new && mv /.sbx-guest/new /.sbx-guest/guest")
    t = time.time()
    why = [None] * 4
    ts = [threading.Thread(target=lambda i=i: why.__setitem__(i, refused(lambda: e.files._call("GET", "stat", "/", retry=False)))) for i in range(4)]
    [t_.start() for t_ in ts]
    r = e.run("sleep 60", timeout=1, check=False)
    check("timeout without a helper", r.reason == "timeout" and time.time() - t < 20, f"{r.reason} {time.time() - t:.1f}s")
    check("neighbour unharmed", s.run("echo ok", check=False).reason == "exited" and f.run("echo ok").ok)
    e.kill()
    k = h.create()
    r = k.run("kill -9 1; sleep 5", check=False)
    check("end of the first process", r.reason == "sandbox_died", (r.reason, r.detail))
    snap = f.snapshot()
    snap.delete()
    check("deleted snapshot", "unknown snapshot" in refused(snap.create))

# a pool goes on when one of its hosts is lost
with Pool(per_host=2, max_hosts=2, **{k: v for k, v in OPTS.items()}) as pool:
    a = pool.create()
    host = a.host
    host.close()
    time.sleep(3)
    b = pool.create()
    check("pool replaces a lost host", b.run("echo ok").stdout == "ok\n" and b.host is not host)
    lost = refused(lambda: a.run("id"))
    check("a lost host is named", "is over" in lost and "CANCELED" in lost, lost)
end()
