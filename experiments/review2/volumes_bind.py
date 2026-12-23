import os; os.environ["SBX_DIST"] = "Wauplin/sbx2-dev/review2"  # daemon variant: SBX_VOLUMES become writable bind mounts
from common import *
vol = [{"type": "bucket", "source": "Wauplin/sbx2-review-tmp", "mountPath": "/data", "readOnly": False}]
if len(sys.argv) > 1: vol[0]["mountPath"] = sys.argv[1]
M = vol[0]["mountPath"].rstrip("/")
with Host.launch("python:3.12-slim", volumes=vol, **OPTS) as h:
    s = h.create()
    print(s.run(f"mount; echo; cat /proc/mounts; ls -la / {M} /.sbx-dist /.sbx /.sbx-guest 2>&1; cat {M}/seed.txt", check=False).stdout)
    r = s.run(f"echo from-sandbox > {M}/written.txt; echo changed > {M}/seed.txt; rm -f {M}/gone; sync; ls -la {M}; cat {M}/*", check=False); print(r.stdout, r.stderr)
    t = h.create(); print("second sandbox sees:", t.run(f"ls -la {M}; cat {M}/seed.txt", check=False).stdout)
    print("symlink/other mounts:", s.run(f"ln -s /../../../.sbx-dist {M}/l; ls {M}/l/ 2>&1; ls /proc/1/root/.sbx-dist 2>&1; python3 -c \"import os; print([d for d in os.listdir('/')])\"; cat /.sbx-dist/v0.1/sbxd 2>&1 | head -c 50; mkdir /.sbx-dist && ls -la /.sbx-dist && echo made", check=False))
    p = h.create("python:3.12-alpine"); print("pooled image:", p.run(f"ls -la {M} / 2>&1; mount", check=False).stdout)
    time.sleep(20)
