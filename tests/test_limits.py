from common import *

HOG = "python3 -c \"b=[]\nwhile True: b.append(bytearray(b'x')*(16<<20))\""
with Host.launch("python:3.12-slim", **OPTS) as h:
    print(h.job_id, h.timings)
    s = h.create(memory_mb=1024, cpus=1, disk_mb=300)
    out = lambda c: s.run(c, check=False).stdout.strip()
    check("free, nproc, df", True, out("free -m 2>/dev/null | awk '/Mem/{print $2}'; grep MemTotal /proc/meminfo; nproc; df -m / | tail -1").split("\n"))
    check("nproc is 1", out("nproc") == "1", (out("nproc"), out("cat /proc/cpuinfo | grep -c processor"), out("taskset -p 1"), out("env | grep -i omp")))
    r = s.run(HOG, check=False)
    check("out of memory is reported", r.reason == "out_of_memory", r.detail)
    check("the sandbox survives", out("echo ok") == "ok")
    r = s.run("dd if=/dev/zero of=/big bs=1M count=1000", check=False)
    check("disk limit", not r.ok and "space" in r.stderr, r.stderr[-120:])
    check("the disk is usable again", s.run("rm /big; echo x > /y", check=False).ok)
    # no limits given: the sandbox, not the Job, must be what dies
    big = h.create()
    print("     defaults", {k: v for k, v in big.refresh().items() if k.endswith(("_mb", "cpus"))})
    r = big.run(HOG, check=False)
    check("default limit protects the Job", r.reason in ("out_of_memory", "sandbox_died"), (r.reason, r.detail))
    # two sandboxes over-commit the Job together
    x, y = h.create(), h.create()
    fill = lambda b, gb: b.start(f"python3 -c \"import time; b=bytearray(b'x')*({gb}<<30); time.sleep(60)\"")
    p, q = fill(x, 6), fill(y, 11)
    r = q.wait()
    check("over-commit ends the largest, with a reason", "largest" in r.detail or r.reason == "out_of_memory", (r.reason, r.detail))
    check("its neighbour goes on", x.run("echo ok", check=False).stdout == "ok\n" and p.info()["running"])
    check("state says why", "memory" in y.refresh()["reason"], y.info["state"])
end()
