"""Hostile images from the registry inside the review2 daemon."""
os_env = __import__("os").environ; os_env["SBX_DIST"] = "Wauplin/sbx2-dev/review2"
from common import *
from concurrent.futures import ThreadPoolExecutor
names = [n for n in os.listdir("/tmp/r2/registry/manifests") if not n.startswith("sha256")]
if len(sys.argv) > 1: names = sys.argv[1:]
with Host.launch("python:3.12-slim", capacity=64, **OPTS) as h:
    canary = h.create(); canary.run("echo ok")
    def one(n):
        out, t = [], time.time()
        try: b = h.create("localhost:5000/evil:" + n)
        except SandboxError as e: return f"{n}: create {time.time()-t:.1f}s REFUSED {str(e)[:330]}"
        out.append(f"create {time.time()-t:.1f}s")
        for label, f in {"id": lambda: b.run("id; pwd; ls -la /etc | head -5", timeout=8, check=False),
                         "root": lambda: b.run("id -u; ls /; cat /etc/resolv.conf | head -2", user="root", timeout=8, check=False),
                         "stat": lambda: b.files._call("GET", "stat", "/bin/busybox", retry=False)}.items():
            t = time.time()
            if label == "stat" and n == "guest-own": continue
            try: r = f(); out.append(f"{label} {time.time()-t:.1f}s {getattr(r,'exit_code','')} {getattr(r,"reason","")} {getattr(r,"detail","")[:120]} {str(getattr(r,'stdout',r))[:260]!r} {getattr(r,'stderr','')[:160]!r}")
            except (SandboxError, ValueError) as e: out.append(f"{label} {type(e).__name__} {time.time()-t:.1f}s ERROR {str(e)[:200]}")
        try:
            if n in ("suid", "plain"): out.append("suid: " + str(b.run("ls -l /bin/sid; /bin/sid id; /bin/sid cat /proc/self/status | grep Cap", check=False))[:400])
            b.kill()
        except SandboxError as e: out.append("kill " + str(e)[:200])
        return f"{n}: " + "\n      ".join(out)
    with ThreadPoolExecutor(6) as ex:
        for r in ex.map(one, sorted(names)): print(r, flush=True)
    print("neighbour:", canary.run("echo ok; cat /etc/passwd | head -1").stdout, len(h.list()))
