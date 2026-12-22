"""Latency and throughput as a user sees them: this client, through the Jobs proxy. usage: bench.py <flavor>"""
import json, os, statistics as st, sys, time
from concurrent.futures import ThreadPoolExecutor
sys.path.insert(0, os.path.join(os.path.dirname(__file__), "../../client"))
from sbx import Host

flavor, res = sys.argv[1], {}


def ms(f):
    t = time.perf_counter(); r = f(); return 1000 * (time.perf_counter() - t), r


def rec(name, xs):
    xs = sorted(xs)
    res[name] = {"n": len(xs), "p50": round(st.median(xs), 1), "min": round(xs[0], 1), "max": round(xs[-1], 1)}
    print(name, res[name], flush=True)


with Host.launch("python:3.12-slim", flavor=flavor, public=True, idle_timeout=60, timeout=280, start_timeout=100) as h:
    res["host_ready_s"] = round(h.timings["ready"], 1)
    rec("health_rtt_ms", [ms(lambda: h.http.call("GET", "/health"))[0] for _ in range(20)])
    first = h.create("debian:12-slim")
    boxes = [ms(lambda: h.create("debian:12-slim")) for _ in range(20)]
    rec("create_warm_ms", [t for t, _ in boxes]); rec("create_warm_on_host_ms", [b.info["startup_ms"] for _, b in boxes])
    rec("exec_ms", [ms(lambda: first.run("true"))[0] for _ in range(30)])
    rec("snapshot_ms", [ms(first.snapshot)[0] for _ in range(5)])
    snap = first.snapshot()
    rec("restore_ms", [ms(snap.create)[0] for _ in range(10)])
    with ThreadPoolExecutor(20) as ex:
        t, many = ms(lambda: list(ex.map(lambda _: h.create("debian:12-slim"), range(20))))
        res["20_at_once_ms"] = round(t)
        t, ok = ms(lambda: all(ex.map(lambda b: b.run("true").ok, many)))
        res["20_exec_at_once_ms"] = round(t)
    open("/tmp/sbx-64", "wb").write(os.urandom(64 << 20))
    up = [ms(lambda: first.files.upload("/tmp/sbx-64", "/tmp/f"))[0] for _ in range(3)]
    down = [ms(lambda: first.files.download("/tmp/f", "/tmp/sbx-64b"))[0] for _ in range(3)]
    rec("upload_MBps", [64000 / x * 1.048576 for x in up]); rec("download_MBps", [64000 / x * 1.048576 for x in down])
out = os.path.join(os.path.dirname(__file__), "results", flavor + ".json")
json.dump(res, open(out, "w"), indent=1); print(json.dumps(res))
