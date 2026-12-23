"""Docker Compose inside a sandbox, through sbxd, with one more runsc flag. Then: do containers obey the network rules?"""
import os, sys, time
ROOT = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..")
sys.path.insert(0, ROOT + "/client")
from sbx import Host

FLAGS = "--ignore-cgroups --net-raw --tx-checksum-offload --allow-packet-socket-write"
with Host.launch("ubuntu:24.04", flavor="cpu-upgrade", public=True, idle_timeout=120, timeout=900, server_env={"SBX_RUNSC_FLAGS": FLAGS}) as h:
    box = h.create("ubuntu:24.04")
    box.files.upload(ROOT + "/bench/tasks/extra/docker-compose", "/t")
    t = time.time()
    print(box.run("mkdir -p /logs/verifier; bash /t/solution/solve.sh", check=False, timeout=400).stdout[-1500:], f"{time.time() - t:.0f} s")
    print(box.run("bash /t/tests/test.sh; cat /logs/verifier/reward.txt", check=False, timeout=200).stdout[-1500:])
    get = "cd /c; docker compose exec -T main curl -s -m 8 -o /dev/null -w '%{http_code}' "
    for policy in ({"mode": "allow", "allow": ["pypi.org"]}, {"mode": "none"}, {"mode": "all"}):
        box.set_network(policy)
        print(policy, {u: box.run(get + u, check=False).stdout for u in ("https://pypi.org/simple/pip/", "https://example.com/", "--resolve example.com:443:151.101.0.223 https://example.com/")})
    f = h.create("debian:12-slim")
    print("neighbour", f.run("echo ok").stdout)
