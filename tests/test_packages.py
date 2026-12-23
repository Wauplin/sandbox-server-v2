"""Package archives as of a date: apt, pip, uv and CRAN, with the network policy still in force."""
from concurrent.futures import ThreadPoolExecutor
from common import *

DAY = "2025-10-31"
with Host.launch("debian:12-slim", **OPTS) as h:
    def apt():
        b = h.create(packages=DAY)
        b.run("apt-get update -qq && apt-get install -y -qq curl ca-certificates", timeout=300)
        r = b.run("dpkg-query -W -f '${Version}' curl")
        check("apt gives the version of that day", r.stdout == "7.88.1-10+deb12u14", r)
        r = b.run("curl -sSf https://cran.r-project.org/src/contrib/PACKAGES | grep -A1 '^Package: RcppParallel$'", check=False)
        check("CRAN too, over HTTPS", "5.1.11-1" in r.stdout, r)
        r = b.run("curl -sSf https://huggingface.co/robots.txt", check=False)
        check("other sites are untouched", "User-agent" in r.stdout, r)
        f = b.fork()[0]
        r = f.run("curl -sSf http://pypi.org/simple/numpy/", check=False)
        check("a fork keeps the date", "numpy-2.3.4" in r.stdout and "numpy-2.4" not in r.stdout, r.stdout[-300:])

    def pip():
        b = h.create("python:3.12-slim", packages=DAY, network={"mode": "allow", "allow": ["pypi.org", "files.pythonhosted.org"]})
        r = b.run("pip download -q --no-deps -d /w numpy uv && ls /w", timeout=300, check=False)
        check("pip gives the version of that day", "numpy-2.3.4-" in r.stdout, r)
        r = b.run("pip install -q /w/uv* && uv pip install --system networkx 2>&1", timeout=300, check=False)
        check("uv too", "networkx==3.5" in r.stdout, r)
        b.set_network({"mode": "allow", "allow": ["files.pythonhosted.org"]})
        r = b.run("pip download --retries 0 --no-deps -d /v sympy", check=False, timeout=60)
        check("the policy still decides", not r.ok, r)

    def image():
        r = h.create("python:3.12-slim", packages="image").run("pip config list", check=False)
        check("the date of the image", "pypi.org" in r.stdout, r)
        for bad, options in (("tomorrow", {}), ("2999-01-01", {}), ("image", {})):  # the Job's own image has no date
            try:
                h.create(packages=bad, **options)
                check(f"packages={bad!r} is refused", False)
            except SandboxError as e:
                check(f"packages={bad!r} is refused", "packages" in str(e), e)

    with ThreadPoolExecutor(3) as pool:
        for f in [pool.submit(x) for x in (apt, pip, image)]:
            f.result()
end()
