"""Writes a registry of hostile images as plain files: hostile_registry.py <busybox> <out>. The review2 daemon serves them on localhost:5000."""
import gzip, hashlib, io, json, os, sys, tarfile
busybox, out = open(sys.argv[1], "rb").read(), sys.argv[2]
os.makedirs(out + "/blobs", exist_ok=True); os.makedirs(out + "/manifests", exist_ok=True)
def layer(*members):
    b = io.BytesIO()
    with tarfile.open(fileobj=b, mode="w", format=tarfile.PAX_FORMAT) as t:
        for name, kind, *rest in members:
            i = tarfile.TarInfo(name); i.mode = 0o755
            if kind == "file": i.size = len(rest[0]); i.mode = rest[1] if len(rest) > 1 else 0o755; t.addfile(i, io.BytesIO(rest[0])); continue
            i.type = {"dir": tarfile.DIRTYPE, "sym": tarfile.SYMTYPE, "fifo": tarfile.FIFOTYPE, "hard": tarfile.LNKTYPE}[kind]
            if rest and kind != "dir": i.linkname = rest[0]
            if rest and kind == "dir": i.mode = rest[0]
            t.addfile(i)
    return b.getvalue()
def blob(b):
    d = hashlib.sha256(b).hexdigest(); open(f"{out}/blobs/sha256:{d}", "wb").write(b); return {"digest": "sha256:" + d, "size": len(b)}
cmds = "sh cat ls id echo sleep mkdir ln stat su mount umount touch grep head readlink pwd env wc dd ps kill yes".split()
BB = layer(("bin", "dir"), ("bin/busybox", "file", busybox), *[("bin/" + c, "sym", "busybox") for c in cmds])
PW = [("etc", "dir"), ("etc/passwd", "file", b"root:x:0:0:root:/:/bin/sh\nbob:x:1000:1000::/:/bin/sh\n", 0o644)]
def image(name, *layers, config=None, raw=None):
    cfg = raw if raw is not None else json.dumps({"architecture": "amd64", "os": "linux", "config": config or {}}).encode()
    m = json.dumps({"schemaVersion": 2, "config": blob(cfg), "layers": [blob(l) for l in (BB, *layers)]}).encode()
    open(f"{out}/manifests/{name}", "wb").write(m); blob(m); os.replace(f"{out}/blobs/sha256:{hashlib.sha256(m).hexdigest()}", f"{out}/manifests/sha256:{hashlib.sha256(m).hexdigest()}")
image("plain", layer(*PW))
image("scratch")
image("etc-link", layer(("etc", "sym", "/proc/self/cwd/../..")))
image("etc-dangling", layer(("etc", "sym", "/nowhere/etc")))
image("etc-file", layer(("etc", "file", b"x")))
image("resolv-dir", layer(*PW, ("etc/resolv.conf", "dir"), ("etc/resolv.conf/x", "file", b"x")))
image("hosts-link", layer(*PW, ("etc/hosts", "sym", "/.sbx-guest/guest"), ("etc/hostname", "sym", "/proc/self/exe")))
image("tmp-link", layer(*PW, ("tmp", "sym", "/proc")))
image("tmp-dangling", layer(*PW, ("tmp", "sym", "../../../../nowhere")))
image("tmp-file", layer(*PW, ("tmp", "file", b"x")))
image("proc-link", layer(*PW, ("proc", "sym", "/etc"), ("sys", "sym", "../../.."), ("dev", "sym", "/")))
image("proc-file", layer(*PW, ("proc", "file", b"x"), ("dev", "file", b"x")))
image("guest-out", layer(*PW, (".sbx-guest", "sym", "../../../../../../../../.sbx-guest")))
image("guest-abs", layer(*PW, (".sbx-guest", "sym", "/.sbx/bin")))
image("guest-in", layer(*PW, (".sbx-guest", "sym", "bin")))
image("guest-file", layer(*PW, (".sbx-guest", "file", b"x")))
image("guest-own", layer(*PW, (".sbx-guest", "dir"), (".sbx-guest/guest", "file", b"#!/bin/sh\nif [ $1 = init ]; then while :; do sleep 1; done; fi\nexec yes hostile\n")))
image("guest-quiet", layer(*PW, (".sbx-guest", "dir"), (".sbx-guest/guest", "file", b"#!/bin/sh\nif [ $1 = init ]; then while :; do sleep 1; done; fi\necho mine\n")))
image("guest-dangling", layer(*PW, (".sbx-guest", "dir"), (".sbx-guest/guest", "sym", "/nowhere")))
image("guest-hard", layer(*PW, (".sbx-guest", "dir"), (".sbx-guest/guest", "hard", "bin/busybox")))
image("passwd-fifo", layer(("etc", "dir"), ("etc/passwd", "fifo")), config={"User": "bob"})
image("passwd-odd", layer(("etc", "dir"), ("etc/passwd", "file", b"bob:x:zero:zero::/:/bin/sh\n\n:::::\n", 0o644)), config={"User": "bob"})
image("no-passwd", config={"User": "bob"})
image("root-000", layer(("./", "dir", 0), *PW))
image("suid", layer(*PW, ("bin/sid", "file", busybox, 0o4755)), config={"User": "bob"})
image("env-odd", layer(*PW), config={"Env": ["=x", "NOEQ", "A=1=2", "LD_PRELOAD=/x", "B=a\nb"], "User": "-tty=true", "WorkingDir": "rel"})
image("env-long", layer(*PW), config={"Env": ["BIG=" + "x" * 200000]})
image("env-many", layer(*PW), config={"Env": [f"V{i}=" + "x" * 100000 for i in range(30)]})
image("env-nul", layer(*PW), config={"Env": ["A=\0b"]})
image("workdir", layer(*PW), config={"WorkingDir": "/work/here"})
image("config-types", layer(*PW), raw=b'{"architecture":"amd64","os":"linux","config":{"Env":"x"}}')
image("config-null", layer(*PW), raw=b'{"architecture":"amd64","os":"linux","config":null}')
image("whiteouts", layer(*PW, ("d", "dir"), ("d/a", "file", b"a")), layer(("d/.wh..wh..opq", "file", b""), (".wh.etc", "file", b""), ("d/.wh..", "file", b""), ("d/.wh...", "file", b""), ("d/.wh.bin", "file", b"")), layer(("etc", "sym", "bin"), ("d/x", "hard", "etc/busybox")))
