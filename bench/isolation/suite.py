#!/usr/bin/env python3
"""Isolation benchmark, one file (plus micro.c), standard library only.

  suite.py prepare /data            outside the sandbox, with network: binaries, repo, wheels, sources
  suite.py run /data /work [label]  inside: prints one line `RESULT {json}`; samples are seconds

`BENCH_ONLY=a,b` limits the tests, `BENCH_REPS=n` sets the repetitions.
"""
import hashlib, json, os, shutil, subprocess as sp, sys, time

HERE = os.path.dirname(os.path.abspath(__file__))
def sh(cmd, **k): return sp.run(cmd, shell=isinstance(cmd, str), check=True, stdout=sp.PIPE, stderr=sp.PIPE, text=True, **k).stdout

def prepare(d):
    os.makedirs(d, exist_ok=True)
    sh(f"gcc -O2 -static -o {d}/micro {HERE}/micro.c")
    ps = [sp.Popen(c, shell=True, stdout=sp.DEVNULL) for c in (
        f"git clone -q --bare --depth 300 https://github.com/psf/requests {d}/repo.git",
        f"pip download -q -d {d}/wheels numpy==2.3.0 pandas==2.3.0 requests==2.32.4",
        f"curl -fsS https://www.lua.org/ftp/lua-5.4.7.tar.gz | tar xz -C {d}")]
    assert not any(p.wait() for p in ps), "prepare failed"
    with open(f"{d}/big.bin", "wb") as f:
        for i in range(512): f.write(os.urandom(1 << 20))

def run(d, w, label):
    ncpu = int(os.environ.get("BENCH_NCPU") or len(os.sched_getaffinity(0))); q = f"{w}/bench"; out = {}; err = {}
    reps = int(os.environ.get("BENCH_REPS", 3)); only = set(filter(None, os.environ.get("BENCH_ONLY", "").split(",")))
    shutil.rmtree(q, ignore_errors=True); os.makedirs(q)
    git = "git -c safe.directory=* -c gc.auto=0"
    def t(name, f, setup=lambda: None, reps=reps):
        if only and name not in only: return
        s = []
        try:
            for _ in range(reps):
                setup(); a = time.monotonic(); r = f(); b = time.monotonic() - a
                s.append(r if isinstance(r, float) else b)
        except sp.CalledProcessError as e: err[name] = (e.stderr or str(e))[-300:]
        except Exception as e: err[name] = repr(e)[-300:]
        if s: out[name] = [round(x, 5) for x in s]
    def m(test, n, cwd=""): return lambda: int(sh([f"{d}/micro", test, str(n)] + ([cwd] if cwd else []))) / 1e9
    def fresh(*names):
        def f():
            for n in names: shutil.rmtree(f"{q}/{n}", ignore_errors=True)
        return f
    def pyloop(n=3_000_000):
        x = 0
        for i in range(n): x = (x * 31 + i) & 0xFFFFFFFF
    # CPU
    t("cpu_python", pyloop)
    buf = b"x" * (64 << 20); t("cpu_openssl_sha256_512M", lambda: [hashlib.sha256(buf).digest() for _ in range(8)] and None)
    code = "x=0\nfor i in range(3000000): x=(x*31+i)&0xffffffff"
    t("cpu_python_all_cores", lambda: [p.wait() for p in [sp.Popen([sys.executable, "-c", code]) for _ in range(ncpu)]] and None)
    # Syscalls
    for name, n in (("getppid", 200000), ("read1", 200000), ("statmany", 30000), ("openclose", 20000), ("pipe", 20000), ("fault", 65536), ("fork", 500), ("exec", 300)): t(f"sys_{name}_{n}", m(name, n))
    t("sys_pread4k_100000", m("pread4k", 100000, q))
    # Small files
    N = 5000; os.makedirs(f"{q}/small", exist_ok=True)
    s = {k: [] for k in ("create", "stat", "readf", "unlink")}
    if not only or "files" in only:
        try:
            for _ in range(reps):
                for k in s: s[k].append(round(m(k, N, f"{q}/small")(), 5))
            out.update({f"files_{k}_{N}": v for k, v in s.items()})
        except Exception as e: err["files"] = repr(e)[-300:]
    def walk():
        for a, _, fs in os.walk("/usr/lib"):
            for f in fs: os.lstat(os.path.join(a, f))
    t("walk_stat_usr_lib", walk)  # image metadata: the first sample is cold
    # Real tools
    t("python_startup_x10", lambda: [sh([sys.executable, "-c", "import json, urllib.request"]) for _ in range(10)] and None)
    t("git_clone", lambda: sh(f"{git} clone -q --no-local {d}/repo.git {q}/clone"), fresh("clone"))
    if not only or "git_status_x10" in only:  # past git's racy timestamps, or it hashes files again at random
        try: time.sleep(1.1); sh(f"cd {q}/clone && rm .git/index && {git} reset -q")
        except Exception as e: err["git_index"] = repr(e)
    t("git_status_x10", lambda: [sh(f"cd {q}/clone && {git} status --porcelain") for _ in range(10)] and None)
    t("pip_install", lambda: sh(f"{sys.executable} -m pip install -q --no-index --no-compile --root-user-action=ignore --disable-pip-version-check --find-links {d}/wheels --target {q}/site pandas requests"), fresh("site"))
    t("import_pandas", lambda: sh(f"PYTHONDONTWRITEBYTECODE=1 PYTHONPATH={q}/site {sys.executable} -c 'import pandas, requests'"))
    def cp(): shutil.rmtree(f"{q}/lua", ignore_errors=True); shutil.copytree(f"{d}/lua-5.4.7", f"{q}/lua")
    t("c_compile_lua_j2", lambda: sh(f"make -s -C {q}/lua/src -j2 CFLAGS='-O1 -DLUA_USE_POSIX' liblua.a lua"), cp)
    t("c_compile_lua_jN", lambda: sh(f"make -s -C {q}/lua/src -j{ncpu} CFLAGS='-O1 -DLUA_USE_POSIX' liblua.a lua"), cp)
    # Large sequential I/O
    mb = bytearray(1 << 20)
    def wr():
        with open(f"{q}/big", "wb", 0) as f:
            for _ in range(512): f.write(mb)
            os.fsync(f.fileno())
    def rd(p):
        def f():
            with open(p, "rb", 0) as h:
                while h.readinto(mb): pass
        return f
    t("seq_write_512M", wr); t("seq_read_512M", rd(f"{q}/big")); t("seq_read_image_512M", rd(f"{d}/big.bin"))
    shutil.rmtree(q, ignore_errors=True)
    print("RESULT " + json.dumps({"label": label, "ncpu": ncpu, "samples": out, "errors": err}), flush=True)

if __name__ == "__main__":
    if sys.argv[1] == "prepare": prepare(sys.argv[2])
    else: run(sys.argv[2], sys.argv[3], sys.argv[4] if len(sys.argv) > 4 else "?")
