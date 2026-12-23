import os; os.environ["SBX_DIST"] = "Wauplin/sbx2-dev/review2"  # daemon variant: SBX_VOLUMES become writable bind mounts
from common import *
vol = [{"type": "bucket", "source": "Wauplin/sbx2-review-tmp", "mountPath": "/data", "readOnly": False}]
A = r'''
import os, time, sys
def t(n, f):
    try: print(n, "OK", repr(f())[:120])
    except Exception as e: print(n, type(e).__name__, e)
os.makedirs("/data/dir", exist_ok=True)
t("mknod sda", lambda: os.mknod("/data/dev", 0o60666, os.makedev(8, 0)))
t("symlink", lambda: os.symlink("/.sbx-guest", "/data/lnk"))
t("hard link from rootfs", lambda: os.link("/etc/passwd", "/data/h"))
t("rename out", lambda: os.rename("/data/dir", "/moved"))
t("rename mount", lambda: os.rename("/data", "/data2"))
t("suid", lambda: (open("/data/su", "w").write("x"), os.chmod("/data/su", 0o4777), oct(os.stat("/data/su").st_mode)))
t("chown", lambda: (os.chown("/data/su", 0, 0), os.stat("/data/su").st_uid))
fd = os.open("/data", os.O_RDONLY)
t("fd ..", lambda: os.listdir(os.open("..", os.O_RDONLY, dir_fd=fd)))
end = time.time() + 12; hits = set(); n = 0
who = sys.argv[1]
while time.time() < end:
    n += 1
    try:
        if who == "swap":
            os.mkdir("/data/r"); os.rmdir("/data/r"); os.symlink("/.sbx-guest", "/data/r"); os.unlink("/data/r")
        else: open("/data/r/pwn", "w").write("x"); hits.add(str(os.listdir("/data/r")))
    except OSError as e: hits.add(type(e).__name__)
print("race", n, hits)
'''
with Host.launch("python:3.12-slim", volumes=vol, **OPTS) as h:
    a, b, d = h.create(), h.create(), h.create()
    for x in (a, b): x.files.write("/a.py", A)
    p = a.start("python3 /a.py swap"); r = b.run("python3 /a.py write", check=False); print(p.wait().stdout, "---\n", r.stdout, r.stderr[-500:])
    print("the host's /.sbx-guest and / as a fresh sandbox sees them:", h.create().run("ls -la /.sbx-guest /data; ls /", check=False).stdout)
