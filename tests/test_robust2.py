"""What a second review broke: early kills, links, odd images' folders, signals, the CLI in a pipe."""
import json, subprocess, tempfile, warnings
from concurrent.futures import ThreadPoolExecutor
from common import *

with Host.launch("python:3.12-slim", **OPTS) as h:
    s, o = h.create(), h.create()
    burn = o.start("for i in $(seq 60); do python3 -c 'while 1: pass' & done; wait")
    time.sleep(3)

    def start_and_kill(i):
        p = s.start(f"sleep 8{i:03d}")
        p.kill()
        return p

    with ThreadPoolExecutor(24) as threads:
        ps = list(threads.map(start_and_kill, range(72)))
    left = [p.info() for p in ps]
    check("kill() just after start() on a busy host", not any(p["running"] for p in left), sum(p["running"] for p in left))
    check("and they are reported as killed", {p["exit"]["reason"] for p in left} == {"killed"}, {p["exit"]["reason"] for p in left})
    burn.kill()
    p = s.start("trap 'echo bye; exit 0' TERM; echo up; while :; do sleep .1; done")
    time.sleep(1)
    p.kill("TERM")
    r = p.wait()
    check("a handled TERM is an ordinary exit", (r.reason, r.exit_code) == ("exited", 0) and "bye" in r.stdout, r)
    p.kill()
    check("kill() of a finished command", True)
    with tempfile.TemporaryDirectory() as d:
        s.run("mkdir -p /real/sub; echo x > /real/sub/f; ln -s /etc/hostname /real/abs; ln -s /real /ln; truncate -s 2T /huge")
        with warnings.catch_warnings(record=True) as seen:
            warnings.simplefilter("always")
            s.files.download("/ln", d + "/out")
        check("download of a link to a directory", open(d + "/out/sub/f").read() == "x\n" and len(seen) == 1, os.listdir(d + "/out"))
        try:
            s.files.download("/huge", d + "/huge")
            check("a huge file is refused", False)
        except SandboxError as exc:
            check("a huge file is refused", "max_bytes" in str(exc) and not os.path.exists(d + "/huge"))
        w = h.create(workdir="/not/there")
        check("the working directory is created", w.run("pwd").stdout == "/not/there\n")
        s.run("echo 'odd:x:abc:0::/:/bin/sh' >> /etc/passwd")
        r = s.run("id -u", user="odd", check=False)
        check("a user with a bad id is not root", not r.ok and "0" not in r.stdout, r.stderr)
        with open(d + "/s.json", "w") as f:
            json.dump({h.job_id: {"url": h.url, "token": h.token, "namespace": h.namespace, "public": True}}, f)
        env = {**os.environ, "SBX_STATE_FILE": d + "/s.json", "PYTHONPATH": sys.path[0]}
        r = subprocess.run(["bash", "-c", f"{sys.executable} -m sbx.cli exec {h.job_id}/{s.id} yes | head -1"], env=env, timeout=30, capture_output=True, text=True)
        check("sbx exec … yes | head -1", r.stdout == "y\n" and not r.stderr, r.stderr)
        time.sleep(1)
        check("and the command is over", not [p for p in s.processes() if p["running"]])
end()
