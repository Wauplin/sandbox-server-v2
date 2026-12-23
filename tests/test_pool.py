from common import *
from concurrent.futures import ThreadPoolExecutor

with Host.launch("python:3.12-slim", **OPTS) as h:
    print(h.job_id, h.timings)
    images = ["debian:12-slim", "alpine:3.20", "node:22-slim", "alexgshaw/chess-best-move:20251031", None]
    def make(i):
        t = time.time(); s = h.create(i); return s, 1000 * (time.time() - t)
    with ThreadPoolExecutor(8) as ex:
        boxes = list(ex.map(make, images))
        for i, (s, ms) in zip(images, boxes):
            rel = s.run(". /etc/os-release; echo $PRETTY_NAME; pwd", check=False)
            check(f"image {i}", rel.ok, f"{ms:.0f} ms (pull {s.info['pull_ms']:.0f}) {rel.stdout.split(chr(10))} {rel.stderr[-200:]}")
        r = timed("apt in chess-best-move", lambda: boxes[3][0].run("apt-get update -qq && apt-get install -y -qq stockfish >/dev/null; ls /usr/games", check=False, timeout=80))
        check("chess-best-move apt", "stockfish" in r.stdout, r.stderr[-300:])
        boxes[0][0].run("echo secret > /etc/mine; rm -rf /usr/bin/perl*")
        second, ms = make("debian:12-slim")
        check("same image, clean copy", not second.files.exists("/etc/mine"), f"{ms:.0f} ms warm")
        check("/tmp is on the root file system", second.run("touch /tmp/a && ln /tmp/a /opt/a; stat -c %a /tmp").stdout == "1777\n")
        t = time.time(); big = h.create("pytorch/pytorch:2.4.1-cuda12.4-cudnn9-runtime")
        check("large image", big.run(["python", "-c", "import torch"], check=False).ok, f"{time.time() - t:.0f} s")
        many = timed("20 warm creates", lambda: list(ex.map(make, ["debian:12-slim"] * 20)))
        check("20 more", all(s.run("true", check=False).ok for s, _ in many))
end()
